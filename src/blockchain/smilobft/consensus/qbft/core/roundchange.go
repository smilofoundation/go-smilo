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
	"bytes"
	"errors"
	"math/big"
	"sort"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/consensus/reproposal"
	"go-smilo/src/blockchain/smilobft/core/types"
)

var errInvalidJustification = errors.New("invalid justification")

func sortedByAddress(msgs []*message) []*message {
	sort.Slice(msgs, func(i, j int) bool { return bytes.Compare(msgs[i].Address[:], msgs[j].Address[:]) < 0 })
	return msgs
}

// sendNextRoundChange moves to the next round and asks for it.
func (c *core) sendNextRoundChange() {
	// the chain may be past this height already (the block came by the sync): then it is the next height which starts
	if last, _ := c.backend.LastProposal(); last != nil && last.Number().Cmp(c.current.Sequence()) >= 0 {
		c.startNewRound(common.Big0)
		return
	}
	next := new(big.Int).Add(c.current.Round(), common.Big1)
	c.startNewRound(next)
	c.broadcastRoundChange(next)
}

// broadcastRoundChange sends the ROUND-CHANGE for the round: what this validator prepared at this height, and the proof.
func (c *core) broadcastRoundChange(round *big.Int) {
	logger := c.logger.New("state", c.state)
	// the chain may have gone on while the round was started: the validator is then in another round of another height,
	// and what it saves must be what it sends
	if c.current.Round().Cmp(round) != 0 {
		return
	}
	if c.sentRoundChange != nil && c.sentRoundChange.Cmp(round) >= 0 {
		return
	}
	rc := &roundChangeMsg{
		View: &istanbul.View{Sequence: new(big.Int).Set(c.current.Sequence()), Round: new(big.Int).Set(round)},
	}
	if c.preparedProposal != nil {
		rc.Prepared, rc.PreparedRound, rc.Proposal, rc.Prepares = true, c.preparedRound, c.preparedProposal, c.preparedProof
	}
	msg, err := rc.message()
	if err != nil {
		logger.Error("Failed to encode ROUND CHANGE", "err", err)
		return
	}
	c.sentRoundChange = new(big.Int).Set(round)
	c.broadcast(msg)
}

// checkPreparedProof checks what a ROUND-CHANGE says about the block which its sender prepared: the round is an
// earlier one of the same height and the proof is the signed PREPARE messages of a quorum for that block and round.
func (c *core) checkPreparedProof(rc *roundChangeMsg) error {
	if !rc.Prepared {
		return nil
	}
	if rc.PreparedRound.Cmp(rc.View.Round) >= 0 || (rc.Proposal != nil && rc.Proposal.Number().Cmp(rc.View.Sequence) != 0) {
		return errInvalidJustification
	}
	if len(rc.Prepares) > c.valSet.Size() {
		return errInvalidJustification // more messages than validators: some are repeated
	}
	senders := make(map[common.Address]struct{}, len(rc.Prepares))
	for _, payload := range rc.Prepares {
		m, err := c.verifySigned(payload)
		if err != nil {
			return err
		}
		if m.Code != msgPrepare {
			return errInvalidJustification
		}
		var sub *istanbul.Subject
		if err := m.Decode(&sub); err != nil || sub == nil || sub.View == nil || sub.View.Round == nil || sub.View.Sequence == nil {
			return errInvalidJustification
		}
		if sub.View.Sequence.Cmp(rc.View.Sequence) != 0 || sub.View.Round.Cmp(rc.PreparedRound) != 0 || sub.Digest != rc.digest() {
			return errInvalidJustification
		}
		senders[m.Address] = struct{}{}
	}
	if len(senders) < c.quorum() {
		return errInvalidJustification
	}
	return nil
}

func (c *core) handleRoundChange(msg *message, src istanbul.Validator) error {
	logger := c.logger.New("state", c.state, "from", src.Address().Hex())

	var rc *roundChangeMsg
	if err := msg.Decode(&rc); err != nil {
		logger.Error("Failed to decode ROUND CHANGE", "err", err)
		return errInvalidMessage
	}
	if err := c.checkMessage(msgRoundChange, rc.View); err != nil {
		return err
	}
	if err := rc.attach(msg); err != nil {
		logger.Warn("Invalid block or proof with ROUND CHANGE", "err", err)
		return err
	}
	if err := c.checkPreparedProof(rc); err != nil {
		logger.Warn("Invalid proof in ROUND CHANGE", "err", err)
		return err
	}
	// The proof is of the hash, which says nothing about the seals, the round and the body of the block: it is proposed
	// again as its proposer made it.
	if rc.Prepared {
		block, ok := rc.Proposal.(*types.Block)
		if !ok {
			return errInvalidJustification
		}
		clean, err := reproposal.Clean(block)
		if err != nil {
			logger.Warn("Invalid block in ROUND CHANGE", "err", err)
			return errInvalidJustification
		}
		rc.Proposal = clean
	}
	entry, err := newRCEntry(msg, rc)
	if err != nil {
		return err
	}
	c.roundChanges.add(rc.View.Round.Uint64(), entry)

	current := c.current.Round().Uint64()

	// A quorum for a round above ours: that round starts.
	if r, ok := c.roundChanges.maxRoundWithQuorum(c.quorum()); ok && r > current {
		c.startNewRound(new(big.Int).SetUint64(r))
		current = c.current.Round().Uint64()
	} else if c.roundChanges.higherSenders(current) >= c.valSet.F()+1 {
		// F+1 validators are past our round: at least one of them is honest, so ours is not going to finish. Go to the
		// smallest round they ask for, and ask for it too.
		r := new(big.Int).SetUint64(c.roundChanges.minHigherRound(current))
		c.startNewRound(r)
		c.broadcastRoundChange(r)
		current = c.current.Round().Uint64()
	}
	if c.roundChanges.count(current) >= c.quorum() {
		c.proposeIfReady()
	}
	return nil
}
