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
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// crashHead makes a chain of blocks which change the state with the engine on a real blockchain, reopens the database
// without a clean stop (what a crash does), and returns the head before and after.
func crashHead(t *testing.T, blocks int, cache func() *core.CacheConfig) (before, after uint64) {
	key, _ := crypto.GenerateKey()
	addr := crypto.PubkeyToAddress(key.PublicKey)
	cfg := &params.ChainConfig{ChainID: big.NewInt(1337), Raft: &params.RaftConfig{Members: []common.Address{addr}, BlockPeriod: 1}}
	db := rawdb.NewMemoryDatabase()
	fkey, _ := crypto.GenerateKey()
	gspec := core.Genesis{Alloc: core.GenesisAlloc{crypto.PubkeyToAddress(fkey.PublicKey): {Balance: new(big.Int).Mul(big.NewInt(1e9), big.NewInt(1e18))}},
		Config: cfg, GasLimit: 30000000, Difficulty: big.NewInt(1), Mixhash: types.RaftDigest, ExtraData: make([]byte, 97), Timestamp: 1}
	genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	b, err := New(cfg.Raft, key, db, "")
	require.NoError(t, err)
	chain, err := core.NewBlockChain(db, cache(), cfg, b, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)

	// the same blocks are made on a copy of the chain, which is the one the blocks are generated on
	db2 := rawdb.NewMemoryDatabase()
	gspec.MustCommit(db2, triedb.NewDatabase(db2, triedb.HashDefaults))
	parent := genesis
	signer := types.HomesteadSigner{}
	for i := 0; i < blocks; i++ {
		gen, _ := core.GenerateChain(cfg, parent, b, db2, 1, func(_ int, g *core.BlockGen) {
			tx, err := types.SignTx(types.NewTransaction(uint64(i), common.Address{9}, big.NewInt(1), 21000, big.NewInt(0), nil), signer, fkey)
			require.NoError(t, err)
			g.SetCoinbase(addr)
			g.AddTx(tx)
		})
		h := gen[0].Header()
		h.Time = parent.Time() + 1
		h.Extra = make([]byte, types.RaftExtraVanity+types.RaftExtraSeal)
		h.MixDigest = types.RaftDigest
		h.Difficulty = big.NewInt(1)
		hash, err := types.RaftSealHash(h)
		require.NoError(t, err)
		sig, err := crypto.Sign(hash.Bytes(), key)
		require.NoError(t, err)
		copy(h.Extra[types.RaftExtraVanity:], sig)
		blk := gen[0].WithSeal(h)
		_, err = chain.InsertChain(types.Blocks{blk})
		require.NoError(t, err, "block %d", i+1)
		parent = blk
	}
	before = chain.CurrentBlock().Number.Uint64()
	reopened, err := core.NewBlockChain(db, cache(), cfg, b, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	return before, reopened.CurrentBlock().Number.Uint64()
}

// The node keeps the state of the chain in memory and writes it to disk now and then, and the log of the engine is cut
// behind a window of entries: a node which crashes with the default settings finds its head far behind what the log
// applied, and that is more than the log has. A chain of Raft has to keep the state of every block on disk (archive mode).
// Both halves of that sentence are checked here, on a real blockchain.
func TestHeadAfterACrash(t *testing.T) {
	const blocks = 60
	before, after := crashHead(t, blocks, func() *core.CacheConfig { return core.DefaultCacheConfigWithScheme("hash") })
	require.Equal(t, uint64(blocks), before)
	require.Less(t, after, before, "with the default settings the head goes back after a crash: the docs say it, and say to run archive")

	archive := func() *core.CacheConfig {
		c := core.DefaultCacheConfigWithScheme("hash")
		c.TrieDirtyDisabled = true
		return c
	}
	before, after = crashHead(t, blocks, archive)
	require.Equal(t, uint64(blocks), before)
	require.Equal(t, before, after, "in archive mode the head is where it was")
}
