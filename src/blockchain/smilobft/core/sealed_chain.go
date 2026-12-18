package core

import (
	"errors"
	"fmt"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// Where the validators can change by vote (params.ValidatorVoting), a node keeps the sealed blocks of its chain
// (ForkChoice.dropsSealedBlock). A node which has no chain yet, or an old one, needs something else to tell it which
// chain is the one: the blocks the operator gives as required ("--eth.requiredblocks"). A block which contradicts one of
// them is refused, the sealed blocks of the node are only kept for good once its chain has passed them, and a node which
// has another block at the number of a required one goes back to before it.

// SetRequiredBlocks gives the blocks which the chain has to contain, and takes the chain of the node back to before the
// first block which contradicts one of them. It does nothing on a chain whose validators do not vote. It is called
// before anything is imported.
func (bc *BlockChain) SetRequiredBlocks(required map[uint64]common.Hash) error {
	if from, _, ok := bc.chainConfig.ValidatorVoting(); !ok || from == nil || len(required) == 0 {
		return nil
	}
	bc.required = required

	var wrong uint64
	for number, hash := range required {
		if have := bc.GetCanonicalHash(number); number > 0 && have != (common.Hash{}) && have != hash && (wrong == 0 || number < wrong) {
			wrong = number
		}
	}
	if wrong == 0 {
		return nil
	}
	log.Error("The chain has another block than the required one, rewinding", "number", wrong, "have", bc.GetCanonicalHash(wrong), "required", required[wrong])
	return bc.SetHead(wrong - 1)
}

// requiredHeight is the number of the highest required block, 0 without one.
func (bc *BlockChain) requiredHeight() uint64 {
	var height uint64
	for number := range bc.required {
		height = max(height, number)
	}
	return height
}

// checkRequired refuses a header which is not the required one of its number.
func (bc *BlockChain) checkRequired(header *types.Header) error {
	if hash, ok := bc.required[header.Number.Uint64()]; ok && header.Hash() != hash {
		return fmt.Errorf("block %d is %x, the required block of that number is %x", header.Number, header.Hash(), hash)
	}
	return nil
}

// ErrDropsSealedBlock is the error of an import which ends in a longer chain without a sealed block of this node: the
// blocks are stored and the head stays. It is an error so that whoever gave the chain is dropped: a peer with the highest
// total difficulty would else be synced from again and again, and the sync from it never ends.
var ErrDropsSealedBlock = errors.New("the chain is longer and drops a sealed block of this node: not taken")

// refused is true when the header ends a chain which ForkChoice.dropsSealedBlock keeps out although it is heavier.
func (bc *BlockChain) refused(header *types.Header) bool {
	current := bc.CurrentBlock()
	if _, _, ok := bc.chainConfig.ValidatorVoting(); !ok || bc.GetCanonicalHash(header.Number.Uint64()) == header.Hash() {
		return false
	}
	local, other := bc.GetTd(current.Hash(), current.Number.Uint64()), bc.GetTd(header.Hash(), header.Number.Uint64())
	return local != nil && other != nil && other.Cmp(local) > 0 && bc.forker.dropsSealedBlock(current, header)
}
