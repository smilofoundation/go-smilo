package core

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/reproposal"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// A validator which restarts forgets what it signed and what it locked on. If it signs again at the same height with another value it is
// an equivocator (and a node which is slashed for it does not deserve it), and if it forgets its lock it can vote for another block
// in a later round, which is what the lock is there to prevent. The write-ahead log keeps, for the height in progress, the lock and
// the valid value and every vote and proposal signed (one value for each (round, kind)), written BEFORE the message is sent, and is
// read when the core starts. There is no log of the past heights: the chain is that.

// WAL is the store of the state of the height in progress.
type WAL interface {
	Load() (*WALState, error)
	Save(*WALState) error
}

// WALSigned is a message the node signed at the height.
type WALSigned struct {
	Round uint64
	Code  uint8
	Value common.Hash
}

// WALState is what the node must not forget at a height.
type WALState struct {
	Height      uint64
	LockedRound uint64 // the round + 1: 0 is none (RLP has no negative number)
	ValidRound  uint64 // the round + 1: 0 is none
	LockedBlock []byte // the RLP of the block, empty if none
	ValidBlock  []byte
	Signed      []WALSigned
	// Recovered is set on the log of the height of a recovery fork once the log of the old committee was dropped (a restart of the new
	// committee at that height keeps its own log).
	Recovered bool `rlp:"optional"`
}

// SetWAL gives the core its log. Without one the core runs as the copy of Tendermint did (no memory of a restart).
func (c *Core) SetWAL(w WAL) {
	c.wal = w
}

// walNewHeight is called when a height starts: the first time after the start of the process it takes the state of the height from the
// log, if the log is of this height (a restart in the middle of it), and any other time it starts an empty one.
func (c *Core) walNewHeight() {
	if c.wal == nil {
		return
	}
	height := c.Height().Uint64()
	if c.walLoaded && !c.walBroken && c.walState != nil && c.walState.Height == height {
		// the same height again in this process (the engine was stopped and started, or the round machine began the height again): the
		// log of the height is the one in memory, an empty one would let the node sign another value where it signed already
		c.walRestoreLocks(c.walState)
		return
	}
	if !c.walLoaded {
		c.walLoaded = true
		if st, err := c.wal.Load(); err != nil {
			c.logger.Error("WAL: cannot read the log, the node signs nothing at this height", "err", err)
			c.walBroken = true
			c.walState = nil
			return // the next height starts with a log of its own
		} else if st != nil && st.Height == height && !st.Recovered && c.recoveryHeight(height) {
			// the log is of the old committee: the committee of the fork signs the height afresh (see params.ZBFTRecoveryFork)
			c.logger.Warn("WAL: the height is the one of a recovery fork, the log of the old committee is dropped", "height", height, "signed", len(st.Signed))
			c.walState = &WALState{Height: height, Recovered: true}
			if err := c.wal.Save(c.walState); err != nil {
				c.logger.Error("WAL: cannot write the log, the node signs nothing at this height", "err", err)
				c.walBroken = true
				return
			}
			c.walBroken = false
			return
		} else if st != nil && st.Height == height {
			c.walState = st
			c.walRestoreLocks(st)
			c.logger.Info("WAL: state of the height restored", "height", height, "lockedRound", int64(st.LockedRound)-1, "validRound", int64(st.ValidRound)-1, "signed", len(st.Signed))
			return
		}
	}
	c.walState = &WALState{Height: height}
	if err := c.wal.Save(c.walState); err != nil {
		c.logger.Error("WAL: cannot write the log, the node signs nothing at this height", "err", err)
		c.walBroken = true
		return
	}
	c.walBroken = false
}

// recoveryHeight says whether the height is the block of a recovery fork of the chain (the backend knows the config).
func (c *Core) recoveryHeight(height uint64) bool {
	r, ok := c.backend.(interface{ RecoveryHeight(uint64) bool })
	return ok && r.RecoveryHeight(height)
}

func (c *Core) walRestoreLocks(st *WALState) {
	c.lockedRound, c.validRound = int64(st.LockedRound)-1, int64(st.ValidRound)-1
	if len(st.LockedBlock) > 0 {
		var b types.Block
		if err := rlp.DecodeBytes(st.LockedBlock, &b); err != nil {
			// without the block there is no hash to hold the lock against, and a node which forgot a lock must not sign
			c.logger.Error("WAL: the locked block does not decode, the node signs nothing at this height", "height", st.Height, "err", err)
			c.lockedRound, c.walLockLost = -1, st.Height
		} else {
			c.lockedValue = &b
		}
	}
	if len(st.ValidBlock) > 0 {
		var b types.Block
		if err := rlp.DecodeBytes(st.ValidBlock, &b); err != nil {
			c.logger.Error("WAL: the valid block does not decode", "err", err)
		} else if reproposal.CheckBody(&b) != nil {
			// a release before v1.17.11.23 could keep a proposal with another body than its header names: it is not proposed
			// again. The locked block is kept as it is, only its hash is used.
			c.logger.Warn("WAL: the valid block has another body than its header names, it is dropped", "hash", b.Hash())
			c.validRound, c.validValue = -1, nil
		} else {
			c.validValue = &b
		}
	}
}

// walGuard is asked before a message of the node is signed: it says whether the node may sign this value for (round, kind), and
// writes it down before the answer is given. A different value for the same (round, kind) is refused; the same value again is
// allowed (a resend).
func (c *Core) walGuard(round int64, code uint8, value common.Hash) bool {
	if c.wal == nil {
		return true
	}
	if c.walBroken || c.walState == nil || c.walState.Height != c.Height().Uint64() || c.walLockLost == c.Height().Uint64() {
		c.logger.Error("WAL: no state for this height, nothing is signed", "height", c.Height().Uint64())
		return false
	}
	for _, s := range c.walState.Signed {
		if s.Round == uint64(round) && s.Code == code {
			if s.Value == value {
				return true
			}
			c.logger.Error("WAL: refusing to sign another value in the same round and kind", "round", round, "code", code, "signed", s.Value, "asked", value)
			return false
		}
	}
	c.walState.Signed = append(c.walState.Signed, WALSigned{Round: uint64(round), Code: code, Value: value})
	if err := c.wal.Save(c.walState); err != nil {
		c.walState.Signed = c.walState.Signed[:len(c.walState.Signed)-1]
		c.logger.Error("WAL: cannot write the log, nothing is signed", "err", err)
		return false
	}
	return true
}

// walSaveLocks writes the lock and the valid value of the height.
func (c *Core) walSaveLocks() {
	// the log of a height whose lock is lost stays as it is: after a restart nothing is signed at it either
	if c.wal == nil || c.walBroken || c.walState == nil || c.walState.Height != c.Height().Uint64() || c.walLockLost == c.Height().Uint64() {
		return
	}
	enc := func(b *types.Block) []byte {
		if b == nil {
			return nil
		}
		raw, err := rlp.EncodeToBytes(b)
		if err != nil {
			c.logger.Error("WAL: the block does not encode", "err", err)
			return nil
		}
		return raw
	}
	c.walState.LockedRound, c.walState.ValidRound = uint64(c.lockedRound+1), uint64(c.validRound+1)
	c.walState.LockedBlock, c.walState.ValidBlock = enc(c.lockedValue), enc(c.validValue)
	if err := c.wal.Save(c.walState); err != nil {
		c.logger.Error("WAL: cannot write the lock", "err", err)
		c.walBroken = true
	}
}
