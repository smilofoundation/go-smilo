// Copyright 2017 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package raft

import (
	"bytes"
	"crypto/ecdsa"
	"errors"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/cmn/fixsizecache"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

// testGasLimit is the gas limit of the genesis of the hand made chains: the header rules bound each block by the one of its parent.
const testGasLimit = 30_000_000

// ---------------------------------------------------------------------------------------------------------------------
// The test cluster: members in one process, joined by a hub which can cut them off from each other, each with a chain
// of its own (a list of blocks which only checks that a block follows the head and passes the rules of the engine).

var testChainConfig = &params.ChainConfig{ChainID: big.NewInt(1337)}

type fakeChain struct {
	mu     sync.Mutex
	blocks []*types.Block
}

func newFakeChain() *fakeChain {
	g := types.NewBlockWithHeader(&types.Header{
		Number: big.NewInt(0), GasLimit: testGasLimit, Difficulty: big.NewInt(1), MixDigest: types.RaftDigest, UncleHash: nilUncleHash,
		Extra: make([]byte, types.RaftExtraVanity+types.RaftExtraSeal), Time: 1,
	})
	return &fakeChain{blocks: []*types.Block{g}}
}

func (c *fakeChain) head() *types.Block {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.blocks[len(c.blocks)-1]
}

func (c *fakeChain) at(n uint64) *types.Block {
	c.mu.Lock()
	defer c.mu.Unlock()
	if n >= uint64(len(c.blocks)) {
		return nil
	}
	return c.blocks[n]
}

// stubChain is what the engine asks of the chain when it verifies a header.
type stubChain struct {
	consensus.ChainReader
	c *fakeChain
}

func (s stubChain) Config() *params.ChainConfig { return testChainConfig }
func (s stubChain) GetHeader(hash common.Hash, number uint64) *types.Header {
	if b := s.c.at(number); b != nil && b.Hash() == hash {
		return b.Header()
	}
	return nil
}

func (s stubChain) GetHeaderByNumber(number uint64) *types.Header {
	if b := s.c.at(number); b != nil {
		return b.Header()
	}
	return nil
}

// tmember is one member of a test cluster.
type tmember struct {
	idx   int
	key   *ecdsa.PrivateKey
	b     *Backend
	chain *fakeChain
	dir   string
	stop  chan struct{} // closes the mining loop
	wg    sync.WaitGroup
}

func (m *tmember) insert(block *types.Block) error {
	m.chain.mu.Lock()
	defer m.chain.mu.Unlock()
	head := m.chain.blocks[len(m.chain.blocks)-1]
	if block.NumberU64() <= head.NumberU64() {
		if m.chain.blocks[block.NumberU64()].Hash() == block.Hash() {
			return core.ErrKnownBlock
		}
		return errors.New("a block at a height which has one")
	}
	if block.NumberU64() != head.NumberU64()+1 || block.ParentHash() != head.Hash() {
		return consensus.ErrUnknownAncestor
	}
	m.chain.mu.Unlock()
	err := m.b.verifyHeader(stubChain{c: m.chain}, block.Header(), nil)
	m.chain.mu.Lock()
	if err != nil {
		return err
	}
	m.chain.blocks = append(m.chain.blocks, block)
	return nil
}

type hub struct {
	mu       sync.Mutex
	members  []*tmember
	isolated map[int]bool
}

func (h *hub) cut(from, to int) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.isolated[from] || h.isolated[to]
}

func (h *hub) isolate(i int, on bool) {
	h.mu.Lock()
	h.isolated[i] = on
	h.mu.Unlock()
}

// bcast is the broadcaster of one member.
type bcast struct {
	h    *hub
	from int
}

func (b bcast) FindPeers(addrs []common.Address) map[common.Address]consensus.Peer {
	out := map[common.Address]consensus.Peer{}
	for _, a := range addrs {
		for _, m := range b.h.members {
			if m.b.address == a && m.idx != b.from && !b.h.cut(b.from, m.idx) {
				out[a] = peer{h: b.h, from: b.from, to: m.idx}
			}
		}
	}
	return out
}
func (b bcast) FindPeer(a common.Address) (consensus.Peer, bool) {
	p, ok := b.FindPeers([]common.Address{a})[a]
	return p, ok
}
func (b bcast) CommitteeEnodes() []*enode.Node { return nil }

type peer struct {
	h        *hub
	from, to int
}

