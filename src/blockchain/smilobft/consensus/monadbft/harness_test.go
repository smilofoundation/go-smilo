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

package monadbft

import (
	"crypto/ecdsa"
	"errors"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/consensus/jevid"
	"go-smilo/src/blockchain/smilobft/consensus/monadcert"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// testGasLimit is the gas limit of the genesis of the hand made chains: the header rules bound each block by the one of its parent.
const testGasLimit = 30_000_000

// ---------------------------------------------------------------------------------------------------------------------
// A test network: validators in one process, each with a chain of blocks which only checks the rules of the engine,
// joined by a hub which can cut them off from each other and drop messages. The delivery is asynchronous (a goroutine
// for each validator), as the network is: the core calls the host with its lock held.

var testChainConfig = &params.ChainConfig{ChainID: big.NewInt(1337)}

// fakeHost is the node of a validator: the chain, the safety file, the wire.
type fakeHost struct {
	h    *hub
	idx  int
	addr common.Address
	key  *ecdsa.PrivateKey
	b    *Backend

	mu        sync.Mutex
	blocks    map[common.Hash]*types.Block
	head      *types.Block
	finalized uint64
	safe      uint64
	safeCalls []uint64
	finCalls  []uint64
	heads     int                  // the number of times the head was set
	stores    int                  // the number of times StoreBlock was called
	reject    map[common.Hash]bool // StoreBlock refuses these blocks (they do not execute)
	noVerify  bool                 // StoreBlock does not check the header rules: the core is tested on its own
	state     []byte
	stateErr  error

	inbox chan inboxMsg // a message and its sender go together: two channels paired them wrongly when two senders were between their two sends
	quit  chan struct{}
	wg    sync.WaitGroup
}

func newGenesis() *types.Block {
	return types.NewBlockWithHeader(&types.Header{
		Number: big.NewInt(0), GasLimit: testGasLimit, Difficulty: big.NewInt(1), MixDigest: types.MonadDigest, TxHash: types.EmptyTxsHash, UncleHash: nilUncleHash, Time: 1,
		Extra: make([]byte, types.BFTExtraVanity),
	})
}

type stubChain struct {
	consensus.ChainReader
	h *fakeHost
}

func (s stubChain) Config() *params.ChainConfig { return testChainConfig }
func (s stubChain) GetHeader(hash common.Hash, number uint64) *types.Header {
	s.h.mu.Lock()
	defer s.h.mu.Unlock()
	if b := s.h.blocks[hash]; b != nil && b.NumberU64() == number {
		return b.Header()
	}
	return nil
}
func (s stubChain) GetHeaderByNumber(number uint64) *types.Header {
	if number == 0 {
		return s.h.h.genesis.Header()
	}
	return nil
}

// ReputationOn and LeaderAfter are the Leaders of the host: the leader reputation of its engine, over the blocks it has.
func (f *fakeHost) ReputationOn() bool { return f.b.repCfg != nil }

func (f *fakeHost) LeaderAfter(parent common.Hash, qcView, view uint64) (common.Address, bool) {
	f.mu.Lock()
	blk := f.blocks[parent]
	f.mu.Unlock()
	if blk == nil {
		return common.Address{}, false
	}
	return f.b.repLeader(stubChain{h: f}, blk.Header(), f.b.fixedID, f.h.addrs, view, nil)
}

func (f *fakeHost) Address() common.Address      { return f.addr }
func (f *fakeHost) Validators() []common.Address { return f.h.addrs }
func (f *fakeHost) Genesis() common.Hash         { return f.h.genesis.Hash() }
func (f *fakeHost) Sign(hash common.Hash) ([]byte, error) {
	return crypto.Sign(hash.Bytes(), f.key)
}
func (f *fakeHost) GetBlock(hash common.Hash) *types.Block {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.blocks[hash]
}
func (f *fakeHost) StoreBlock(b *types.Block) error {
	f.mu.Lock()
	f.stores++
	if f.reject[b.Hash()] {
		f.mu.Unlock()
		return errors.New("the block does not execute")
	}
	if _, ok := f.blocks[b.Hash()]; ok {
		f.mu.Unlock()
		return nil
	}
	parent := f.blocks[b.ParentHash()]
	f.mu.Unlock()
	if parent == nil {
		return consensus.ErrUnknownAncestor
	}
	if !f.noVerify {
		if err := f.b.verifyHeader(stubChain{h: f}, b.Header(), nil); err != nil {
			return err
		}
	}
	f.mu.Lock()
	f.blocks[b.Hash()] = b
	f.mu.Unlock()
	return nil
}
func (f *fakeHost) SetHead(b *types.Block) error {
	f.mu.Lock()
	f.head = b
	f.heads++
	f.mu.Unlock()
	return nil
}
func (f *fakeHost) FinalizedNumber() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.finalized
}
func (f *fakeHost) Safe(b *types.Block) {
	f.mu.Lock()
	f.safeCalls = append(f.safeCalls, b.NumberU64())
	if b.NumberU64() > f.safe {
		f.safe = b.NumberU64()
	}
	f.mu.Unlock()
}
func (f *fakeHost) Finalize(b *types.Block) {
	f.mu.Lock()
	f.finCalls = append(f.finCalls, b.NumberU64())
	if b.NumberU64() > f.finalized {
		f.finalized = b.NumberU64()
	}
	f.mu.Unlock()
}
func (f *fakeHost) Save(data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stateErr != nil {
		return f.stateErr
	}
	f.state = append([]byte{}, data...)
	return nil
}
func (f *fakeHost) Load() ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.state, nil
}
func (f *fakeHost) Send(to common.Address, payload []byte) error {
	return f.h.deliver(f.idx, to, payload)
}
func (f *fakeHost) Broadcast(payload []byte) error {
	for _, a := range f.h.addrs {
		if a != f.addr {
			_ = f.h.deliver(f.idx, a, payload)
		}
	}
	return nil
}

