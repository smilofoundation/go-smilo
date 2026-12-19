// Copyright 2015 The go-ethereum Authors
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

package core

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/core/types"

	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/params"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/misc"
	"go-smilo/src/blockchain/smilobft/trie"
)

// BlockValidator is responsible for validating block headers, uncles and
// processed state.
//
// BlockValidator implements Validator.
type BlockValidator struct {
	config *params.ChainConfig // Chain configuration options
	bc     *BlockChain         // Canonical block chain
	engine consensus.Engine    // Consensus engine used for validating
}

// NewBlockValidator returns a new block validator which is safe for re-use
func NewBlockValidator(config *params.ChainConfig, blockchain *BlockChain, engine consensus.Engine) *BlockValidator {
	validator := &BlockValidator{
		config: config,
		engine: engine,
		bc:     blockchain,
	}
	return validator
}

// ValidateBody validates the given block's uncles and verifies the block
// header's transaction and uncle roots. The headers are assumed to be already
// validated at this point.
func (v *BlockValidator) ValidateBody(block *types.Block) error {
	// Check whether the block's known, and if not, that it's linkable
	if v.bc.HasBlockAndState(block.Hash(), block.NumberU64()) {
		return ErrKnownBlock
	}
	// Header validity is known at this point, check the uncles and transactions
	header := block.Header()
	if err := v.engine.VerifyUncles(v.bc, block); err != nil {
		return err
	}
	if hash := types.CalcUncleHash(block.Uncles()); hash != header.UncleHash {
		return fmt.Errorf("uncle root hash mismatch: have %x, want %x", hash, header.UncleHash)
	}
	if hash := types.DeriveSha(block.Transactions(), trie.NewStackTrie(nil)); hash != header.TxHash {
		return fmt.Errorf("transaction root hash mismatch: have %x, want %x", hash, header.TxHash)
	}

	// Withdrawals are present after the Shanghai fork.
	if header.WithdrawalsHash != nil {
		// Withdrawals list must be present in body after Shanghai.
		if block.Withdrawals() == nil {
			return errors.New("missing withdrawals in block body")
		}
		if hash := types.DeriveSha(block.Withdrawals(), trie.NewStackTrie(nil)); hash != *header.WithdrawalsHash {
			return fmt.Errorf("withdrawals root hash mismatch: have %x, want %x", hash, *header.WithdrawalsHash)
		}
	} else if block.Withdrawals() != nil {
		// Withdrawals are not allowed pre-Shanghai.
		return errors.New("withdrawals present in block body")
	}

	// Blob transactions may be present after the Cancun fork.
	var blobs int
	for i, tx := range block.Transactions() {
		// Count the number of blobs to validate against the header's blobGasUsed
		blobs += len(tx.BlobHashes())

		// If the tx is a blob tx, it must NOT have a sidecar attached to be valid in a block.
		if tx.BlobTxSidecar() != nil {
			return fmt.Errorf("unexpected blob sidecar in transaction at index %d", i)
		}

		// The individual checks for blob validity (version-check + not empty)
		// happens in StateTransition.
	}

	// Check blob gas usage.
	if header.BlobGasUsed != nil {
		if want := *header.BlobGasUsed / params.BlobTxBlobGasPerBlob; uint64(blobs) != want { // div because the header is surely good vs the body might be bloated
			return fmt.Errorf("blob gas used mismatch (header %v, calculated %v)", *header.BlobGasUsed, blobs*params.BlobTxBlobGasPerBlob)
		}
	} else {
		if blobs > 0 {
			return errors.New("data blobs present in block body")
		}
	}

	// Ancestor block must be known.
	if !v.bc.HasBlockAndState(block.ParentHash(), block.NumberU64()-1) {
		if !v.bc.HasBlock(block.ParentHash(), block.NumberU64()-1) {
			return consensus.ErrUnknownAncestor
		}
		return consensus.ErrPrunedAncestor
	}
	// warn for empty blocks
	if block.Number().Int64() > 1 && len(block.Transactions()) == 0 {
		log.Debug("************************* block_validator.ValidateBody, empty block", "number", block.Number().Int64(), "transactions", len(block.Transactions()))
	}

	return nil
}

// ValidateState validates the various changes that happen after a state
// transition, such as amount of used gas, the receipt roots and the state root
// itself. ValidateState returns a database batch if the validation was a success
// otherwise nil and an error is returned.
//
// For quorum it also verifies if the canonical hash in the blocks state points to a valid parent hash.
func (v *BlockValidator) ValidateState(block, parent *types.Block, statedb *state.StateDB, receipts types.Receipts, usedGas uint64) error {
	header := block.Header()
	if block.GasUsed() != usedGas {
		return fmt.Errorf("invalid gas used (remote: %d local: %d)", block.GasUsed(), usedGas)
	}
	// Validate the received block's bloom with the one derived from the generated receipts.
	// For valid blocks this should always validate to true.
	//
	// Receipts must go through MakeReceipt to calculate the receipt's bloom
	// already. Merge the receipt's bloom together instead of recalculating
	// everything.
	rbloom := types.MergeBloom(receipts)
	if rbloom != header.Bloom {
		return fmt.Errorf("invalid bloom (remote: %x  local: %x)", header.Bloom, rbloom)
	}
	// The receipts of the transactions come first. The one of the finalization of a Tendermint chain, which follows, is
	// not counted: no proposer can make it smaller, so a rule on it would stop the chain.
	if err := CheckReceiptsSize(v.config, header.Number, receipts[:min(len(block.Transactions()), len(receipts))]); err != nil {
		return err
	}
	// The receipt root is independent of the state: derive it in the background
	// while the state root is computed.
	receiptCh := make(chan error, 1)
	go func() {
		// The receipt Trie's root (R = (Tr [[H1, R1], ... [Hn, Rn]]))
		receiptSha := types.DeriveSha(receipts, trie.NewStackTrie(nil))
		if receiptSha != header.ReceiptHash {
			receiptCh <- fmt.Errorf("invalid receipt root hash (remote: %x local: %x)", header.ReceiptHash, receiptSha)
			return
		}
		receiptCh <- nil
	}()
	// Validate the state root against the received state root and throw
	// an error if they don't match.
	var rootErr error
	isEIP158 := v.config.IsEIP158(header.Number)
	actualStateRoot := statedb.IntermediateRoot(isEIP158)
	receivedStateRoot := header.Root

	if receivedStateRoot != actualStateRoot {
		rootErr = fmt.Errorf("invalid merkle root (receivedStateRoot: %x actualStateRoot: %x) dberr: %w", receivedStateRoot, actualStateRoot, statedb.Error())
	}
	if err := <-receiptCh; err != nil {
		return err
	}
	return rootErr
}