func (p peer) Send(code uint64, data interface{}) error {
	enc, err := rlp.EncodeToBytes(data)
	if err != nil {
		return err
	}
	return p.SendRaw(code, enc)
}
func (p peer) SendRaw(code uint64, enc []byte) error {
	if p.h.cut(p.from, p.to) {
		return errNoPeer
	}
	msg := p2p.Msg{Code: code, Size: uint32(len(enc)), Payload: bytes.NewReader(enc)}
	_, err := p.h.members[p.to].b.HandleMsg(p.h.members[p.from].b.address, msg, nil)
	return err
}
func (p peer) Cache() *fixsizecache.Cache { return nil }
func (p peer) String() string             { return "peer" }

// newCluster makes n members with fast clocks and no block period.
func newCluster(t *testing.T, n int) *hub {
	t.Helper()
	h := &hub{isolated: map[int]bool{}}
	var keys []*ecdsa.PrivateKey
	var addrs []common.Address
	for i := 0; i < n; i++ {
		k, err := crypto.GenerateKey()
		require.NoError(t, err)
		keys = append(keys, k)
		addrs = append(addrs, crypto.PubkeyToAddress(k.PublicKey))
	}
	cfg := &params.RaftConfig{Members: addrs, TickMs: 10, ElectionTicks: 10}
	for i := 0; i < n; i++ {
		b, err := New(cfg, keys[i], nil, t.TempDir())
		require.NoError(t, err)
		b.period = 0
		m := &tmember{idx: i, key: keys[i], b: b, chain: newFakeChain(), dir: b.dir}
		b.SetBroadcaster(bcast{h: h, from: i})
		h.members = append(h.members, m)
	}
	t.Cleanup(func() {
		for _, m := range h.members {
			m.stopMining()
			m.b.Stop()
		}
	})
	return h
}

// start starts the engine of the member and the loop which does what the miner does.
func (m *tmember) start(t *testing.T) {
	t.Helper()
	m.b.mu.Lock()
	err := m.b.startWith(m.chain.head, m.insert, nil)
	m.b.mu.Unlock()
	require.NoError(t, err)
	m.stop = make(chan struct{})
	m.wg.Add(1)
	go m.mine(m.stop)
}

func (m *tmember) stopMining() {
	if m.stop != nil {
		close(m.stop)
		m.wg.Wait()
		m.stop = nil
	}
}

// halt stops the member: the miner and the engine.
func (m *tmember) halt() {
	m.stopMining()
	m.b.Stop()
}

// mine builds a block on the head, seals it, and builds again when the head has moved: the worker of the miner.
func (m *tmember) mine(quit chan struct{}) {
	defer m.wg.Done()
	for {
		select {
		case <-quit:
			return
		default:
		}
		parent := m.chain.head()
		header := &types.Header{ParentHash: parent.Hash(), Number: new(big.Int).Add(parent.Number(), big.NewInt(1)),
			GasLimit: parent.GasLimit(), GasUsed: 0, Root: parent.Root()}
		if err := m.b.Prepare(stubChain{c: m.chain}, header); err != nil {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		header.UncleHash = nilUncleHash
		block := types.NewBlockWithHeader(header)
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			if _, err := m.b.Seal(stubChain{c: m.chain}, block, stop); err != nil {
				time.Sleep(10 * time.Millisecond)
			}
		}()
		for m.chain.head().NumberU64() == parent.NumberU64() {
			select {
			case <-quit:
				close(stop)
				<-done
				return
			case <-done:
				// Seal failed (the engine is stopped): ask again in a moment
				goto next
			case <-time.After(5 * time.Millisecond):
			}
		}
	next:
		close(stop)
		<-done
	}
}

func waitFor(t *testing.T, what string, d time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (h *hub) leader() *tmember {
	for _, m := range h.members {
		if m.b.role() == "leader" {
			return m
		}
	}
	return nil
}

// sameChains checks that every member holds the same blocks (up to the shortest chain) and returns the shortest length.
func (h *hub) sameChains(t *testing.T) uint64 {
	t.Helper()
	min := h.members[0].chain.head().NumberU64()
	for _, m := range h.members {
		if n := m.chain.head().NumberU64(); n < min {
			min = n
		}
	}
	for n := uint64(0); n <= min; n++ {
		want := h.members[0].chain.at(n).Hash()
		for _, m := range h.members {
			require.Equal(t, want, m.chain.at(n).Hash(), "block %d of member %d", n, m.idx)
		}
	}
	return min
}

func (h *hub) minHead() uint64 {
	min := h.members[0].chain.head().NumberU64()
	for _, m := range h.members {
		if n := m.chain.head().NumberU64(); n < min {
			min = n
		}
	}
	return min
}