// IsPeer and Forward are the relay of the host (Config.Relay): the peers are the validators which the links join.
func (f *fakeHost) IsPeer(to common.Address) bool {
	for i, a := range f.h.addrs {
		if a == to && i != f.idx && f.h.linked(f.idx, i) {
			return true
		}
	}
	return false
}

func (f *fakeHost) Forward(payload []byte, except ...common.Address) error {
	skip := map[common.Address]bool{f.addr: true}
	for _, a := range except {
		skip[a] = true
	}
	for _, a := range f.h.addrs {
		if !skip[a] && f.IsPeer(a) {
			_ = f.h.deliver(f.idx, a, payload)
		}
	}
	return nil
}

func (h *hub) linked(a, b int) bool {
	h.mu.Lock()
	links := h.links
	h.mu.Unlock()
	return links == nil || links(a, b)
}

func (f *fakeHost) headBlock() *types.Block {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.head
}

// inboxMsg is a message which a host has been sent, with the validator which sent it.
type inboxMsg struct {
	data []byte
	from common.Address
}

type hub struct {
	mu       sync.Mutex
	hosts    []*fakeHost
	addrs    []common.Address
	genesis  *types.Block
	isolated map[int]bool
	drop     func(from, to int, payload []byte) bool
	cfg      *params.MonadBFTConfig
	// the BLS form: the certifier of each validator (it holds its key), nil on a chain with signatures
	certs   []*monadcert.Certifier
	secrets []blst.SecretKey
	// links, when set, says which validators are peers of each other: a message goes to a validator which is one only
	links func(a, b int) bool
	// lagCap, when set, stops a host from making a block more than lagCap blocks above the slowest host. The test network has no
	// block period (blocks come as fast as the CPU allows) and no downloader, and a quorum is enough: next to a loaded CPU one host
	// fell tens of blocks behind and the core, which is made to close a gap of a few blocks (SyncSlack is 3: it walks the parents
	// back, keeps nothing, asks them again forward, one block for each trigger, one request for a hash in 500 ms, at most 128
	// hashes), did not close it in the 40 seconds of the test. A real node has a block period and the eth downloader. Used by the
	// tests which wait for all hosts, with no isolated host.
	lagCap uint64
	// stores are the evidence of each validator. A test of honest validators (every test which does not set evidenceOK) fails when one
	// of them keeps any: the silent validators, the timeouts, the TCs, the proposals again and the restarts of these tests accuse nobody.
	stores     []*jevid.Store
	evidenceOK bool
}

