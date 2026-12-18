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
	"errors"
	"fmt"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/core/types"
)

var (
	errUnsafeProposal = errors.New("the proposal conflicts with the lock")
	errBadJustify     = errors.New("invalid justification of the proposal")
)

// nvEntry is a NEW-VIEW which passed the checks, kept by the leader of its view.
type nvEntry struct {
	sender common.Address
	qc     *qc
	block  istanbul.Proposal
}

// proposeIfReady sends the PROPOSE of the view when this validator leads it and has what it needs. In view zero that is the
// block of the miner. Above it, it is the NEW-VIEW messages of a quorum, and then the block of the highest prepare QC
// among them (with that QC as the justification), or else the block of the miner.
func (c *core) proposeIfReady() {
	if c.current == nil || c.state != StateAcceptRequest || c.sentPropose || !c.isLeader() {
		return
	}
	view := c.current.Round()
	if view.Sign() == 0 {
		if c.current.pendingRequest == nil {
			return
		}
		c.sendPropose(c.current.pendingRequest.Proposal, nil)
		return
	}
	entries := c.newViews.entries(view.Uint64())
	if len(entries) < c.quorum() {
		return
	}
	var best *nvEntry
	for _, e := range entries {
		nv := e.(*nvEntry)
		if nv.qc != nil && (best == nil || nv.qc.View.Round.Cmp(best.qc.View.Round) > 0) {
			best = nv
		}
	}
	if best != nil {
		c.sendPropose(best.block, best.qc)
		return
	}
	if c.current.pendingRequest != nil {
		c.sendPropose(c.current.pendingRequest.Proposal, nil)
	}
}

func (c *core) sendPropose(proposal istanbul.Proposal, justify *qc) {
	if c.current.Sequence().Cmp(proposal.Number()) != 0 {
		return
	}
	var j []*qc
	if justify != nil {
		j = []*qc{justify}
	}
	seq, view := c.current.Sequence().Uint64(), c.current.Round().Uint64()
	if c.silent(seq) {
		return
	}
	// one block per view: the proposal is on disk before it leaves, and a restart does not lead the view with another one
	if c.proposed.Hash != (common.Hash{}) && c.proposed.View >= view {
		return
	}
	payload, err := Encode(&proposeMsg{View: c.currentView(), Proposal: proposal, Justify: j})
	if err != nil {
		c.logger.Error("Failed to encode", "view", c.currentView())
		return
	}
	// with BLS certificates the leader signs what it proposes: two of these of one view prove that it said two things
	var signed []byte
	if c.cert != nil {
		if signed, err = c.sign(proposeData(c.currentView(), proposal.Hash())); err != nil {
			c.logger.Error("Failed to sign the proposal", "err", err)
			return
		}
	}
	previous := c.proposed
	c.proposed = proposedRecord{View: view, Hash: proposal.Hash()}
	if err := c.persist(); err != nil {
		c.logger.Error("Failed to save the safety data: no proposal", "err", err)
		c.proposed = previous
		return
	}
	c.crashPoint("propose", seq, view)
	c.sentPropose = true
	c.toAll(&message{Code: msgPropose, Msg: payload}, signed)
}

func (c *core) handlePropose(msg *message, src istanbul.Validator) error {
	logger := c.logger.New("from", src, "state", c.state)

	var p *proposeMsg
	if err := msg.Decode(&p); err != nil {
		return errFailedDecodePropose
	}
	if err := c.checkMessage(msgPropose, p.View); err != nil {
		return err
	}
	if !c.valSet.IsProposer(src.Address()) {
		logger.Warn("Ignore propose messages from non-leader")
		return errNotFromProposer
	}
	// one PROPOSE per view: another one is the leader saying two things
	if c.state != StateAcceptRequest {
		return errIgnored
	}
	proposal := p.Proposal
	if proposal.Number().Cmp(c.current.Sequence()) != 0 {
		return errInvalidMessage
	}
	if c.cert != nil {
		if err := c.checkSignature(proposeData(p.View, proposal.Hash()), msg.Address, msg.CommittedSeal); err != nil {
			return errInvalidVoteSignature
		}
	}

	var justify *qc
	if len(p.Justify) == 1 {
		justify = p.Justify[0]
		// the QC of the PREPARE phase of THIS block in an earlier view of the height
		if !justify.valid() || justify.Phase != phasePrepare || justify.Digest != proposal.Hash() ||
			justify.View.Sequence.Cmp(c.current.Sequence()) != 0 || justify.View.Round.Cmp(c.current.Round()) >= 0 {
			return errBadJustify
		}
		if err := c.verifyQC(justify, nil); err != nil {
			return errBadJustify
		}
	} else if err := checkCoinbase(proposal, src.Address()); err != nil {
		// a block which is proposed for the first time names its leader as the coinbase (the coinbase decides who
		// proposes next, and gets the fees). One which is proposed again keeps the coinbase of its first leader.
		return err
	}

	// safeNode: the block is the one of the lock, or the justification is of a view above the lock
	if c.lockedQC != nil && proposal.Hash() != c.lockedQC.Digest {
		if justify == nil || justify.View.Round.Cmp(c.lockedQC.View.Round) <= 0 {
			logger.Warn("The proposal conflicts with the lock", "locked view", c.lockedQC.View.Round)
			return errUnsafeProposal
		}
	}

	// the block executes: a validator only votes for a block it can import
	if duration, err := c.backend.Verify(proposal); err != nil {
		if err == consensus.ErrFutureBlock {
			logger.Info("Proposed block will be handled in the future", "err", err, "duration", duration)
			c.stopFutureProposeTimer()
			src := src
			c.futureProposeTimer = time.AfterFunc(duration, func() {
				c.sendEvent(backlogEvent{src: src, msg: msg})
			})
		} else {
			logger.Warn("Failed to verify proposal", "err", err, "duration", duration)
			c.nextView()
		}
		return err
	}

	c.consensusTimestamp = time.Now()
	c.current.setProposal(proposal)
	if c.vote(phasePrepare) {
		c.setState(StateVotedPrepare)
	}
	return nil
}

// checkCoinbase checks that a block which is proposed for the first time names its leader as the coinbase.
func checkCoinbase(proposal istanbul.Proposal, leader common.Address) error {
	b, ok := proposal.(interface{ Header() *types.Header })
	if !ok || b.Header() == nil || b.Header().Coinbase != leader {
		return fmt.Errorf("%w: the coinbase of a new block is not its leader", errBadJustify)
	}
	return nil
}
