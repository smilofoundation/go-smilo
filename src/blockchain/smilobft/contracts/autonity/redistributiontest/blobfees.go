// Copyright 2026 The go-smilo Authors
// This file is part of the go-smilo library.
//
// The go-smilo library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-smilo library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-smilo library. If not, see <http://www.gnu.org/licenses/>.

// Package redistributiontest checks what an Istanbul or SportDAO chain pays its stake holders out of the fees of a
// block. The engines differ only in how they make a header.
package redistributiontest

import (
	"crypto/ecdsa"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/misc/eip1559"
	"go-smilo/src/blockchain/smilobft/consensus/misc/eip4844"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// Genesis turns the genesis of a test chain of one validator into one of the Cancun fork, with a base fee of zero (so
// that a transaction may offer a gas price of 0) and funds for the key. The config of the tests is shared, so it is
// copied.
func Genesis(genesis *core.Genesis, key *ecdsa.PrivateKey) {
	genesis.Alloc[crypto.PubkeyToAddress(key.PublicKey)] = core.GenesisAccount{Balance: new(big.Int).Lsh(common.Big1, 100)}
	genesis.GasLimit = 8_000_000
	genesis.BaseFee = new(big.Int)

	config := *genesis.Config
	zero := uint64(0)
	config.BerlinBlock, config.LondonBlock = new(big.Int), new(big.Int)
	config.ShanghaiTime, config.CancunTime = &zero, &zero
	config.BlobScheduleConfig = params.DefaultBlobSchedule

	contract := *config.AutonityContractConfig
	contract.Deployer = common.Address{9}
	config.AutonityContractConfig = &contract
	genesis.Config = &config
}

// BlobFees builds blocks with blob transactions as the miner does, imports them, and checks that the fees of the blobs
// are shared with the stake holders as the fees of the gas are. The one validator of the chain is its only stake holder,
// so it gets all of them, on top of the reward of the block. makeHeader gives the header of the engine for a child of the
// parent.
func BlobFees(t *testing.T, chain *core.BlockChain, engine consensus.Engine, key *ecdsa.PrivateKey, validator common.Address, makeHeader func(parent *types.Block) *types.Header) {
	config := chain.Config()
	signer := types.LatestSigner(config)
	contract, err := config.AutonityContractConfig.GetContractAddress()
	require.NoError(t, err)

	nonce := uint64(0)
	blobTx := func(tip int64) *types.Transaction {
		tx, err := types.SignTx(types.NewTx(&types.BlobTx{
			ChainID:    uint256.MustFromBig(config.ChainID),
			Nonce:      nonce,
			GasTipCap:  uint256.NewInt(uint64(tip)),
			GasFeeCap:  uint256.NewInt(1000),
			Gas:        params.TxGas,
			To:         common.Address{0xbb},
			Value:      new(uint256.Int),
			BlobFeeCap: uint256.NewInt(100),
			BlobHashes: []common.Hash{{0x01, 1}, {0x01, 2}},
		}), signer, key)
		require.NoError(t, err)
		nonce++
		return tx
	}
	plainTx := func(price int64) *types.Transaction {
		tx, err := types.SignTx(types.NewTransaction(nonce, common.Address{0xbb}, new(big.Int), params.TxGas, big.NewInt(price), nil), signer, key)
		require.NoError(t, err)
		nonce++
		return tx
	}

	parent := chain.Genesis()
	// build makes the next block with the transactions, as the worker of the miner does, and imports it.
	build := func(txs ...*types.Transaction) types.Receipts {
		statedb, vaultState, err := chain.StateAtHeader(parent.Header())
		require.NoError(t, err)

		header := makeHeader(parent)
		header.GasLimit = parent.GasLimit()
		require.NoError(t, engine.Prepare(chain, header))
		header.BaseFee = eip1559.CalcBaseFee(config, parent.Header())
		excess, used := eip4844.CalcExcessBlobGas(config, parent.Header(), header.Time), uint64(0)
		header.ExcessBlobGas, header.BlobGasUsed, header.ParentBeaconRoot = &excess, &used, new(common.Hash)
		vmenv := vm.NewEVM(core.NewEVMBlockContext(header, chain, nil), vm.TxContext{}, statedb, statedb, config, vm.Config{})
		core.ProcessBeaconBlockRoot(common.Hash{}, vmenv, statedb)

		var receipts types.Receipts
		gas := new(core.GasPool).AddGas(header.GasLimit)
		for i, tx := range txs {
			statedb.SetTxContext(tx.Hash(), i)
			receipt, _, err := core.ApplyTransaction(config, chain, nil, gas, statedb, vaultState, header, tx, &header.GasUsed, vm.Config{})
			require.NoError(t, err)
			*header.BlobGasUsed += receipt.BlobGasUsed
			receipts = append(receipts, receipt)
		}
		require.NoError(t, chain.RedistributeFees(header, txs, receipts, statedb))
		// a block of a Shanghai chain has an empty list of withdrawals
		block, err := engine.Finalize(chain, header, statedb, txs, nil, receipts, []*types.Withdrawal{})
		require.NoError(t, err)
		sealed, err := engine.Seal(chain, block, nil)
		require.NoError(t, err)
		// the import executes the block again, redistribution included, and has to reach the same state root
		_, err = chain.InsertChain(types.Blocks{sealed})
		require.NoError(t, err)
		parent = sealed
		return receipts
	}
	// build1 builds the next block and tells what the validator and the contract gained by it.
	gains := func(txs ...*types.Transaction) (types.Receipts, *big.Int, *big.Int) {
		balances := func() (*big.Int, *big.Int) {
			statedb, _, err := chain.StateAt(parent.Root())
			require.NoError(t, err)
			return statedb.GetBalance(validator).ToBig(), statedb.GetBalance(contract).ToBig()
		}
		// the next block is one block period after this one, which was made now: it must not be in the future
		time.Sleep(2 * time.Second)
		validatorBefore, contractBefore := balances()
		receipts := build(txs...)
		validatorAfter, contractAfter := balances()
		return receipts, validatorAfter.Sub(validatorAfter, validatorBefore), contractAfter.Sub(contractAfter, contractBefore)
	}

	// the contract is deployed with the first block, and the fees of that block are not shared
	build()
	// what the validator gets for a block without transactions: the reward of the block
	_, reward, kept := gains()
	require.Equal(t, "0", kept.String())

	// check builds a block with the transactions, which offer the gas prices, and checks who got its fees.
	check := func(name string, prices []int64, txs ...*types.Transaction) {
		receipts, gain, kept := gains(txs...)
		amount, blobFees := new(big.Int), new(big.Int)
		for i, receipt := range receipts {
			amount.Add(amount, new(big.Int).Mul(new(big.Int).SetUint64(receipt.GasUsed), big.NewInt(prices[i])))
			if receipt.BlobGasUsed > 0 {
				blobFees.Add(blobFees, new(big.Int).Mul(new(big.Int).SetUint64(receipt.BlobGasUsed), receipt.BlobGasPrice))
			}
		}
		require.True(t, blobFees.Sign() > 0, "%s: the block has no blob fee", name)
		amount.Add(amount, blobFees)

		require.Equal(t, "0", kept.String(), "%s: what the contract kept of the %v of fees, of which blobs %v", name, amount, blobFees)
		require.Equal(t, amount.String(), gain.Sub(gain, reward).String(), "%s: what the validator got besides the reward", name)
	}
	check("a blob transaction and a plain one", []int64{7, 1000}, blobTx(7), plainTx(1000))
	check("a block whose only fee is for its blobs", []int64{0}, blobTx(0))
}
