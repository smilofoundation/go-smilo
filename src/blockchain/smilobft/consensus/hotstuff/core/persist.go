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
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/reproposal"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// The safety data of the height is written before a vote or a proposal leaves the process: the last vote (height, view,
// phase, hash), the prepare QC with its block, the lock with its block and the last proposal. A validator which forgot them
// could vote twice in a view (which breaks the argument that two quorums share an honest validator), vote against its lock,
// or lead a view with a second block.
type record struct {
	Voted        votedRecord
	PrepareQC    []*qc
	PrepareBlock []byte
	LockedQC     []*qc
	LockedBlock  []byte
	Proposed     proposedRecord `rlp:"optional"` // a record of a release before it has none
}

// EmptyRecord is the safety data of a validator which has voted for nothing. The engine writes it when a validator starts
// for the first time, so that a file which is missing later is known to be lost.
func EmptyRecord() []byte {
	data, err := rlp.EncodeToBytes(&record{PrepareQC: []*qc{}, LockedQC: []*qc{}})
	if err != nil {
		panic(err) // plain values
	}
	return data
}

// RecordHeight is the height of the safety data, and false when the data is not a record.
func RecordHeight(data []byte) (uint64, bool) {
	var r record
	if err := rlp.DecodeBytes(data, &r); err != nil {
		return 0, false
	}
	return r.Voted.Height, true
}

// silent is true for a height this validator neither votes nor proposes at: its safety data could not be read, or it is of
// a higher height than this one (the head of the chain went back).
func (c *core) silent(height uint64) bool {
	return c.silentHeight == height || height < c.recordedHeight
}

func (c *core) persist() error {
	r := record{Voted: c.voted, PrepareQC: []*qc{}, LockedQC: []*qc{}, Proposed: c.proposed}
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
// this validator voted or proposed in. When there is a file and it cannot be read, or it holds a QC which is not one, the
// validator has lost what it needs to vote safely, and it does not vote at this height. A record of a higher height stays as
// it is, and the validator waits until the chain is at that height again.
func (c *core) restore(height uint64) (uint64, bool) {
	// A validator which was silent at an earlier height reads the file again: what was unreadable there is of no use now
	// (the block of that height is decided) and is written over, or the validator would stay silent for ever. A file
	// which still cannot be read at all is left alone, and a record of a higher height is kept.
	wasSilent := c.silentHeight != 0 && height > c.silentHeight
	if wasSilent {
		c.silentHeight = 0
	}
	unreadable := func(why string, err error) (uint64, bool) {
		if wasSilent {
			c.voted = votedRecord{Height: height}
			if werr := c.persist(); werr == nil {
				return 0, false
			} else {
				err = werr
			}
		}
		c.logger.Error("The safety data "+why+": this validator does not vote at this height", "height", height, "err", err)
		c.silentHeight = height
		return 0, false
	}
	data, err := c.backend.LoadState()
	if err != nil {
		c.logger.Error("The safety data cannot be read: this validator does not vote at this height", "height", height, "err", err)
		c.silentHeight = height
		return 0, false
	}
	if data == nil {
		return 0, false // no file: a chain without a data directory (tests): the engine writes one at the first start
	}
	if len(data) == 0 {
		// a file of no bytes is not one which this node wrote (it writes a record whole or leaves the old one)
		return unreadable("is empty", nil)
	}
	var r record
	if err := rlp.DecodeBytes(data, &r); err != nil || len(r.PrepareQC) > 1 || len(r.LockedQC) > 1 {
		return unreadable("is not a record", err)
	}
	if r.Voted.Height > height {
		c.recordedHeight = r.Voted.Height
		c.logger.Error("The safety data is of a higher height than the chain (the head went back): this validator neither votes nor proposes until the chain is at that height again", "height", height, "recorded", r.Voted.Height)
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
	c.voted, c.proposed = r.Voted, r.Proposed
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
	floor := uint64(0)
	if r.Voted.Phase != 0 {
		floor = r.Voted.View + 1
	}
	if r.Proposed.Hash != (common.Hash{}) && r.Proposed.View >= floor {
		floor = r.Proposed.View + 1
	}
	if floor > 0 {
		c.logger.Info("HotStuff: safety data restored", "height", height, "view", floor, "locked", c.lockedQC != nil)
	}
	return floor, true
}
