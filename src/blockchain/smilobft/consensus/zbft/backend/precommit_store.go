package backend

import (
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/constants"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
)

// the aggregator and Broadcast call it through this assertion (a rename must not silently stop the proofs)
var _ interface{ recordPrecommit(message.Msg) } = (*Backend)(nil)

// The activity proof of a header is the aggregate of the precommits for the block delta back, which the proposer takes from the message
// store (assembleActivityProof). On a Tendermint chain the fault detector of the accountability fills the store; a ZBFT chain has no
// such detector, so without the code below the store is empty and no header ever carries a proof. A chain which measures the
// participation of its keys (reward-share-bps or silent-bps) needs the proofs, so the precommits are kept: the aggregates the aggregator
// hands to the core, and the precommit of this node. A chain which does not measure keeps nothing, as before.

const (
	// proofKeepHeights is how many heights of precommits are kept: the proof looks delta (5) blocks back; the rest is a margin for a
	// node which is behind.
	proofKeepHeights = 128
	// proofGCInterval is how often (in heights) the older ones are deleted.
	proofGCInterval = 16
)

// recordPrecommit keeps a precommit (one vote or an aggregate) of the current height for the activity proof of a later block.
func (sb *Backend) recordPrecommit(m message.Msg) {
	if !sb.measure.Load() || sb.MsgStore == nil {
		return
	}
	if _, ok := m.(*message.Precommit); !ok {
		return
	}
	h := m.H()
	if m.R() < 0 || m.R() > constants.MaxRound {
		return // the store panics on a round out of its bounds
	}
	if err := sb.MsgStore.Save(m); err != nil {
		sb.logger.Debug("Could not keep a precommit for the activity proof", "height", h, "err", err)
		return
	}
	if h > proofKeepHeights && h%proofGCInterval == 0 {
		sb.MsgStore.DeleteOlds(h - proofKeepHeights)
	}
}
