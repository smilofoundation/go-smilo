package params

import "math/big"

// ValidatorVoting is the setting of the validator votes of a QBFT or HotStuff chain: the first block which may carry one
// (nil: never) and the epoch (0: the default). ok is false for the other engines.
func (c *ChainConfig) ValidatorVoting() (block *big.Int, epoch uint64, ok bool) {
	switch {
	case c.QBFT != nil:
		return c.QBFT.ValidatorVoteBlock, c.QBFT.Epoch, true
	case c.HotStuff != nil:
		return c.HotStuff.ValidatorVoteBlock, c.HotStuff.Epoch, true
	}
	return nil, 0, false
}

// checkValidatorVoteCompatible refuses to move the block of the validator votes, or to change their epoch, once the chain
// has passed that block.
func (c *ChainConfig) checkValidatorVoteCompatible(newcfg *ChainConfig, head *big.Int) *ConfigCompatError {
	stored, storedEpoch, _ := c.ValidatorVoting()
	new, newEpoch, _ := newcfg.ValidatorVoting()
	if isForkIncompatible(stored, new, head) {
		return newBlockCompatError("validator vote block", stored, new)
	}
	if isForked(stored, head) && epochOrDefault(storedEpoch) != epochOrDefault(newEpoch) {
		return newBlockCompatError("validator vote epoch", stored, new)
	}
	return nil
}

func epochOrDefault(epoch uint64) uint64 {
	if epoch == 0 {
		return 30000 // consensus/valvote.DefaultEpoch
	}
	return epoch
}
