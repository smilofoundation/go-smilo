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
	"testing"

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

// A validator votes for a proposal after it has stored it. On a chain with "receiptsLimitBlock" one whose receipts are too
// large for a node which syncs is not stored; without the rule it is.
func TestProposalWithLargeReceipts(t *testing.T) {
	sender, _ := crypto.GenerateKey()
	require.NoError(t, storeLargeProposal(t, sender, false), "without the rule")
	err := storeLargeProposal(t, sender, true)
	require.True(t, errors.Is(err, core.ErrReceiptsTooLarge), "%v", err)
}

// storeLargeProposal stores the first block of a chain of four validators, whose receipts are 12.5 MiB.
func storeLargeProposal(t *testing.T, sender *ecdsa.PrivateKey, limited bool) error {
	keys := make([]*ecdsa.PrivateKey, 4)
	addrs := make([]common.Address, 4)
	for i := range keys {
		keys[i], _ = crypto.GenerateKey()
		addrs[i] = crypto.PubkeyToAddress(keys[i].PublicKey)
	}
	cfg := &params.ChainConfig{ChainID: big.NewInt(1337), NoSmiloPay: true, MonadBFT: &params.MonadBFTConfig{Validators: addrs, RoundTimeout: 500}}
	if limited {
		cfg.ReceiptsLimitBlock = new(big.Int)
	}
	gspec := core.Genesis{Alloc: core.GenesisAlloc{crypto.PubkeyToAddress(sender.PublicKey): {Balance: new(big.Int).Lsh(common.Big1, 100)}},
		Config: cfg, GasLimit: 2 * reproposaltest.LogGas, Difficulty: big.NewInt(1), Mixhash: types.MonadDigest, ExtraData: make([]byte, types.BFTExtraVanity), Timestamp: 1}
	db, db2 := rawdb.NewMemoryDatabase(), rawdb.NewMemoryDatabase()
	defer db.Close()
	genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	gspec.MustCommit(db2, triedb.NewDatabase(db2, triedb.HashDefaults))
	leader := 1 // of view 1
	b, err := New(cfg.MonadBFT, keys[leader], db, "")
	require.NoError(t, err)
	b.period = 0
	chain, err := core.NewBlockChain(db, nil, cfg, b, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	b.chain = chain

	gen, _ := core.GenerateChain(cfg, genesis, b, db2, 1, func(_ int, g *core.BlockGen) {
		tx, err := types.SignTx(reproposaltest.LogTx(0, 100, new(big.Int)), types.HomesteadSigner{}, sender)
		require.NoError(t, err)
		g.SetCoinbase(addrs[leader])
		g.AddTx(tx)
	})
	header := gen[0].Header()
	header.MixDigest, header.Coinbase, header.Extra, header.Difficulty = types.MonadDigest, addrs[leader], make([]byte, types.BFTExtraVanity), big.NewInt(1)
	extra := &types.MonadExtra{BlockView: 1, QC: &types.MonadQC{BlockHash: genesis.Hash()}}
	require.NoError(t, types.SetMonadExtra(header, extra))
	hash, err := types.MonadSealHash(header)
	require.NoError(t, err)
	extra.Seal, err = crypto.Sign(hash.Bytes(), keys[leader])
	require.NoError(t, err)
	require.NoError(t, types.SetMonadExtra(header, extra))
	return (&chainBackend{b: b}).StoreBlock(gen[0].WithSeal(header))
}
