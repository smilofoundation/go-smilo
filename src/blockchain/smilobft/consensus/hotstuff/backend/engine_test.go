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

package backend

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	elog "github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	hsCore "go-smilo/src/blockchain/smilobft/consensus/hotstuff/core"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/consensus/reproposal"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/trie"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// A chain of n validators: the genesis names them in its extra data, the engine is the one of the first key.
type chain struct {
	chain   *core.BlockChain
	engine  *Backend
	keys    []*ecdsa.PrivateKey
	addrs   []common.Address
	genesis *core.Genesis
	secrets []blst.SecretKey // the BLS keys of keys
}

func newChain(t *testing.T, n int) *chain {
	t.Helper()
	return newChainWith(t, n, func(*params.HotStuffConfig) {})
}

// newChainWith is newChain with a change of the engine settings of the genesis.
func newChainWith(t *testing.T, n int, setup func(*params.HotStuffConfig)) *chain {
	t.Helper()
	elog.SetDefault(elog.NewLogger(elog.DiscardHandler()))
	c := &chain{keys: make([]*ecdsa.PrivateKey, n), addrs: make([]common.Address, n)}
	for i := range c.keys {
		c.keys[i], _ = crypto.GenerateKey()
		c.addrs[i] = crypto.PubkeyToAddress(c.keys[i].PublicKey)
	}
	cfg := *params.TestChainConfig // a copy: the test must not change the config of the other tests
	cfg.Ethash = nil
	cfg.HotStuff = &params.HotStuffConfig{BlockPeriod: 1}
	setup(cfg.HotStuff)
	c.secrets = make([]blst.SecretKey, n)
	for i := range c.secrets {
		c.secrets[i], _ = blst.RandKey()
	}
	if cfg.HotStuff.BLSBlock != nil && cfg.HotStuff.BLSKeys == nil {
		cfg.HotStuff.BLSKeys = map[common.Address]params.BLSKey{}
		for i, a := range c.addrs {
			key, proof := blscert.Prove(cfg.ChainID, a, c.secrets[i])
			cfg.HotStuff.BLSKeys[a] = params.BLSKey{Key: key, Proof: proof}
		}
	}
	genesis := &core.Genesis{
		Config:     &cfg,
		Difficulty: big.NewInt(1),
		GasLimit:   8000000,
		Mixhash:    types.HotStuffDigest,
		Timestamp:  1,
		Alloc:      core.GenesisAlloc{},
	}
	header := &types.Header{}
	if err := types.SetQBFTExtra(header, &types.QBFTExtra{Validators: c.addrs, CommittedSeal: [][]byte{}}); err != nil {
		t.Fatal(err)
	}
	genesis.ExtraData = header.Extra
	c.genesis = genesis
	c.start(t)
	return c
}

// copy is another node of the chain, with nothing but the genesis.
func (c *chain) copy(t *testing.T) *chain {
	t.Helper()
	other := &chain{keys: c.keys, addrs: c.addrs, genesis: c.genesis, secrets: c.secrets}
	other.start(t)
	return other
}

func (c *chain) start(t *testing.T) {
	t.Helper()
	genesis := c.genesis
	db := rawdb.NewMemoryDatabase()
	engine, err := New(genesis.Config.HotStuff, c.keys[0], db, &vm.Config{}, "", WithBLS(genesis.Config.ChainID, c.secrets[0]))
	if err != nil {
		t.Fatal(err)
	}
	c.engine = engine
	genesis.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	bc, err := core.NewBlockChain(db, nil, genesis.Config, c.engine, vm.Config{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	c.chain = bc
	if err := c.engine.Start(context.Background(), bc, bc.CurrentFullBlock, bc.HasBadBlock); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.engine.Stop(); bc.Stop() })
}

