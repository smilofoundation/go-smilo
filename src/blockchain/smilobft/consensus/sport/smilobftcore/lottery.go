package smilobftcore

import (
	"errors"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/sport"
	"go-smilo/src/blockchain/smilobft/core/types"
)

var errWrongLotteryAuthor = errors.New("the block was not built by a speaker of this height")

// checkLotteryAuthor makes sure that a proposed block was built by a speaker of
// this round or of an earlier one, whose block may be proposed again because it
// is locked. Otherwise a speaker could pick the randomness of the next height
// out of the blocks of any validator. In rounds after the first it can still
// pick among those of the earlier speakers, as no proof of the lock is checked.
func (c *core) checkLotteryAuthor(proposal sport.BlockProposal, round uint64) error {
	if c.fullnodeSet.Policy() != sport.Lottery {
		return nil
	}
	chain, ok := c.backend.(interface {
		Author(*types.Header) (common.Address, error)
	})
	block, isBlock := proposal.(*types.Block)
	if !ok || !isBlock {
		return errWrongLotteryAuthor
	}
	author, err := chain.Author(block.Header())
	if err != nil {
		return err
	}
	set := c.fullnodeSet.Copy()
	for r := uint64(0); r <= round; r++ {
		set.CalcSpeaker(common.Address{}, r)
		if set.IsSpeaker(author) {
			return nil
		}
	}
	return errWrongLotteryAuthor
}
