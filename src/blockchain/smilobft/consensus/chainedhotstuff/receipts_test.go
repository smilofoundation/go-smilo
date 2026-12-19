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
	"crypto/ecdsa"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/reproposal/reproposaltest"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// On a chain with "receiptsLimitBlock" a proposal whose receipts are too large for a node which syncs is not stored, so it
// gets no vote: a network of one validator stays where it was, and goes on with the next block which is within the limit.
// Without the rule the same block is committed.
func TestProposalWithLargeReceipts(t *testing.T) {
	key, _ := crypto.GenerateKey()
	for _, limited := range []bool{false, true} {
		testProposalWithLargeReceipts(t, key, limited)
	}
}

func testProposalWithLargeReceipts(t *testing.T, sender *ecdsa.PrivateKey, limited bool) {
	key, _ := crypto.GenerateKey()
	addr := crypto.PubkeyToAddress(key.PublicKey)
	cfg := &params.ChainConfig{ChainID: big.NewInt(1337), NoSmiloPay: true, ChainedHotStuff: &params.ChainedHotStuffConfig{Validators: []common.Address{addr}, RoundTimeout: 500}}
	if limited {
		cfg.ReceiptsLimitBlock = new(big.Int)
	}
	gspec := core.Genesis{Alloc: core.GenesisAlloc{crypto.PubkeyToAddress(sender.PublicKey): {Balance: new(big.Int).Lsh(common.Big1, 100)}},
		Config: cfg, GasLimit: 2 * reproposaltest.LogGas, Difficulty: big.NewInt(1), Mixhash: types.ChainedHotStuffDigest, ExtraData: make([]byte, types.BFTExtraVanity), Timestamp: 1}
	db, db2 := rawdb.NewMemoryDatabase(), rawdb.NewMemoryDatabase()
	defer db.Close()
	gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	gspec.MustCommit(db2, triedb.NewDatabase(db2, triedb.HashDefaults))
	b, err := New(cfg.ChainedHotStuff, key, db, "")
	require.NoError(t, err)
	b.period = 0
	chain, err := core.NewBlockChain(db, nil, cfg, b, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	head := func() *types.Block {
		h := chain.CurrentBlock()
		return chain.GetBlock(h.Hash(), h.Number.Uint64())
	}
	require.NoError(t, b.Start(context.Background(), chain, head, nil))
	defer b.Stop()

	// seal hands the engine a block on the head which logs 128 KiB as often as told, and reports whether it was committed
	seal := func(times byte, wait time.Duration) bool {
		at := head()
		gen, _ := core.GenerateChain(cfg, at, b, db2, 1, func(_ int, g *core.BlockGen) {
			tx, err := types.SignTx(reproposaltest.LogTx(0, times, new(big.Int)), types.HomesteadSigner{}, sender)
			require.NoError(t, err)
			g.SetCoinbase(addr)
			g.AddTx(tx)
		})
		h := gen[0].Header()
		h.MixDigest, h.Coinbase, h.Extra, h.Difficulty = types.ChainedHotStuffDigest, addr, make([]byte, types.BFTExtraVanity), big.NewInt(1)
		stop, done := make(chan struct{}), make(chan struct{})
		block := gen[0].WithSeal(h)
		go func() { defer close(done); _, _ = b.Seal(chain, block, stop) }()
		defer func() { close(stop); <-done }()
		for deadline := time.Now().Add(wait); time.Now().Before(deadline); time.Sleep(2 * time.Millisecond) {
			if head().NumberU64() > at.NumberU64() {
				return true
			}
		}
		return false
	}
	if !limited {
		require.True(t, seal(100, 30*time.Second), "without the rule a block with 12.5 MiB of receipts is committed")
		return
	}
	require.False(t, seal(100, 5*time.Second), "a block with 12.5 MiB of receipts must not be committed")
	require.True(t, seal(10, 30*time.Second), "a block with 1.3 MiB of receipts is committed")
}