// next builds the block after the parent with the engine, and leaves the time of it one block period after the parent.
func (c *chain) next(t *testing.T, parent *types.Block) *types.Block {
	t.Helper()
	header := &types.Header{
		ParentHash: parent.Hash(),
		Number:     new(big.Int).Add(parent.Number(), common.Big1),
		GasLimit:   parent.GasLimit(),
		Difficulty: defaultDifficulty,
		Time:       parent.Time() + 1,
	}
	if err := c.engine.Prepare(c.chain, header); err != nil {
		t.Fatal(err)
	}
	// the time of a block is not in the future
	header.Time = parent.Time() + 1
	state, _, err := c.chain.StateAt(parent.Root())
	if err != nil {
		t.Fatal(err)
	}
	block, err := c.engine.Finalize(c.chain, header, state, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return block
}

// seals are the committed seals of the validators ids for the block with the round, as the core makes them.
func (c *chain) seals(block *types.Block, round uint32, ids ...int) [][]byte {
	if block.Header().MixDigest == types.HotStuffBLSDigest {
		return c.aggregate(block, round, ids...)
	}
	var out [][]byte
	data := block.Header().QBFTHashWithRoundNumber(round).Bytes()
	for _, i := range ids {
		seal, err := crypto.Sign(crypto.Keccak256(data), c.keys[i])
		if err != nil {
			panic(err)
		}
		out = append(out, seal)
	}
	return out
}

// sealed is the block with the seals and the round written the way Commit does.
func sealed(t *testing.T, block *types.Block, seals [][]byte, round uint32) *types.Block {
	t.Helper()
	h := block.Header()
	if err := writeCommittedSeals(h, seals, big.NewInt(int64(round))); err != nil {
		t.Fatal(err)
	}
	return block.WithSeal(h)
}

func (c *chain) verify(block *types.Block) error {
	return c.engine.VerifyHeader(c.chain, block.Header(), true)
}

func TestPrepare(t *testing.T) {
	c := newChain(t, 4)
	genesis := c.chain.Genesis()
	header := &types.Header{ParentHash: genesis.Hash(), Number: big.NewInt(1)}
	if err := c.engine.Prepare(c.chain, header); err != nil {
		t.Fatal(err)
	}
	if header.Coinbase != c.addrs[0] || header.MixDigest != types.HotStuffDigest || header.Difficulty.Cmp(common.Big1) != 0 || header.Nonce != emptyNonce {
		t.Fatalf("header %+v", header)
	}
	extra, err := types.ExtractQBFTExtra(header)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(extra.Validators, c.addrs) || extra.Round != 0 || len(extra.CommittedSeal) != 0 || extra.Vote != nil {
		t.Fatalf("extra %+v", extra)
	}
	if header.Time < genesis.Time()+1 {
		t.Fatalf("time %d is not a block period after the parent %d", header.Time, genesis.Time())
	}
	if err := c.engine.Prepare(c.chain, &types.Header{ParentHash: common.Hash{1}, Number: big.NewInt(1)}); !errors.Is(err, consensus.ErrUnknownAncestor) {
		t.Fatalf("an unknown parent: %v", err)
	}
}

// The hash of a block is the same with any seals and any round: the validators of a round commit the block which was
// prepared in an earlier one.
func TestHashIgnoresSealsAndRound(t *testing.T) {
	c := newChain(t, 4)
	block := c.next(t, c.chain.Genesis())
	want := block.Hash()
	for round := uint32(0); round < 3; round++ {
		withSeals := sealed(t, block, c.seals(block, round, 0, 1, 2), round)
		if got := withSeals.Hash(); got != want {
			t.Fatalf("round %d: hash %v, want %v", round, got, want)
		}
	}
	other := c.next(t, c.chain.Genesis())
	other.Header().GasLimit++
	h := other.Header()
	h.Coinbase = c.addrs[1]
	if types.NewBlockWithHeader(h).Hash() == want {
		t.Fatal("another coinbase gives the same hash")
	}
}

func TestVerifyHeaderQuorumOfSeals(t *testing.T) {
	for _, tc := range []struct {
		validators int
		seals      []int
		round      uint32
		want       error
	}{
		{1, []int{0}, 0, nil},
		{4, []int{0, 1, 2}, 0, nil},
		{4, []int{0, 1, 2, 3}, 0, nil},
		{4, []int{0, 1, 2}, 3, nil},
		{4, []int{0, 1}, 0, types.ErrInvalidCommittedSeals},
		{4, nil, 0, types.ErrEmptyCommittedSeals},
		{4, []int{0, 0, 1, 2}, 0, types.ErrInvalidCommittedSeals}, // one validator twice
		// 5 validators: a quorum is 4. Two quorums of 3 (2F+1 for F=1) can share one validator, which can be the faulty one.
		{5, []int{0, 1, 2, 3}, 0, nil},
		{5, []int{0, 1, 2}, 0, types.ErrInvalidCommittedSeals},
		{7, []int{0, 1, 2, 3, 4}, 0, nil},
		{7, []int{0, 1, 2, 3}, 0, types.ErrInvalidCommittedSeals},
	} {
		c := newChain(t, tc.validators)
		block := c.next(t, c.chain.Genesis())
		var blk *types.Block
		if tc.seals == nil {
			blk = block
		} else {
			blk = sealed(t, block, c.seals(block, tc.round, tc.seals...), tc.round)
		}
		if err := c.verify(blk); !errors.Is(err, tc.want) {
			t.Errorf("%d validators, seals %v, round %d: %v, want %v", tc.validators, tc.seals, tc.round, err, tc.want)
		}
	}
}

func TestVerifyHeaderSealsOfTheWrongThing(t *testing.T) {
	c := newChain(t, 4)
	block := c.next(t, c.chain.Genesis())

	// the seals of round 0 under a header which says round 1
	if err := c.verify(sealed(t, block, c.seals(block, 0, 0, 1, 2), 1)); !errors.Is(err, types.ErrInvalidCommittedSeals) {
		t.Errorf("seals of another round: %v", err)
	}
	// the seals of another block
	other := c.next(t, c.chain.Genesis())
	oh := other.Header()
	oh.GasLimit = 7000000
	other = types.NewBlockWithHeader(oh)
	if err := c.verify(sealed(t, block, c.seals(other, 0, 0, 1, 2), 0)); !errors.Is(err, types.ErrInvalidCommittedSeals) {
		t.Errorf("seals of another block: %v", err)
	}
	// a seal of a key which is not a validator in place of the third
	stranger, _ := crypto.GenerateKey()
	seals := c.seals(block, 0, 0, 1)
	data := block.Header().QBFTHashWithRoundNumber(0).Bytes()
	s, _ := crypto.Sign(crypto.Keccak256(data), stranger)
	if err := c.verify(sealed(t, block, append(seals, s), 0)); !errors.Is(err, types.ErrInvalidCommittedSeals) {
		t.Errorf("seal of a stranger: %v", err)
	}
	// a seal of the wrong length cannot be written
	if err := writeCommittedSeals(block.Header(), [][]byte{{1, 2, 3}}, big.NewInt(0)); !errors.Is(err, types.ErrInvalidCommittedSeals) {
		t.Errorf("short seal: %v", err)
	}
	if err := writeCommittedSeals(block.Header(), c.seals(block, 0, 0), big.NewInt(1<<40)); !errors.Is(err, errInvalidRound) {
		t.Errorf("a round which does not fit the header: %v", err)
	}
}

func TestVerifyHeaderFields(t *testing.T) {
	c := newChain(t, 4)
	good := func() *types.Header { return c.next(t, c.chain.Genesis()).Header() }
	seal := func(h *types.Header) *types.Block {
		b := types.NewBlockWithHeader(h)
		if _, err := types.ExtractQBFTExtra(h); err != nil {
			return b // nothing to put the seals in
		}
		return sealed(t, b, c.seals(b, 0, 0, 1, 2), 0)
	}
	if err := c.verify(seal(good())); err != nil {
		t.Fatalf("the good header: %v", err)
	}
	stranger := common.Address{9}
	for name, tc := range map[string]struct {
		mutate func(*types.Header)
		want   error
	}{
		"proposer is not a validator": {func(h *types.Header) { h.Coinbase = stranger }, errUnauthorized},
		"nonce":                       {func(h *types.Header) { h.Nonce = types.BlockNonce{1} }, errInvalidNonce},
		"mix digest":                  {func(h *types.Header) { h.MixDigest = types.BFTDigest }, errInvalidMixDigest},
		"uncles":                      {func(h *types.Header) { h.UncleHash = common.Hash{1} }, errInvalidUncleHash},
		"difficulty":                  {func(h *types.Header) { h.Difficulty = big.NewInt(2) }, errInvalidDifficulty},
		"timestamp too close":         {func(h *types.Header) { h.Time = c.chain.Genesis().Time() }, errInvalidTimestamp},
		"time in the future":          {func(h *types.Header) { h.Time = uint64(time.Now().Unix()) + 3600 }, consensus.ErrFutureBlock},
		"unknown parent":              {func(h *types.Header) { h.ParentHash = common.Hash{7} }, consensus.ErrUnknownAncestor},
		"vote": {func(h *types.Header) {
			setExtra(t, h, func(e *types.QBFTExtra) {
				e.Vote = &types.ValidatorVote{RecipientAddress: stranger, VoteType: types.QBFTAuthVote}
			})
		}, errVoteNotSupported},
		"other validators": {func(h *types.Header) { setExtra(t, h, func(e *types.QBFTExtra) { e.Validators = e.Validators[:3] }) }, errInconsistentValidatorSet},
		"validators in another order": {func(h *types.Header) {
			setExtra(t, h, func(e *types.QBFTExtra) { e.Validators[0], e.Validators[1] = e.Validators[1], e.Validators[0] })
		}, errInconsistentValidatorSet},
		"extra is not an extra": {func(h *types.Header) { h.Extra = []byte{1, 2, 3} }, errInvalidExtraDataFormat},
	} {
		h := good()
		tc.mutate(h)
		if err := c.verify(seal(h)); !errors.Is(err, tc.want) {
			t.Errorf("%s: %v, want %v", name, err, tc.want)
		}
	}
}

func setExtra(t *testing.T, h *types.Header, f func(*types.QBFTExtra)) {
	t.Helper()
	e, err := types.ExtractQBFTExtra(h)
	if err != nil {
		t.Fatal(err)
	}
	f(e)
	if err := types.SetQBFTExtra(h, e); err != nil {
		t.Fatal(err)
	}
}

// A chain of blocks which the validators committed in rounds above zero is accepted by the chain, one block after the
// other: the real insertion path (header, state) with the engine.
func TestChainAcceptsCommittedBlocks(t *testing.T) {
	c := newChain(t, 4)
	parent := c.chain.Genesis()
	for i := 0; i < 5; i++ {
		block := c.next(t, parent)
		round := uint32(i % 3)
		blk := sealed(t, block, c.seals(block, round, 0, 1, 2), round)
		if n, err := c.chain.InsertChain(types.Blocks{blk}); err != nil {
			t.Fatalf("block %d (%d inserted): %v", i+1, n, err)
		}
		if got := c.chain.CurrentBlock().Hash(); got != blk.Hash() {
			t.Fatalf("head %v, want %v", got, blk.Hash())
		}
		parent = blk
	}
	if got := c.chain.CurrentBlock().Number.Uint64(); got != 5 {
		t.Fatalf("head %d", got)
	}
	// the validators of the chain
	rpcVals, err := (&API{chain: consensus.ToChainReader(c.chain), hotstuff: c.engine}).GetValidatorsAtHash(c.chain.CurrentBlock().Hash())
	if err != nil || !slices.Equal(rpcVals, c.addrs) {
		t.Fatalf("validators %v %v", rpcVals, err)
	}
}

// Commit gives the block to the fetcher with the seals and the round written, and the chain takes it.
func TestCommit(t *testing.T) {
	c := newChain(t, 4)
	var got *types.Block
	c.engine.SetEnqueuer(enqueuerFunc(func(id string, b *types.Block) { got = b }))
	block := c.next(t, c.chain.Genesis())
	if err := c.engine.Commit(block, c.seals(block, 2, 0, 1, 2), big.NewInt(2)); err != nil {
		t.Fatal(err)
	}
	if got == nil || got.Hash() != block.Hash() {
		t.Fatal("the committed block was not enqueued")
	}
	extra, _ := types.ExtractQBFTExtra(got.Header())
	if extra.Round != 2 || len(extra.CommittedSeal) != 3 {
		t.Fatalf("round %d with %d seals", extra.Round, len(extra.CommittedSeal))
	}
	if _, err := c.chain.InsertChain(types.Blocks{got}); err != nil {
		t.Fatal(err)
	}
	// a block which is not a block, and seals which are not seals
	if err := c.engine.Commit(nil, nil, big.NewInt(0)); err == nil {
		t.Fatal("nil proposal")
	}
	if err := c.engine.Commit(block, nil, big.NewInt(0)); !errors.Is(err, types.ErrEmptyCommittedSeals) {
		t.Fatalf("no seals: %v", err)
	}
}

type enqueuerFunc func(id string, b *types.Block)

func (f enqueuerFunc) Enqueue(id string, b *types.Block) { f(id, b) }

// Verify is what the core asks before it prepares a block.
func TestVerifyProposal(t *testing.T) {
	c := newChain(t, 4)
	block := c.next(t, c.chain.Genesis())
	if _, err := c.engine.Verify(block); err != nil {
		t.Fatalf("the next block of the chain: %v", err)
	}
	if _, err := c.engine.Verify(nil); !errors.Is(err, errInvalidProposal) {
		t.Fatalf("nil: %v", err)
	}
	// a block which does not extend the head
	h := block.Header()
	h.Number = big.NewInt(2)
	if _, err := c.engine.Verify(types.NewBlockWithHeader(h)); err == nil {
		t.Fatal("a block of height 2 on an empty chain")
	}
	// a block whose transactions are not the ones of the header
	h = block.Header()
	h.TxHash = common.Hash{1}
	if _, err := c.engine.Verify(types.NewBlockWithHeader(h)); !errors.Is(err, errMismatchTxhashes) {
		t.Fatalf("transactions hash: %v", err)
	}
	// a block which is too large to be sent again is refused, whatever else it is
	tx := types.NewTransaction(0, common.Address{1}, common.Big1, 21000, common.Big1, make([]byte, reproposal.MaxProposalSize))
	large := types.NewBlock(block.Header(), &types.Body{Transactions: types.Transactions{tx}}, nil, trie.NewStackTrie(nil))
	if _, err := c.engine.Verify(large); !errors.Is(err, reproposal.ErrTooLarge) {
		t.Fatalf("a block of %v: %v", large.Size(), err)
	}
	// a block which is in the future waits
	h = block.Header()
	h.Time = uint64(time.Now().Unix()) + 3600
	if d, err := c.engine.Verify(types.NewBlockWithHeader(h)); !errors.Is(err, consensus.ErrFutureBlock) || d <= 0 {
		t.Fatalf("future: %v %v", d, err)
	}
}

func TestEngineIdentity(t *testing.T) {
	c := newChain(t, 4)
	if c.engine.ProtocolOld().Consensus != "hotstuff" || c.engine.ProtocolOld().Name != "eth" {
		t.Fatalf("protocol %+v", c.engine.ProtocolOld())
	}
	name, codes := c.engine.Protocol()
	if name != "hotstuff" || codes != 1 {
		t.Fatalf("capability %s/%d", name, codes)
	}
	if got, _ := c.engine.Author(&types.Header{Coinbase: c.addrs[2]}); got != c.addrs[2] {
		t.Fatalf("author %v", got)
	}
	if err := c.engine.VerifyUncles(c.chain, types.NewBlockWithHeader(&types.Header{}).WithBody(types.Body{Uncles: []*types.Header{{}}})); !errors.Is(err, errInvalidUncleHash) {
		t.Fatalf("uncles: %v", err)
	}
	if c.engine.CalcDifficulty(c.chain, 0, nil).Cmp(common.Big1) != 0 {
		t.Fatal("difficulty")
	}
	// the validators of block 1 are the ones of the genesis, those of a block beyond the chain are not known
	if v := c.engine.Validators(1); v.Size() != 4 {
		t.Fatalf("validators of block 1: %d", v.Size())
	}
	if v := c.engine.Validators(99); v.Size() != 0 {
		t.Fatalf("validators of a block which is not known: %d", v.Size())
	}
}

// Verify executes the proposal: a block whose state root, gas or receipts are not what its transactions give is not
// prepared. A quorum which prepared such a block could never import it, and every later justification would carry it.
func TestVerifyExecutesTheProposal(t *testing.T) {
	c := newChain(t, 4)
	block := c.next(t, c.chain.Genesis())
	if _, err := c.engine.Verify(block); err != nil {
		t.Fatalf("the good block: %v", err)
	}
	for name, mutate := range map[string]func(*types.Header){
		"state root":    func(h *types.Header) { h.Root = common.Hash{1} },
		"gas used":      func(h *types.Header) { h.GasUsed = 21000 },
		"receipts root": func(h *types.Header) { h.ReceiptHash = common.Hash{2} },
	} {
		h := block.Header()
		mutate(h)
		if _, err := c.engine.Verify(types.NewBlockWithHeader(h)); err == nil {
			t.Errorf("a block with a wrong %s was verified", name)
		}
	}
}

// A header with more seals than validators is refused before the signatures are recovered.
func TestMoreSealsThanValidatorsAreRefusedAtOnce(t *testing.T) {
	c := newChain(t, 4)
	block := c.next(t, c.chain.Genesis())
	junk := make([][]byte, 5)
	for i := range junk {
		junk[i] = make([]byte, types.BFTExtraSeal) // would not recover: the check which counts comes first
		junk[i][0] = byte(i + 1)
	}
	if err := c.verify(sealed(t, block, junk, 0)); !errors.Is(err, types.ErrInvalidCommittedSeals) {
		t.Fatalf("got %v, want the seals to be refused by their number", err)
	}
}

// The core is never blocked by the commit of a block which nobody waits for in Seal: a second commit goes to the
// fetcher instead of the channel which holds only one.
func TestCommitDoesNotBlock(t *testing.T) {
	c := newChain(t, 4)
	var enqueued []common.Hash
	c.engine.SetEnqueuer(enqueuerFunc(func(id string, b *types.Block) { enqueued = append(enqueued, b.Hash()) }))
	first := c.next(t, c.chain.Genesis())
	c.engine.setProposed(first.Hash())

	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 3; i++ {
			if err := c.engine.Commit(first, c.seals(first, 0, 0, 1, 2), big.NewInt(0)); err != nil {
				t.Error(err)
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Commit blocked on a channel which nobody reads")
	}
	if len(enqueued) != 2 {
		t.Fatalf("%d blocks went to the fetcher, want 2 (one is in the channel)", len(enqueued))
	}
}

// A vote is sent to the leader only. To itself it is posted to the core; to a validator which is not connected it fails
// (the validators of a HotStuff chain are a full mesh), and it never goes to a validator by the gossip.
func TestSendToTheLeader(t *testing.T) {
	c := newChain(t, 4)
	var got atomic.Int32
	sub := c.engine.EventMux().Subscribe(istanbul.MessageEvent{})
	defer sub.Unsubscribe()
	go func() {
		for range sub.Chan() {
			got.Add(1)
		}
	}()
	if err := c.engine.Send(c.addrs[0], []byte{1, 2, 3}); err != nil {
		t.Fatalf("to itself: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for got.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if got.Load() != 1 {
		t.Fatalf("%d messages posted to the core, want 1", got.Load())
	}
	if err := c.engine.Send(c.addrs[1], []byte{1}); !errors.Is(err, errNoPeers) {
		t.Fatalf("to a validator without a broadcaster: %v", err)
	}
}

// The safety data is a file: written whole, read back by another run of the node, and the one of a run which died in the
// middle of a write (the temporary file) is not taken for it.
func TestSafetyDataFile(t *testing.T) {
	c := newChain(t, 4)
	path := filepath.Join(t.TempDir(), "hotstuff-safety")
	cfg := &params.HotStuffConfig{BlockPeriod: 1}
	first := newAt(t, cfg, c.keys[0], rawdb.NewMemoryDatabase(), path)
	if data, err := first.LoadState(); err != nil || !bytes.Equal(data, hsCore.EmptyRecord()) {
		t.Fatalf("the first start writes an empty record: %x %v", data, err)
	}
	if err := first.SaveState([]byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := first.SaveState([]byte("two")); err != nil {
		t.Fatal(err)
	}
	// another run of the node
	second := newAt(t, cfg, c.keys[0], rawdb.NewMemoryDatabase(), path)
	if data, err := second.LoadState(); err != nil || string(data) != "two" {
		t.Fatalf("read back %q %v, want the last one", data, err)
	}
	// a write which stopped in the middle leaves the temporary file only
	if err := os.WriteFile(path+".tmp", []byte("half"), 0o600); err != nil {
		t.Fatal(err)
	}
	third := newAt(t, cfg, c.keys[0], rawdb.NewMemoryDatabase(), path)
	if data, _ := third.LoadState(); string(data) != "two" {
		t.Fatalf("the temporary file was taken for the data: %q", data)
	}
	// an unwritable place is an error: no vote is sent after it
	missing := filepath.Join(t.TempDir(), "no", "such", "dir", "file")
	if _, err := New(cfg, c.keys[0], rawdb.NewMemoryDatabase(), &vm.Config{}, missing); err == nil {
		t.Fatal("a node started with a safety file which can not be written")
	}
	bad := newAt(t, cfg, c.keys[0], rawdb.NewMemoryDatabase(), filepath.Join(t.TempDir(), "hotstuff-safety"))
	bad.statePath = missing
	if err := bad.SaveState([]byte("x")); err == nil {
		t.Fatal("a save into a directory which does not exist went well")
	}
}

// The header of a QBFT chain is not a header of this engine (and the other way round): the digest says which.
func TestOtherEnginesDigestIsRefused(t *testing.T) {
	c := newChain(t, 4)
	block := c.next(t, c.chain.Genesis())
	h := block.Header()
	h.MixDigest = types.QBFTDigest
	b := types.NewBlockWithHeader(h)
	if err := c.verify(sealed(t, b, c.seals(b, 0, 0, 1, 2), 0)); !errors.Is(err, errInvalidMixDigest) {
		t.Fatalf("a QBFT header: %v", err)
	}
}

func newAt(t *testing.T, cfg *params.HotStuffConfig, key *ecdsa.PrivateKey, db ethdb.Database, path string) *Backend {
	t.Helper()
	b, err := New(cfg, key, db, &vm.Config{}, path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// aggregate is the BLS certificate of the validators ids for the block with the round, as the core makes it.
func (c *chain) aggregate(block *types.Block, round uint32, ids ...int) [][]byte {
	parent := c.chain.GetHeader(block.ParentHash(), block.NumberU64()-1)
	committee, err := c.engine.committee(c.chain, parent, nil)
	if err != nil {
		panic(err)
	}
	message := committee.Message(block.Header().SealHashWithRound(round).Bytes())
	signatures := map[common.Address][]byte{}
	for _, i := range ids {
		signatures[c.addrs[i]] = c.secrets[i].Sign(message).Marshal()
	}
	aggregate, bitmap, err := blscert.Aggregate(committee.Order, signatures)
	if err != nil {
		panic(err)
	}
	return [][]byte{aggregate, bitmap}
}
