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
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/consensus/reproposal"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// sendNewView tells the leader of the view this validator entered what it holds the prepare QC of, with the block.
func (c *core) sendNewView() {
	nv := &newViewMsg{View: c.currentView()}
	if c.prepareQC != nil && c.prepareBlock != nil {
		block, err := rlp.EncodeToBytes(c.prepareBlock)
		if err != nil {
			c.logger.Error("Failed to encode the block of the prepare QC", "err", err)
			return
		}
		nv.HighQC, nv.Block = []*qc{c.prepareQC}, block
	}
	if nv.HighQC == nil {
		nv.HighQC = []*qc{}
	}
	payload, err := Encode(nv)
	if err != nil {
		c.logger.Error("Failed to encode NEW-VIEW", "err", err)
		return
	}
	c.toLeader(c.valSet.GetProposer().Address(), &message{Code: msgNewView, Msg: payload}, nil)
}

// handleNewView is for the leader of the view the message names: it keeps the message, and proposes with a quorum of them.
func (c *core) handleNewView(msg *message, src istanbul.Validator) error {
	var nv *newViewMsg
	if err := msg.Decode(&nv); err != nil || nv == nil || !validView(nv.View) || len(nv.HighQC) > 1 {
		return errFailedDecodeNewView
	}
	if err := c.checkMessage(msgNewView, nv.View); err != nil {
		return err
	}
	if c.leaderOf(nv.View.Round.Uint64()) != c.address {
		return errIgnored // it is addressed to the leader of the view
	}
	// one NEW-VIEW of a validator for a view: a second one is not looked at, whatever its QC (a QC costs a quorum of
	// signature checks)
	if _, ok := c.newViews.byView[nv.View.Round.Uint64()][msg.Address]; ok {
		return nil
	}
	entry := &nvEntry{sender: msg.Address}
	if len(nv.HighQC) == 1 {
		q := nv.HighQC[0]
		block, err := nv.block()
		if err != nil || block == nil || !q.valid() || q.Phase != phasePrepare ||
			q.View.Sequence.Cmp(nv.View.Sequence) != 0 || q.View.Round.Cmp(nv.View.Round) >= 0 ||
			block.Hash() != q.Digest || block.Number().Cmp(nv.View.Sequence) != 0 {
			return errInvalidNewView
		}
		if err := c.verifyQC(q, nil); err != nil {
			return errInvalidNewView
		}
		// the hash says nothing about the seals, the round and the body: the block is taken as its proposer made it
		if block, err = reproposal.Clean(block); err != nil {
			return errInvalidNewView
		}
		entry.qc, entry.block = q, block
	}
	c.newViews.add(nv.View.Round.Uint64(), msg.Address, entry)
	c.proposeIfReady()
	return nil
}

// sendTimeout tells every validator which view this one entered because of a timeout.
func (c *core) sendTimeout(view *big.Int) {
	if c.sentNew != nil && c.sentNew.Cmp(view) >= 0 {
		return
	}
	payload, err := Encode(&timeoutMsg{View: &istanbul.View{Sequence: new(big.Int).Set(c.current.Sequence()), Round: new(big.Int).Set(view)}})
	if err != nil {
		return
	}
	c.sentNew = new(big.Int).Set(view)
	c.toAll(&message{Code: msgTimeout, Msg: payload}, nil)
}

// handleTimeout is the synchronisation of the views: F+1 validators in views above ours mean that at least one honest one
// timed out there, so the view we wait in is not going to finish; we go to the smallest of them. A quorum in one view
// makes it ours.
func (c *core) handleTimeout(msg *message, src istanbul.Validator) error {
	var t *timeoutMsg
	if err := msg.Decode(&t); err != nil || t == nil || !validView(t.View) {
		return errFailedDecodeTimeout
	}
	if err := c.checkMessage(msgTimeout, t.View); err != nil {
		return err
	}
	c.timeouts.add(t.View.Round.Uint64(), msg.Address, struct{}{})
	current := c.current.Round().Uint64()
	if v, ok := c.timeouts.maxViewWithQuorum(c.quorum()); ok && v > current {
		c.startNewView(new(big.Int).SetUint64(v))
	} else if c.timeouts.higherSenders(current) >= c.valSet.F()+1 {
		v := new(big.Int).SetUint64(c.timeouts.minHigherView(current))
		c.startNewView(v)
		c.sendTimeout(v)
	}
	return nil
}

var _ = common.Address{}
var _ = types.BFTExtraSeal
