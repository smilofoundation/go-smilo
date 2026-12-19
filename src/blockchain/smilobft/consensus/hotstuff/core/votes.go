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
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
)

// vote sends this validator's vote of the phase to the leader of the view, after the vote is on disk. It does not vote
// twice for a phase of a view, nor in a view below the last one it voted in.
func (c *core) vote(phase uint64) bool {
	view := c.current.Round().Uint64()
	seq := c.current.Sequence().Uint64()
	if c.silent(seq) {
		return false // the safety data of this height was lost, or is of a higher one: this validator waits
	}
	if c.voted.Height == seq && (c.voted.View > view || (c.voted.View == view && c.voted.Phase >= phase)) {
		return false
	}
	proposal := c.current.Proposal()
	data, err := signData(phase, c.currentView(), proposal)
	if err != nil {
		c.logger.Error("Failed to make the vote", "err", err)
		return false
	}
	sig, err := c.sign(data)
	if err != nil {
		c.logger.Error("Failed to sign the vote", "err", err)
		return false
	}
	previous := c.voted
	c.voted = votedRecord{Height: seq, View: view, Phase: phase, Hash: proposal.Hash()}
	if err := c.persist(); err != nil {
		// no vote leaves the process without its record on disk
		c.logger.Error("Failed to save the safety data: no vote", "err", err)
		c.voted = previous
		return false
	}
	payload, err := Encode(&voteMsg{Phase: phase, View: c.currentView(), Digest: proposal.Hash()})
	if err != nil {
		return false
	}
	if phase == phaseCommit {
		c.crashPoint("commit-vote", seq, view)
	}
	c.toLeader(c.valSet.GetProposer().Address(), &message{Code: msgVote, Msg: payload}, sig)
	return true
}

// handleVote is for the leader of the view: it collects the votes of a phase and, with a quorum, sends the QC.
func (c *core) handleVote(msg *message, src istanbul.Validator) error {
	var v *voteMsg
	if err := msg.Decode(&v); err != nil || v == nil {
		return errFailedDecodeVote
	}
	if err := c.checkMessage(msgVote, v.View); err != nil {
		return err
	}
	if !c.isLeader() {
		return errIgnored
	}
	proposal := c.current.Proposal()
	if v.Phase < phasePrepare || v.Phase > phaseCommit {
		return errInconsistentSubject
	}
	if v.Digest != proposal.Hash() {
		if c.cert != nil {
			c.sawStray(v.Phase, v.Digest, msg.Address, msg.CommittedSeal)
		}
		return errInconsistentSubject
	}
	data, err := signData(v.Phase, v.View, proposal)
	if err != nil {
		return err
	}
	// the signature of the vote ends up in the QC and, for the COMMIT phase, in the header of the block: a bad one, as a
	// byzantine validator can send, would make the block invalid for everyone
	if err := c.checkSignature(data, msg.Address, msg.CommittedSeal); err != nil {
		c.logger.Warn("Invalid vote signature", "from", src, "err", err)
		return errInvalidVoteSignature
	}
	if c.votes[v.Phase] == nil {
		c.votes[v.Phase] = make(map[common.Address][]byte)
	}
	c.votes[v.Phase][msg.Address] = common.CopyBytes(msg.CommittedSeal)
	if c.cert != nil {
		c.compareVotes(v.Phase, msg.Address)
	}

	if len(c.votes[v.Phase]) >= c.quorum() && !c.qcSent[v.Phase] {
		c.qcSent[v.Phase] = true
		q, err := c.certify(v.Phase, v.Digest, c.votes[v.Phase])
		if err != nil {
			return err
		}
		payload, err := Encode(&qcMsg{QC: q})
		if err != nil {
			return err
		}
		c.toAll(&message{Code: msgQC, Msg: payload}, nil)
	}
	return nil
}

// handleQC is for the replicas: the QC of a phase moves them to the next one, and the QC of the last is the decision.
func (c *core) handleQC(msg *message, src istanbul.Validator) error {
	var m *qcMsg
	if err := msg.Decode(&m); err != nil || m == nil || !m.QC.valid() {
		return errFailedDecodeQC
	}
	q := m.QC
	if err := c.checkMessage(msgQC, q.View); err != nil {
		return err
	}
	if !c.valSet.IsProposer(src.Address()) {
		return errNotFromProposer
	}
	proposal := c.current.Proposal()
	if q.Digest != proposal.Hash() {
		// a certificate for another block: when it verifies it may prove with the one before that validators voted twice
		if c.cert != nil {
			_ = c.verifyQC(q, c.blockOf(q.Digest))
		}
		return errInconsistentSubject
	}
	// a QC of a phase which this validator went through already is not verified again (only the leader makes them,
	// and it makes one for each phase)
	if (q.Phase == phasePrepare && c.state >= StateVotedPreCommit) || (q.Phase == phasePreCommit && c.state >= StateVotedCommit) ||
		(q.Phase == phaseCommit && c.state >= StateDecided) {
		return nil
	}
	if err := c.verifyQC(q, proposal); err != nil {
		return err
	}

	switch q.Phase {
	case phasePrepare:
		if c.state < StateVotedPreCommit {
			c.prepareQC, c.prepareBlock = q, proposal
			if c.vote(phasePreCommit) {
				c.setState(StateVotedPreCommit)
			}
		}
	case phasePreCommit:
		if c.state < StateVotedCommit {
			// the lock: from now on this validator votes only for this block, or for one with a prepare QC of a higher view
			c.lockedQC, c.lockedBlock = q, proposal
			if c.vote(phaseCommit) {
				c.setState(StateVotedCommit)
			}
		}
	case phaseCommit:
		if c.state < StateDecided {
			c.decide(proposal, q)
		}
	}
	return nil
}

var _ = big.NewInt
