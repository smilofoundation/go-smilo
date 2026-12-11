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
	"fmt"
	"time"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
)

// proposeIfReady sends the PRE-PREPARE of the round when this validator is its proposer and has what the round needs.
// In round zero that is the block of the miner. Above it, it is the ROUND-CHANGE messages of a quorum, and then the
// block which the highest prepared round of those messages names, or else the block of the miner.
func (c *core) proposeIfReady() {
	if c.current == nil || c.state != StateAcceptRequest || c.sentPreprepare || !c.IsProposer() {
		return
	}
	round := c.current.Round()
	if round.Sign() == 0 {
		if c.current.pendingRequest == nil {
			return
		}
		c.sendPreprepare(c.current.pendingRequest.Proposal, nil)
		return
	}
	entries := c.roundChanges.entries(round.Uint64())
	if len(entries) < c.quorum() {
		return
	}
	var proposal istanbul.Proposal
	if best := c.roundChanges.highestPrepared(round.Uint64()); best != nil {
		proposal = best.rc.Proposal
	} else if c.current.pendingRequest != nil {
		proposal = c.current.pendingRequest.Proposal
	} else {
		return
	}
	justification := make([][]byte, len(entries))
	for i, e := range entries {
		justification[i] = e.payload
	}
	c.sendPreprepare(proposal, justification)
}

func (c *core) sendPreprepare(proposal istanbul.Proposal, roundChanges [][]byte) {
	logger := c.logger.New("state", c.state)

	if c.current.Sequence().Cmp(proposal.Number()) != 0 {
		return
	}
	curView := c.currentView()
	payload, err := Encode(&preprepareMsg{View: curView, Proposal: proposal, RoundChanges: roundChanges})
	if err != nil {
		logger.Error("Failed to encode", "view", curView)
		return
	}
	c.sentPreprepare = true
	c.backend.SetProposedBlockHash(proposal.Hash())
	c.broadcast(&message{Code: msgPreprepare, Msg: payload})
}

func (c *core) handlePreprepare(msg *message, src istanbul.Validator) error {
	logger := c.logger.New("from", src, "state", c.state)

	var preprepare *preprepareMsg
	if err := msg.Decode(&preprepare); err != nil {
		return errFailedDecodePreprepare
	}

	if err := c.checkMessage(msgPreprepare, preprepare.View); err != nil {
		return err
	}

	// The proposer of the round which the message names. A justified PRE-PREPARE of a higher round than ours moves us
	// to that round: its proposer is the one of that round.
	round := preprepare.View.Round
	if round.Cmp(c.current.Round()) > 0 {
		next := c.valSet.Copy()
		_, lastProposer := c.backend.LastProposal()
		next.CalcProposer(lastProposer, round.Uint64())
		if !next.IsProposer(src.Address()) {
			logger.Warn("Ignore preprepare messages from non-proposer")
			return errNotFromProposer
		}
		if err := c.checkJustification(preprepare); err != nil {
			logger.Warn("Invalid justification of the PRE-PREPARE", "err", err)
			return err
		}
		c.startNewRound(round)
		if c.current.Round().Cmp(round) != 0 {
			return errIgnored
		}
	} else {
		if !c.valSet.IsProposer(src.Address()) {
			logger.Warn("Ignore preprepare messages from non-proposer")
			return errNotFromProposer
		}
		if c.state != StateAcceptRequest {
			// one PRE-PREPARE per round: another one is the proposer saying two things
			return errIgnored
		}
		if err := c.checkJustification(preprepare); err != nil {
			logger.Warn("Invalid justification of the PRE-PREPARE", "err", err)
			return err
		}
	}

	if preprepare.Proposal.Number().Cmp(c.current.Sequence()) != 0 {
		return errInvalidMessage
	}

	// Verify the proposal we received
	if duration, err := c.backend.Verify(preprepare.Proposal); err != nil {
		// if it's a future block, we will handle it again after the duration
		if err == consensus.ErrFutureBlock {
			logger.Info("Proposed block will be handled in the future", "err", err, "duration", duration)
			c.stopFuturePreprepareTimer()
			c.futurePreprepareTimer = time.AfterFunc(duration, func() {
				c.sendEvent(backlogEvent{src: src, msg: msg})
			})
		} else {
			logger.Warn("Failed to verify proposal", "err", err, "duration", duration)
			c.sendNextRoundChange()
		}
		return err
	}

	c.consensusTimestamp = time.Now()
	c.current.setProposal(preprepare.Proposal)
	c.setState(StatePreprepared)
	c.sendPrepare()
	return nil
}

// checkJustification checks the justification of a PRE-PREPARE: none in round zero. Above it a quorum of signed
// ROUND-CHANGE messages of the round, and when one of them says that a block was prepared, the proposal is the block of
// the highest prepared round among them. A proposer which saw a quorum of PREPARE messages for a block in an earlier
// round cannot take another block: any quorum of ROUND-CHANGE messages has a validator which prepared it.
func (c *core) checkJustification(p *preprepareMsg) error {
	if p.View.Round.Sign() == 0 {
		if len(p.RoundChanges) != 0 {
			return errInvalidJustification
		}
		return nil
	}
	senders := make(map[[20]byte]struct{}, len(p.RoundChanges))
	var best *roundChangeMsg
	for _, payload := range p.RoundChanges {
		m, err := c.verifySigned(payload)
		if err != nil {
			return err
		}
		if m.Code != msgRoundChange {
			return errInvalidJustification
		}
		var rc *roundChangeMsg
		if err := m.Decode(&rc); err != nil {
			return errInvalidJustification
		}
		if rc.View.Sequence.Cmp(p.View.Sequence) != 0 || rc.View.Round.Cmp(p.View.Round) != 0 {
			return errInvalidJustification
		}
		if _, dup := senders[m.Address]; dup {
			return errInvalidJustification
		}
		if err := c.checkPreparedProof(rc); err != nil {
			return err
		}
		senders[m.Address] = struct{}{}
		if rc.Prepared && (best == nil || rc.PreparedRound.Cmp(best.PreparedRound) > 0) {
			best = rc
		}
	}
	if len(senders) < c.quorum() {
		return errInvalidJustification
	}
	if best != nil && best.Proposal.Hash() != p.Proposal.Hash() {
		return fmt.Errorf("%w: the block of the highest prepared round %v is %v", errInvalidJustification, best.PreparedRound, best.Proposal.Hash())
	}
	return nil
}
