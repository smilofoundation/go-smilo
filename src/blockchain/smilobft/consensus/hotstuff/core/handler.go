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

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/consensus/valvote"
)

// Start implements core.Engine.Start
func (c *core) Start() error {
	// Start a new round from last sequence + 1
	c.startNewView(common.Big0)

	// Tests will handle events itself, so we have to make subscribeEvents()
	// be able to call in test.
	c.subscribeEvents()
	go c.handleEvents()

	return nil
}

// Stop implements core.Engine.Stop
func (c *core) Stop() error {
	c.unsubscribeEvents()

	// Make sure the handler goroutine exits
	c.handlerStopCh <- struct{}{}
	// only now: the handler starts timers while it runs
	c.stopTimer()
	return nil
}

// ----------------------------------------------------------------------------

// Subscribe both internal and external events
func (c *core) subscribeEvents() {
	c.events = c.backend.EventMux().Subscribe(
		// external events
		istanbul.RequestEvent{},
		istanbul.MessageEvent{},
		// internal events
		backlogEvent{},
	)
	c.timeoutSub = c.backend.EventMux().Subscribe(
		timeoutEvent{},
	)
	c.finalCommittedSub = c.backend.EventMux().Subscribe(
		istanbul.FinalCommittedEvent{},
	)
}

// Unsubscribe all events
func (c *core) unsubscribeEvents() {
	c.events.Unsubscribe()
	c.timeoutSub.Unsubscribe()
	c.finalCommittedSub.Unsubscribe()
}

func (c *core) handleEvents() {
	// Clear state
	defer func() {
		c.current = nil
		<-c.handlerStopCh
	}()

	for {
		select {
		case event, ok := <-c.events.Chan():
			if !ok {
				return
			}
			// A real event arrived, process interesting content
			switch ev := event.Data.(type) {
			case istanbul.RequestEvent:
				r := &istanbul.Request{
					Proposal: ev.Proposal,
				}
				err := c.handleRequest(r)
				if err == errFutureMessage {
					c.logger.Debug("$$$ istanbul, handleEvents, RequestEvent arrived, errFutureMessage", "Proposal", ev.Proposal.Hash().Hex())
					c.storeRequestMsg(r)
				}
			case istanbul.MessageEvent:
				msg, err := c.handleMsg(ev.Payload)
				if err == nil {
					c.relay(msg.Code, ev.Payload)
				} else {
					c.logger.Debug("Message refused", "err", err)
				}
				// for a network which is not a full mesh (msg is nil when it is not signed by a validator)
				c.forward(msg, ev.Payload, err == nil)
			case backlogEvent:
				// No need to check signature for internal messages
				if err := c.handleCheckedMsg(ev.msg, ev.src); err == nil {
					p, err := ev.msg.Payload()
					if err != nil {
						c.logger.Warn("handleEvents, Get message payload failed", "err", err)
						continue
					}
					c.relay(ev.msg.Code, p)
				}
			}
		case event, ok := <-c.timeoutSub.Chan():
			if !ok {
				return
			}
			if ev, isTimeout := event.Data.(timeoutEvent); isTimeout && c.isCurrentTimeout(ev) {
				c.handleTimeoutMsg()
			}
		case event, ok := <-c.finalCommittedSub.Chan():
			if !ok {
				return
			}
			switch event.Data.(type) {
			case istanbul.FinalCommittedEvent:
				err := c.handleFinalCommitted()
				if err != nil {
					c.logger.Error("$$$ istanbul, handleEvents, FinalCommittedEvent, handleFinalCommitted", "err", err)
				}
			}
		}
	}
}

// sendEvent sends events to mux
func (c *core) sendEvent(ev interface{}) {
	err := c.backend.EventMux().Post(ev)
	if err != nil {
		c.logger.Error("$$$ istanbul, sendEvent", "err", err)
	}
}

func (c *core) handleMsg(payload []byte) (*message, error) {
	logger := c.logger.New()

	// Decode message and check its signature
	msg := new(message)
	if err := msg.FromPayload(payload, c.validateFn); err != nil {
		c.keepEarly(msg, payload)
		logger.Error("Failed to decode message from payload", "err", err)
		return nil, err
	}

	// Only accept message if the address is valid
	_, src := c.valSet.GetByAddress(msg.Address)
	if src == nil {
		logger.Error("Invalid address in message", "msg", msg)
		return nil, istanbul.ErrUnauthorizedAddress
	}

	return msg, c.handleCheckedMsg(msg, src)
}

func (c *core) handleCheckedMsg(msg *message, src istanbul.Validator) error {
	logger := c.logger.New("address", c.address, "from", src)

	// Store the message if it's a future message
	testBacklog := func(err error) error {
		if err == errFutureMessage {
			c.storeBacklog(msg, src)
		}

		return err
	}

	switch msg.Code {
	case msgPropose:
		return testBacklog(c.handlePropose(msg, src))
	case msgVote:
		return testBacklog(c.handleVote(msg, src))
	case msgQC:
		return testBacklog(c.handleQC(msg, src))
	case msgNewView:
		return testBacklog(c.handleNewView(msg, src))
	case msgTimeout:
		return testBacklog(c.handleTimeout(msg, src))
	default:
		logger.Error("Invalid message", "msg", msg)
	}

	return errInvalidMessage
}

func (c *core) handleTimeoutMsg() {
	lastProposal, _ := c.backend.LastProposal()
	if lastProposal != nil && lastProposal.Number().Cmp(c.current.Sequence()) >= 0 {
		c.logger.Trace("view timeout, catch up latest sequence", "number", lastProposal.Number().Uint64())
		c.startNewView(common.Big0)
		return
	}
	c.nextView()
}

// relay passes a message on to the other validators when it is one for all of them (a PROPOSE, a QC, a TIMEOUT): on a
// network which is not a full mesh that is what brings it to the validators which are not peers of its sender. The votes
// and the NEW-VIEW messages are for the leader only and are not passed on: the validators have to be peers (full mesh).
func (c *core) relay(code uint64, payload []byte) {
	switch code {
	case msgPropose, msgQC, msgTimeout:
		if err := c.backend.Gossip(c.valSet, payload); err != nil {
			c.logger.Error("Failed to gossip", "err", err)
		}
	}
}

// keepEarly keeps a refused message of the next height whose sender is not a validator of this one but has an open vote to
// be added: it is looked at again, signature and all, when the validators of that height are known (valvote.Early).
func (c *core) keepEarly(msg *message, payload []byte) {
	if c.current == nil || c.valSet == nil {
		return
	}
	if _, v := c.valSet.GetByAddress(msg.Address); v != nil || !c.backend.Joining(c.current.Sequence().Uint64(), msg.Address) {
		return
	}
	data, err := msg.PayloadNoSig()
	if err != nil || !valvote.Signed(data, msg.Signature, msg.Address) {
		return
	}
	view, _ := sentView(msg)
	if validView(view) && view.Sequence.Uint64() == c.current.Sequence().Uint64()+1 {
		c.early.Keep(payload)
	}
}
