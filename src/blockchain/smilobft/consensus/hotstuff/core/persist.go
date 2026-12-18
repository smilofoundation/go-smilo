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

package core

import (
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/reproposal"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// The safety data of the height is written before a vote leaves the process: the last vote (height, view, phase, hash), the
// prepare QC with its block and the lock with its block. A validator which forgot them could vote twice in a view (which
// breaks the argument that two quorums share an honest validator) or vote against its lock.
type record struct {
	Voted        votedRecord
	PrepareQC    []*qc
	PrepareBlock []byte
	LockedQC     []*qc
	LockedBlock  []byte
}

func (c *core) persist() error {
	r := record{Voted: c.voted, PrepareQC: []*qc{}, LockedQC: []*qc{}}
	// the QCs are kept with their blocks when there are blocks; a QC alone is kept too: the lock is the QC, the block is
	// what the next leader needs
	if c.prepareQC != nil {
		r.PrepareQC = []*qc{c.prepareQC}
		if c.prepareBlock != nil {
			b, err := rlp.EncodeToBytes(c.prepareBlock)
			if err != nil {
				return err
			}
			r.PrepareBlock = b
		}
	}
	if c.lockedQC != nil {
		r.LockedQC = []*qc{c.lockedQC}
		if c.lockedBlock != nil {
			b, err := rlp.EncodeToBytes(c.lockedBlock)
			if err != nil {
				return err
			}
			r.LockedBlock = b
		}
	}
	data, err := rlp.EncodeToBytes(&r)
	if err != nil {
		return err
	}
	return c.backend.SaveState(data)
}

// restore brings back what was saved for the height after a restart, and says in which view to start: above the last view
// this validator voted in. When there is a file and it cannot be read, or it holds a QC which is not one, the validator
// has lost what it needs to vote safely, and it does not vote at this height.
func (c *core) restore(height uint64) (uint64, bool) {
	// A safety file which could not be read at an earlier height is of no use any more: the block of that height is
	// decided, and what it said does not matter. It is written over, or this validator would stay silent for ever (it only
	// writes the file when it votes).
	if c.silentHeight != 0 && height > c.silentHeight {
		c.silentHeight = 0
		c.voted = votedRecord{Height: height}
		if err := c.persist(); err != nil {
			c.logger.Error("The safety data cannot be written: this validator does not vote at this height", "height", height, "err", err)
			c.silentHeight = height
		}
		return 0, false
	}
	data, err := c.backend.LoadState()
	if err != nil {
		c.logger.Error("The safety data cannot be read: this validator does not vote at this height", "height", height, "err", err)
		c.silentHeight = height
		return 0, false
	}
	if data == nil {
		return 0, false // no file: a validator which starts for the first time
	}
	if len(data) == 0 {
		// a file of no bytes is not one which this node wrote (it writes a record whole or leaves the old one)
		c.logger.Error("The safety data is empty: this validator does not vote at this height", "height", height)
		c.silentHeight = height
		return 0, false
	}
	var r record
	if err := rlp.DecodeBytes(data, &r); err != nil || len(r.PrepareQC) > 1 || len(r.LockedQC) > 1 {
		c.logger.Error("The safety data is not a record: this validator does not vote at this height", "height", height, "err", err)
		c.silentHeight = height
		return 0, false
	}
	if r.Voted.Height != height {
		return 0, false
	}
	for _, q := range append(append([]*qc{}, r.PrepareQC...), r.LockedQC...) {
		if !q.valid() {
			c.logger.Error("The safety data has a QC which is not one: this validator does not vote at this height", "height", height)
			c.silentHeight = height
			return 0, false
		}
	}
	c.voted = r.Voted
	decode := func(raw []byte, q *qc) *types.Block {
		var b types.Block
		if len(raw) == 0 || rlp.DecodeBytes(raw, &b) != nil || b.Hash() != q.Digest || reproposal.CheckBody(&b) != nil {
			return nil
		}
		return &b
	}
	if len(r.PrepareQC) == 1 {
		c.prepareQC, c.prepareBlock = r.PrepareQC[0], nil
		if b := decode(r.PrepareBlock, c.prepareQC); b != nil {
			c.prepareBlock = b
		}
	}
	if len(r.LockedQC) == 1 {
		// the lock is the QC: it holds even when its block is gone
		c.lockedQC, c.lockedBlock = r.LockedQC[0], nil
		if b := decode(r.LockedBlock, c.lockedQC); b != nil {
			c.lockedBlock = b
		}
	}
	return r.Voted.View + 1, true
}
