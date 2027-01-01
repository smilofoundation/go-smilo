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
	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
)

func (c *core) sendCommit() {
	logger := c.logger.New("state", c.state)

	sub := c.current.Subject()
	encodedSubject, err := Encode(sub)
	if err != nil {
		logger.Error("Failed to encode", "subject", sub)
		return
	}
	c.broadcast(&message{Code: msgCommit, Msg: encodedSubject})
	c.equivocate(msgCommit, nil)
}

func (c *core) handleCommit(msg *message, src istanbul.Validator) error {
	var commit *istanbul.Subject
	if err := msg.Decode(&commit); err != nil {
		return errFailedDecodeCommit
	}
	if err := c.checkMessage(msgCommit, commit.View); err != nil {
		return err
	}
	if err := c.verifySubject(commit, src); err != nil {
		return err
	}

	// The committed seals end up in the block: a bad one, as a byzantine validator can send, makes the block invalid
	// for every other node and stops the chain.
	seal, err := sealData(c.current.Proposal(), c.current.Round())
	if err != nil {
		return err
	}
	if err := c.backend.CheckSignature(seal, msg.Address, msg.CommittedSeal); err != nil {
		c.logger.Warn("Invalid committed seal", "from", src, "err", err)
		return errInvalidCommittedSeal
	}
	if err := c.current.commits.Add(msg); err != nil {
		c.logger.Error("Failed to record commit message", "msg", msg, "err", err)
		return err
	}

	// A quorum of COMMIT messages for the proposal commits it, with or without the PREPARE messages of this node.
	if c.current.commits.Size() >= c.quorum() && c.state.Cmp(StateCommitted) < 0 {
		c.commit()
	}
	return nil
}
