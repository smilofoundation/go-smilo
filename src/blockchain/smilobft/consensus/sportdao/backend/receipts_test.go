// Copyright 2019 The go-smilo Authors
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
	"crypto/ecdsa"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/reproposal/reproposaltest"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// On a chain with "receiptsLimitBlock" a validator does not prepare a block whose receipts are too large for a node which syncs. The transactions of a proposal
// are executed from the second block on, so the first one is committed.
func TestVerifyRefusesLargeReceipts(t *testing.T) {
	key, _ := crypto.GenerateKey()
	for _, limited := range []bool{false, true} {
		testVerifyLargeReceipts(t, key, limited)
	}
}

func testVerifyLargeReceipts(t *testing.T, key *ecdsa.PrivateKey, limited bool) {
	chain, engine, err := newBlockChainWithGenesis(1, func(genesis *core.Genesis) {
		genesis.Alloc[crypto.PubkeyToAddress(key.PublicKey)] = core.GenesisAccount{Balance: new(big.Int).Lsh(common.Big1, 100)}
		genesis.GasLimit = 2 * reproposaltest.LogGas
		// the Autonity contract is deployed with the first block; the config of the tests is shared, so a copy of it
		config := *genesis.Config
		contract := *config.AutonityContractConfig
		contract.Deployer = common.Address{9}
		config.AutonityContractConfig = &contract
		config.ReceiptsLimitBlock = nil
		if limited {
			config.ReceiptsLimitBlock = new(big.Int)
		}
		genesis.Config = &config
	})
	require.NoError(t, err)
	first, err := makeBlock(chain, engine, chain.Genesis())
	require.NoError(t, err)
	_, err = chain.InsertChain(types.Blocks{first})
	require.NoError(t, err)

	// the second block is one block period after the first, which was made now: it must not be in the future
	time.Sleep(time.Duration(engine.config.BlockPeriod+1) * time.Second)

	proposal := func(times byte) *types.Block {
		header := makeHeader(first, engine.config)
		header.GasLimit = first.GasLimit()
		require.NoError(t, engine.Prepare(chain, header))
		state, txs, receipts, err := reproposaltest.Execute(chain, header, first.Header(), key, times)
		require.NoError(t, err)
		block, err := engine.Finalize(chain, header, state, txs, nil, receipts, nil)
		require.NoError(t, err)
		block, err = engine.updateBlock(block)
		require.NoError(t, err)
		return block
	}
	_, err = engine.Verify(proposal(10))
	require.NoError(t, err, "a block with 1.3 MiB of receipts")
	_, err = engine.Verify(proposal(100))
	if !limited {
		require.NoError(t, err, "without the rule")
		return
	}
	require.True(t, errors.Is(err, core.ErrReceiptsTooLarge), "a block with 12.5 MiB of receipts: %v", err)
}