// ErrReceiptsTooLarge is returned for a block whose receipts are above params.MaxBlockReceiptsSize.
var ErrReceiptsTooLarge = errors.New("the receipts of the block are too large for a node which syncs")

// CheckReceiptsSize refuses the receipts of the transactions of the block with this number when they are above
// params.MaxBlockReceiptsSize, on a chain which has that rule at this block. It is for the public receipts: the ones every node has, whose root is in
// the header. ValidateState calls it; so does a Verify of an engine which executes a proposal without it.
func CheckReceiptsSize(config *params.ChainConfig, number *big.Int, receipts types.Receipts) error {
	if !config.IsReceiptsLimit(number) {
		return nil
	}
	size, _, err := rlp.EncodeToReader(receipts)
	if err != nil {
		return err
	}
	if size > params.MaxBlockReceiptsSize {
		return ErrReceiptsTooLarge
	}
	return nil
}

// CalcGasLimit computes the gas limit of the next block after parent. It aims
// to keep the baseline gas above the provided floor, and increase it towards the
// ceil if the blocks are full. If the ceil is exceeded, it will always decrease
// the gas allowance.
func CalcGasLimit(parentGasUsed, parentGasLimit, gasFloor, gasCeil uint64) uint64 {
	return CalcGasLimitMin(params.MinGasLimit, parentGasUsed, parentGasLimit, gasFloor, gasCeil)
}

// CalcGasLimitMin is CalcGasLimit with the lowest gas limit of the chain (params.ChainConfig.MinGasLimit).
func CalcGasLimitMin(minGasLimit, parentGasUsed, parentGasLimit, gasFloor, gasCeil uint64) uint64 {
	// contrib = (parentGasUsed * 3 / 2) / 4096
	contrib := (parentGasUsed + parentGasUsed/2) / params.GasLimitBoundDivisor

	// decay = parentGasLimit / 4096 -1
	decay := parentGasLimit/params.GasLimitBoundDivisor - 1

	/*
		strategy: gasLimit of block-to-mine is set based on parent's
		gasUsed value.  if parentGasUsed > parentGasLimit * (2/3) then we
		increase it, otherwise lower it (or leave it unchanged if it's right
		at that usage) the amount increased/decreased depends on how far away
		from parentGasLimit * (2/3) parentGasUsed is.
	*/
	limit := parentGasLimit - decay + contrib
	log.Debug("&*&*&*&*&*& block_validator.go, CalcGasLimit, ", "limit", limit, "params.MinGasLimit", params.MinGasLimit, "gasFloor", gasFloor, "gasCeil", gasCeil, "decay", decay)
	if limit < minGasLimit {
		limit = minGasLimit
	}
	// If we're outside our allowed gas range, we try to hone towards them
	if limit < gasFloor {
		limit = parentGasLimit + decay
		if limit > gasFloor {
			limit = gasFloor
		}
	} else if limit > gasCeil {
		limit = parentGasLimit - decay
		if limit < gasCeil {
			limit = gasCeil
		}
	}

	// One block moves the limit by a bounded step, whatever the minimum, the floor and the ceiling say: a header
	// which jumps to them is refused (misc.GasLimitRange).
	if lowest, highest, ok := misc.GasLimitRange(minGasLimit, parentGasLimit); ok {
		limit = min(max(limit, lowest), highest)
	}

	return limit
	// TODO: discuss this parameter at link: https://github.com/clearmatics/autonity-wiki/wiki/Autonity-Chain-Parameter-Highlights
	//When autontiy contract grows in size, it will impact the availability of the upgrade of contract.
}

// CalcGasLimit1559 calculates the next block gas limit under 1559 rules.
func CalcGasLimit1559(parentGasLimit, desiredLimit uint64) uint64 {
	delta := parentGasLimit/params.GasLimitBoundDivisor - 1
	limit := parentGasLimit
	if desiredLimit < params.MinGasLimit {
		desiredLimit = params.MinGasLimit
	}
	// If we're outside our allowed gas range, we try to hone towards them
	if limit < desiredLimit {
		limit = parentGasLimit + delta
		if limit > desiredLimit {
			limit = desiredLimit
		}
		return limit
	}
	if limit > desiredLimit {
		limit = parentGasLimit - delta
		if limit < desiredLimit {
			limit = desiredLimit
		}
	}
	return limit
}
