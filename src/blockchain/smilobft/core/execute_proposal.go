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
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
)

// ExecuteProposal executes a proposed block on the state of its parent as an import does, and compares what comes out
// with its header: the body, the gas used, the receipts, the requests and the state root. A validator votes only for a
// block which passes: one which a quorum committed and no node can import would fork its proposer off or stop the
// chain. It writes nothing. The header itself is the engine's to verify. The state it returns is the one after the
// block.
func (bc *BlockChain) ExecuteProposal(block *types.Block, vmConfig *vm.Config) (*state.StateDB, error) {
	parent := bc.GetBlock(block.ParentHash(), block.NumberU64()-1)
	if parent == nil {
		return nil, consensus.ErrUnknownAncestor
	}
	publicState, privateState, err := bc.StateAtHeader(parent.Header())
	if err != nil {
		return nil, err
	}
	if err := bc.Validator().ValidateBody(block); err != nil {
		return nil, err
	}
	var cfg vm.Config
	if vmConfig != nil {
		cfg = *vmConfig
	}
	receipts, _, _, usedGas, _, _, err := bc.Processor().Process(block, publicState, privateState, cfg)
	if err != nil {
		return nil, err
	}
	if err := bc.Validator().ValidateState(block, parent, publicState, receipts, usedGas); err != nil {
		return nil, err
	}
	return publicState, nil
}
