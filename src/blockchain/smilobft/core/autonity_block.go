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

package core

import (
	"math/big"

	"go-smilo/src/blockchain/smilobft/contracts/autonity"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// An Istanbul or SportDAO chain with the Autonity contract has two rules for its blocks besides those of the EVM: the
// lowest gas price of the contract, and the redistribution of the fees of the block. An import enforces them
// (StateProcessor.Process), so whoever builds a block has to follow them too: both use the functions below.

// hasBlockRules reports whether a chain has the rules of the Autonity contract.
func hasBlockRules(config *params.ChainConfig, contract *autonity.Contract) bool {
	return (config.Istanbul != nil || config.SportDAO != nil) && contract != nil
}

// minGasPrice is the lowest gas price a transaction of the block of the header may offer; zero if there is none.
// statedb is the state of the parent.
func minGasPrice(config *params.ChainConfig, contract *autonity.Contract, header *types.Header, statedb *state.StateDB) *big.Int {
	price := new(big.Int)
	if hasBlockRules(config, contract) {
		if minimum, err := contract.GetMinimumGasPrice(header, statedb); err == nil {
			price.SetUint64(minimum)
		}
	}
	return price
}

// redistributeFees pays the fees of the transactions of a block out of the Autonity contract to its stakeholders. It
// comes after the transactions and the requests of the block and before the Finalize of the engine.
func redistributeFees(config *params.ChainConfig, contract *autonity.Contract, header *types.Header, txs types.Transactions, receipts types.Receipts, statedb *state.StateDB) error {
	if !hasBlockRules(config, contract) {
		return nil
	}
	return contract.ApplyPerformRedistribution(txs, receipts, header, statedb)
}

// ContractMinGasPrice is the lowest gas price a transaction of the block of the header may offer by the Autonity
// contract; zero if the chain has no such rule. statedb is the state of the parent.
func (bc *BlockChain) ContractMinGasPrice(header *types.Header, statedb *state.StateDB) *big.Int {
	return minGasPrice(bc.Config(), bc.autonityContract, header, statedb)
}

// RedistributeFees applies the redistribution of the fees of a block which is being built, as an import does.
func (bc *BlockChain) RedistributeFees(header *types.Header, txs types.Transactions, receipts types.Receipts, statedb *state.StateDB) error {
	return redistributeFees(bc.Config(), bc.autonityContract, header, txs, receipts, statedb)
}
