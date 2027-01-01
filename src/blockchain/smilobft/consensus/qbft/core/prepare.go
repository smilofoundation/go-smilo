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
	"reflect"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
)

func (c *core) sendPrepare() {
	logger := c.logger.New("state", c.state)

	sub := c.current.Subject()
	encodedSubject, err := Encode(sub)
	if err != nil {
		logger.Error("Failed to encode", "subject", sub)
		return
	}
	c.broadcast(&message{Code: msgPrepare, Msg: encodedSubject})
	c.equivocate(msgPrepare, nil)
}

func (c *core) handlePrepare(msg *message, src istanbul.Validator) error {
	var prepare *istanbul.Subject
	if err := msg.Decode(&prepare); err != nil {
		return errFailedDecodePrepare
	}
	if err := c.checkMessage(msgPrepare, prepare.View); err != nil {
		return err
	}
	if err := c.verifySubject(prepare, src); err != nil {
		return err
	}
	if err := c.current.prepares.Add(msg); err != nil {
		c.logger.Error("Failed to add PREPARE message to round state", "msg", msg, "err", err)
		return err
	}

	// A quorum of PREPARE messages makes the block prepared in this round: remember it with its proof, and commit.
	if c.current.prepares.Size() >= c.quorum() && c.state.Cmp(StatePrepared) < 0 {
		c.preparedRound = new(big.Int).Set(c.current.Round())
		c.preparedProposal = c.current.Proposal()
		c.preparedProof = c.proofOfPrepares()
		c.setState(StatePrepared)
		c.sendCommit()
	}
	return nil
}

// proofOfPrepares lists the signed PREPARE messages of the round which make the quorum, ordered by sender.
func (c *core) proofOfPrepares() [][]byte {
	values := sortedByAddress(c.current.prepares.Values())
	proof := make([][]byte, 0, c.quorum())
	for _, m := range values {
		if len(proof) == c.quorum() {
			break
		}
		payload, err := m.Payload()
		if err != nil {
			continue
		}
		proof = append(proof, payload)
	}
	return proof
}

// verifySubject checks that a PREPARE or COMMIT is about our proposal of this round.
func (c *core) verifySubject(sub *istanbul.Subject, src istanbul.Validator) error {
	expected := c.current.Subject()
	if expected == nil || !reflect.DeepEqual(sub, expected) {
		c.logger.Warn("Inconsistent subjects", "from", src, "state", c.state, "expected", expected, "got", sub)
		return errInconsistentSubject
	}
	return nil
}
