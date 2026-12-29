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

package fasthotstuff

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
	heads     int    // the number of times the head was set
	stores    int    // the number of times StoreBlock was called
	noVerify  bool   // StoreBlock does not check the header rules: the core is tested on its own
	skew      uint64 // seconds added to the time of the blocks this host builds: a twin builds another block than the validator it copies
	state     []byte
	stateErr  error

	inbox chan inboxMsg // a message and its sender go together: two channels paired them wrongly when two senders were between their two sends
	quit  chan struct{}
	wg    sync.WaitGroup
}

func newGenesis() *types.Block {
	return types.NewBlockWithHeader(&types.Header{
		Number: big.NewInt(0), GasLimit: testGasLimit, Difficulty: big.NewInt(1), MixDigest: types.FastHotStuffDigest, TxHash: types.EmptyTxsHash, UncleHash: nilUncleHash, Time: 1,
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

func (f *fakeHost) LeaderAfter(parent common.Hash, round uint64) (common.Address, bool) {
	f.mu.Lock()
	blk := f.blocks[parent]
	f.mu.Unlock()
	if blk == nil {
		return common.Address{}, false
	}
	return f.b.repLeader(stubChain{h: f}, blk.Header(), f.b.fixedID, f.h.addrs, round, nil)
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
func (f *fakeHost) Finalize(b *types.Block) {
	f.mu.Lock()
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
	// delay, when set, is how long a message takes from one validator to another (delivered in the order of the clocks, not of sending)
	delay func(from, to int) time.Duration
	cfg   *params.FastHotStuffConfig
	keys  []*ecdsa.PrivateKey
	// links, when set, says which validators are peers of each other: a message goes to a validator which is one only
	links func(a, b int) bool
}

func (h *hub) deliver(from int, to common.Address, payload []byte) error {
	h.mu.Lock()
	// a twin has the address of another validator: a message for the address goes to both
	var dsts []*fakeHost
	for _, x := range h.hosts {
		if x.addr == to {
			dsts = append(dsts, x)
		}
	}
	isolated := map[int]bool{}
	for i, v := range h.isolated {
		isolated[i] = v
	}
	drop, delay := h.drop, h.delay
	h.mu.Unlock()
	delivered := false
	for _, dst := range dsts {
		if isolated[from] || isolated[dst.idx] || (drop != nil && drop(from, dst.idx, payload)) || !h.linked(from, dst.idx) {
			continue
		}
		push := func(dst *fakeHost, data []byte, sender common.Address) {
			select {
			case dst.inbox <- inboxMsg{data: data, from: sender}:
			default:
			}
		}
		data, sender := append([]byte{}, payload...), h.hosts[from].addr
		if delay != nil {
			if d := delay(from, dst.idx); d > 0 {
				dst := dst
				time.AfterFunc(d, func() { push(dst, data, sender) })
				delivered = true
				continue
			}
		}
		push(dst, data, sender)
		delivered = true
	}
	if !delivered {
		return errors.New("not delivered")
	}
	return nil
}

func (h *hub) isolate(i int, on bool) {
	h.mu.Lock()
	h.isolated[i] = on
	h.mu.Unlock()
}

// newNetwork makes n validators with short timeouts and no block period.
func newNetwork(t testing.TB, n int) *hub { return newNetworkOpts(t, n, false) }

// newNetworkBLS is a network whose genesis has the BLS keys of the validators: the certificates are aggregates.
func newNetworkBLS(t testing.TB, n int) *hub { return newNetworkOpts(t, n, true) }

var testChainID = big.NewInt(2017)

// fixedKeySeed, when it is not nil, makes the keys of a network (and so its genesis and every block and signature of a scene) the same on every
// run: the fuzz of the message handler needs the seeds it signs to be valid for the cores it feeds, in the process of the worker too.
// It is set by fixedKeys only, which holds fixedKeyMu.
var (
	fixedKeySeed []byte
	fixedKeyMu   sync.Mutex
)

// fixedKeys runs build with the keys of the networks derived from seed.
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

func newNetworkOpts(t testing.TB, n int, bls bool) *hub { return newNetworkWith(t, n, bls, nil) }

// newNetworkWith is newNetworkOpts with a change of the config of the genesis before the engines are made.
func newNetworkWith(t testing.TB, n int, bls bool, mutate func(*params.FastHotStuffConfig)) *hub {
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
	cfg := &params.FastHotStuffConfig{Validators: h.addrs, RoundTimeout: 150}
	var secrets []blst.SecretKey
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
			key, proof := blscert.Prove(testChainID, h.addrs[i], secret)
			cfg.BLSKeys[h.addrs[i]] = params.BLSKey{Key: key, Proof: proof}
			secrets = append(secrets, secret)
		}
	}
	if mutate != nil {
		mutate(cfg)
	}
	h.cfg, h.keys = cfg, keys
	for i := 0; i < n; i++ {
		var options []Option
		if bls {
			options = append(options, WithBLS(testChainID, secrets[i]))
		}
		b, err := New(cfg, keys[i], nil, "", options...)
		require.NoError(t, err)
		b.period = 0
		f := &fakeHost{h: h, idx: i, addr: h.addrs[i], key: keys[i], b: b, blocks: map[common.Hash]*types.Block{h.genesis.Hash(): h.genesis},
			head: h.genesis, inbox: make(chan inboxMsg, 4096), quit: make(chan struct{})}
		h.hosts = append(h.hosts, f)
	}
	t.Cleanup(func() {
		for _, f := range h.hosts {
			f.halt()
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
		header := &types.Header{ParentHash: parent.Hash(), Number: new(big.Int).Add(parent.Number(), big.NewInt(1)), GasLimit: parent.GasLimit(), Root: parent.Root()}
		if err := f.b.Prepare(stubChain{h: f}, header); err != nil {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		header.Time += f.skew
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

// addTwin adds a second node with the key, and so the address, of validator of (a Twins scenario): it is not one of the
// validators of the set, and the messages for the address of the validator go to both. It returns its index.
func (h *hub) addTwin(t testing.TB, of int) int {
	t.Helper()
	b, err := New(h.cfg, h.keys[of], nil, "")
	require.NoError(t, err)
	b.period = 0
	f := &fakeHost{h: h, idx: len(h.hosts), addr: h.addrs[of], key: h.keys[of], b: b, blocks: map[common.Hash]*types.Block{h.genesis.Hash(): h.genesis},
		head: h.genesis, inbox: make(chan inboxMsg, 4096), quit: make(chan struct{})}
	f.skew = 1
	h.hosts = append(h.hosts, f)
	t.Cleanup(f.halt)
	return f.idx
}