func (h *hub) deliver(from int, to common.Address, payload []byte) error {
	h.mu.Lock()
	var dst *fakeHost
	for _, x := range h.hosts {
		if x.addr == to {
			dst = x
		}
	}
	cut := h.isolated[from] || (dst != nil && h.isolated[dst.idx])
	drop := h.drop
	h.mu.Unlock()
	if dst == nil || cut || (drop != nil && drop(from, dst.idx, payload)) || !h.linked(from, dst.idx) {
		return errors.New("not delivered")
	}
	select {
	case dst.inbox <- inboxMsg{data: append([]byte{}, payload...), from: h.hosts[from].addr}:
	default:
	}
	return nil
}

func (h *hub) isolate(i int, on bool) {
	h.mu.Lock()
	h.isolated[i] = on
	h.mu.Unlock()
}

// newNetwork makes n validators with short timeouts and no block period.
func newNetwork(t testing.TB, n int) *hub { return newNetworkOf(t, n, false) }

// newNetworkBLS is newNetwork on a chain with "bls-keys": every certificate is an aggregate.
func newNetworkBLS(t testing.TB, n int) *hub { return newNetworkOf(t, n, true) }

// fixedKeySeed, when set, makes the keys of the networks made meanwhile the same every time (the fuzz tests: a corpus made of messages
// signed by them is of use in the next run). fixedKeys sets it for one call.
var (
	fixedKeyMu   sync.Mutex
	fixedKeySeed []byte
)

func fixedKeys(seed string, build func()) {
	fixedKeyMu.Lock()
	defer fixedKeyMu.Unlock()
	fixedKeySeed = []byte(seed)
	defer func() { fixedKeySeed = nil }()
	build()
}

func keyBytes(kind string, i int) []byte {
	b := crypto.Keccak256(fixedKeySeed, []byte(kind), []byte{byte(i)})
	b[0] &= 0x3f // under the order of the curve of BLS (and of secp256k1), whatever the hash is
	return b
}

func newNetworkOf(t testing.TB, n int, bls bool) *hub { return newNetworkWith(t, n, bls, nil) }

// newNetworkWith is newNetworkOf with a change of the config of the genesis before the engines are made.
func newNetworkWith(t testing.TB, n int, bls bool, mutate func(*params.MonadBFTConfig)) *hub {
	t.Helper()
	h := &hub{isolated: map[int]bool{}, genesis: newGenesis()}
	var keys []*ecdsa.PrivateKey
	for i := 0; i < n; i++ {
		var k *ecdsa.PrivateKey
		var err error
		if fixedKeySeed != nil {
			k, err = crypto.ToECDSA(keyBytes("ecdsa", i))
		} else {
			k, err = crypto.GenerateKey()
		}
		require.NoError(t, err)
		keys = append(keys, k)
		h.addrs = append(h.addrs, crypto.PubkeyToAddress(k.PublicKey))
	}
	cfg := &params.MonadBFTConfig{Validators: h.addrs, RoundTimeout: 150}
	if bls {
		cfg.BLSKeys = map[common.Address]params.BLSKey{}
		for i := 0; i < n; i++ {
			var secret blst.SecretKey
			var err error
			if fixedKeySeed != nil {
				secret, err = blst.SecretKeyFromBytes(keyBytes("bls", i))
			} else {
				secret, err = blst.RandKey()
			}
			require.NoError(t, err)
			key, proof := blscert.Prove(testChainConfig.ChainID, h.addrs[i], secret)
			cfg.BLSKeys[h.addrs[i]] = params.BLSKey{Key: key, Proof: proof}
			h.secrets = append(h.secrets, secret)
		}
	}
	if mutate != nil {
		mutate(cfg)
	}
	h.cfg = cfg
	for i := 0; i < n; i++ {
		var options []Option
		if bls {
			options = append(options, WithBLS(testChainConfig.ChainID, h.secrets[i]))
		}
		b, err := New(cfg, keys[i], nil, "", options...)
		require.NoError(t, err)
		if bls {
			c, err := b.certifier(h.genesis.Hash())
			require.NoError(t, err)
			require.True(t, c.CanSign())
			h.certs = append(h.certs, c)
		}
		b.period = 0
		b.evidence = newStore()
		h.stores = append(h.stores, b.evidence)
		f := &fakeHost{h: h, idx: i, addr: h.addrs[i], key: keys[i], b: b, blocks: map[common.Hash]*types.Block{h.genesis.Hash(): h.genesis},
			head: h.genesis, inbox: make(chan inboxMsg, 4096), quit: make(chan struct{})}
		h.hosts = append(h.hosts, f)
	}
	t.Cleanup(func() {
		for _, f := range h.hosts {
			f.halt()
		}
		if !h.evidenceOK {
			for i, st := range h.stores {
				for _, e := range st.All() {
					t.Errorf("validator %d keeps evidence on a network of honest validators: %s of view %d against %v", i, e.Kind, e.Round, e.Validators)
				}
			}
		}
	})
	return h
}

