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

package chainedhotstuff

import (
	"context"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// realChain is a node of one validator on a real blockchain: the engine, the chain, and a worker which builds the blocks
// with transactions which change the state.
type realChain struct {
	t     *testing.T
	b     *Backend
	chain *core.BlockChain
	cfg   *params.ChainConfig
	db    ethdbDB
	fkey  interface{}
}

type ethdbDB = interface {
	Close() error
}

func newRealChain(t *testing.T, cache *core.CacheConfig) (*Backend, *core.BlockChain, *params.ChainConfig, *types.Block, func(uint64) *types.Block, func()) {
	key, _ := crypto.GenerateKey()
	addr := crypto.PubkeyToAddress(key.PublicKey)
	cfg := &params.ChainConfig{ChainID: big.NewInt(1337), ChainedHotStuff: &params.ChainedHotStuffConfig{Validators: []common.Address{addr}, RoundTimeout: 500}}
	db := rawdb.NewMemoryDatabase()
	fkey, _ := crypto.GenerateKey()
	gspec := core.Genesis{Alloc: core.GenesisAlloc{crypto.PubkeyToAddress(fkey.PublicKey): {Balance: new(big.Int).Mul(big.NewInt(1e9), big.NewInt(1e18))}},
		Config: cfg, GasLimit: 30000000, Difficulty: big.NewInt(1), Mixhash: types.ChainedHotStuffDigest, ExtraData: make([]byte, types.BFTExtraVanity), Timestamp: 1}
	genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	b, err := New(cfg.ChainedHotStuff, key, db, "")
	require.NoError(t, err)
	b.period = 0
	chain, err := core.NewBlockChain(db, cache, cfg, b, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)

	// the blocks are made on a copy of the chain (state of the parent): a block with a transaction on the head
	db2 := rawdb.NewMemoryDatabase()
	gspec.MustCommit(db2, triedb.NewDatabase(db2, triedb.HashDefaults))
	nonce := uint64(0)
	signer := types.HomesteadSigner{}
	// build returns the block on the head of the chain which the worker would hand to Seal
	build := func(_ uint64) *types.Block {
		parentHeader := chain.CurrentBlock()
		parent := chain.GetBlock(parentHeader.Hash(), parentHeader.Number.Uint64())
		gen, _ := core.GenerateChain(cfg, parent, b, db2, 1, func(_ int, g *core.BlockGen) {
			tx, err := types.SignTx(types.NewTransaction(nonce, common.Address{9}, big.NewInt(1), 21000, big.NewInt(0), nil), signer, fkey)
			require.NoError(t, err)
			g.SetCoinbase(addr)
			g.AddTx(tx)
		})
		nonce++
		h := gen[0].Header()
		h.MixDigest = types.ChainedHotStuffDigest
		h.Coinbase = addr
		h.Extra = make([]byte, types.BFTExtraVanity)
		h.Difficulty = big.NewInt(1)
		return gen[0].WithSeal(h)
	}
	return b, chain, cfg, genesis, build, func() { _ = db.Close() }
}

// runWorker makes blocks like the miner: Seal on every head, until the chain has the number of blocks.
func runWorker(t *testing.T, b *Backend, chain *core.BlockChain, build func(uint64) *types.Block, blocks uint64) {
	for chain.CurrentBlock().Number.Uint64() < blocks {
		head := chain.CurrentBlock().Number.Uint64()
		block := build(head)
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() { defer close(done); _, _ = b.Seal(chain, block, stop) }()
		deadline := time.Now().Add(20 * time.Second)
		for chain.CurrentBlock().Number.Uint64() == head {
			require.True(t, time.Now().Before(deadline), "no block after the head %d", head)
			time.Sleep(2 * time.Millisecond)
		}
		close(stop)
		<-done
	}
}

// One validator on a real blockchain: the proposals are executed as side blocks, the head is the block of the QC (so each block
// is the head a round later), SetFinalized follows the 3-chain rule, and the chain verifies every block with the rules of the engine.
func TestRealChainOneValidator(t *testing.T) {
	b, chain, _, _, build, closeDB := newRealChain(t, nil)
	defer closeDB()
	require.NoError(t, b.Start(context.Background(), chain, func() *types.Block {
		h := chain.CurrentBlock()
		return chain.GetBlock(h.Hash(), h.Number.Uint64())
	}, nil))
	defer b.Stop()
	runWorker(t, b, chain, build, 12)
	head := chain.CurrentBlock().Number.Uint64()
	assert.GreaterOrEqual(t, head, uint64(12))
	fin := chain.CurrentFinalBlock()
	require.NotNil(t, fin, "the 3-chain rule finalized blocks")
	assert.GreaterOrEqual(t, fin.Number.Uint64(), head-3)
	assert.LessOrEqual(t, fin.Number.Uint64(), head, "the finalized block is an ancestor of the head")
	// every block on the chain is a block of the rules: its QC holds, its leader is the validator
	for n := uint64(1); n <= head; n++ {
		blk := chain.GetBlockByNumber(n)
		require.NotNil(t, blk)
		require.NoError(t, b.VerifyHeader(chain, blk.Header(), true), "block %d", n)
		require.NoError(t, b.VerifySeal(chain, blk.Header()))
		assert.Equal(t, b.address, blk.Coinbase())
	}
	st := (&API{b: b}).Status()
	assert.True(t, st.Running)
	assert.Equal(t, b.address, st.Leader)
	assert.GreaterOrEqual(t, st.Committed, head-3)
}

// A block which is a side block of the chain (a certified-late one) stays in the database with its state, and the head can be put on
// it again: SetCanonical to the block of the highest QC after something else moved the head.
func TestRealChainHeadIsPutBack(t *testing.T) {
	b, chain, _, _, build, closeDB := newRealChain(t, nil)
	defer closeDB()
	head := func() *types.Block {
		h := chain.CurrentBlock()
		return chain.GetBlock(h.Hash(), h.Number.Uint64())
	}
	require.NoError(t, b.Start(context.Background(), chain, head, nil))
	defer b.Stop()
	runWorker(t, b, chain, build, 6)
	qc := b.core.Snapshot().QCHigh
	require.Equal(t, qc.Hash, head().Hash())
	// the sync imports a child of the head (a block of the chain with its QC, which this node has as a side block)
	child := build(0)
	e := &types.JolteonExtra{}
	_ = e
	_ = child
	// move the head back by hand to the parent of the head: the engine puts it on the block of qc_high at the next event
	parent := chain.GetBlock(head().ParentHash(), head().NumberU64()-1)
	_, err := chain.SetCanonical(parent)
	require.NoError(t, err)
	require.NoError(t, b.NewChainHead())
	waitFor(t, "the head is back on the block of the highest QC", 10*time.Second, func() bool { return head().Hash() == b.core.Snapshot().QCHigh.Hash })
}

// crashAfter makes blocks, stops without stopping the chain (what a crash does), and opens the database again: the head before and after.
func crashAfter(t *testing.T, blocks uint64, cache func() *core.CacheConfig) (before, after uint64) {
	b, chain, cfg, _, build, closeDB := newRealChain(t, cache())
	defer closeDB()
	head := func() *types.Block {
		h := chain.CurrentBlock()
		return chain.GetBlock(h.Hash(), h.Number.Uint64())
	}
	require.NoError(t, b.Start(context.Background(), chain, head, nil))
	runWorker(t, b, chain, build, blocks)
	before = chain.CurrentBlock().Number.Uint64()
	b.Stop()
	reopened, err := core.NewBlockChain(b.db, cache(), cfg, b, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	return before, reopened.CurrentBlock().Number.Uint64()
}

// The blocks which are inserted as side blocks add to the time which makes the trie flush: a node which crashes finds a head
// near the one it had (the state of the blocks behind the 128 which are kept in memory is on disk), and not the genesis. This is the
// fix of the flush for InsertBlockWithoutSetHead. The snapshot is off here: with it a crash goes back to what the snapshot has.
func TestStateIsFlushedForSideBlocks(t *testing.T) {
	cache := func() *core.CacheConfig {
		c := core.DefaultCacheConfigWithScheme("hash")
		c.TrieTimeLimit = time.Nanosecond
		c.SnapshotLimit = 0
		return c
	}
	before, after := crashAfter(t, 160, cache)
	t.Logf("head before the crash %d, after %d", before, after)
	assert.GreaterOrEqual(t, after, uint64(30), "the state was flushed: the head did not go back to the start")
}

// In archive mode the state of every block is written, and the head is where it was after a crash, with the snapshot too.
func TestArchiveModeKeepsTheHead(t *testing.T) {
	archive := func() *core.CacheConfig {
		c := core.DefaultCacheConfigWithScheme("hash")
		c.TrieDirtyDisabled = true
		return c
	}
	before, after := crashAfter(t, 60, archive)
	t.Logf("head before the crash %d, after %d", before, after)
	assert.Equal(t, before, after)
}