// start starts the core and the miner of the validator.
func (f *fakeHost) start(t *testing.T) {
	t.Helper()
	f.quit = make(chan struct{})
	f.b.mu.Lock()
	err := f.b.startWith(f.headBlock(), f)
	f.b.mu.Unlock()
	require.NoError(t, err)
	require.NotNil(t, f.b.core, "the core did not start")
	f.wg.Add(2)
	go f.pump(f.quit)
	go f.mine(f.quit)
}

func (f *fakeHost) halt() {
	if f.quit == nil {
		return
	}
	close(f.quit)
	f.wg.Wait()
	f.quit = nil
	f.b.Stop()
}

// pump hands the messages to the core, one at a time.
func (f *fakeHost) pump(quit chan struct{}) {
	defer f.wg.Done()
	for {
		select {
		case <-quit:
			return
		case m := <-f.inbox:
			f.b.mu.RLock()
			c := f.b.core
			f.b.mu.RUnlock()
			if c != nil {
				_ = c.HandleMessage(m.from, m.data)
			}
		}
	}
}

// mine does what the worker does: build on the head, Seal, build again when the head moved.
func (f *fakeHost) mine(quit chan struct{}) {
	defer f.wg.Done()
	for {
		select {
		case <-quit:
			return
		default:
		}
		parent := f.headBlock()
		if c := f.h.lagCap; c > 0 && parent.NumberU64() > f.h.minHead()+c {
			time.Sleep(2 * time.Millisecond)
			continue
		}
		header := &types.Header{ParentHash: parent.Hash(), Number: new(big.Int).Add(parent.Number(), big.NewInt(1)), GasLimit: parent.GasLimit(), Root: parent.Root()}
		if err := f.b.Prepare(stubChain{h: f}, header); err != nil {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		header.UncleHash = nilUncleHash
		header.TxHash = types.EmptyTxsHash
		block := types.NewBlockWithHeader(header)
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			if _, err := f.b.Seal(stubChain{h: f}, block, stop); err != nil {
				time.Sleep(5 * time.Millisecond)
			}
		}()
	wait:
		for f.headBlock().Hash() == parent.Hash() {
			select {
			case <-quit:
				break wait
			case <-done:
				break wait
			case <-time.After(2 * time.Millisecond):
			}
		}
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
		time.Sleep(5 * time.Millisecond)
	}
}

func (h *hub) minHead(of ...int) uint64 {
	var min uint64 = 1 << 62
	for i, f := range h.hosts {
		if len(of) > 0 && !containsInt(of, i) {
			continue
		}
		if n := f.headBlock().NumberU64(); n < min {
			min = n
		}
	}
	return min
}

func containsInt(s []int, v int) bool {
	for _, x := range s {
		if x == v {
			return true
		}
	}
	return false
}

// chainOf is the canonical chain of the host from the head back to the genesis, oldest first.
func (f *fakeHost) chainOf() []*types.Block {
	var out []*types.Block
	f.mu.Lock()
	defer f.mu.Unlock()
	for b := f.head; b != nil; b = f.blocks[b.ParentHash()] {
		out = append([]*types.Block{b}, out...)
		if b.NumberU64() == 0 {
			break
		}
	}
	return out
}

// sameChains checks that every host in the list agrees on the blocks below its head... up to the shortest head minus
// slack (the top of a chain is not committed).
func (h *hub) sameChains(t *testing.T, of []int, slack uint64) uint64 {
	t.Helper()
	var min uint64 = 1 << 62
	chains := map[int][]*types.Block{}
	for _, i := range of {
		chains[i] = h.hosts[i].chainOf()
		if n := uint64(len(chains[i])) - 1; n < min {
			min = n
		}
	}
	if min < slack {
		return 0
	}
	upto := min - slack
	for n := uint64(0); n <= upto; n++ {
		want := chains[of[0]][n].Hash()
		for _, i := range of {
			require.Equal(t, want, chains[i][n].Hash(), "block %d of validator %d", n, i)
		}
	}
	return upto
}

func all(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}
	return out
}
