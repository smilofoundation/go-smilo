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
	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
)

const (
	// maxBacklogPerValidator is the number of future messages kept for one validator.
	maxBacklogPerValidator = 2048
)

var (
	// msgPriority is defined for calculating processing priority to speedup consensus
	msgPriority = map[uint64]int{
		msgPropose: 1,
		msgQC:      2,
		msgVote:    3,
		msgNewView: 4,
		msgTimeout: 5,
	}
)

// checkMessage checks the message state
// return errInvalidMessage if the message is invalid
// return errFutureMessage if the message view is larger than current view
// return errOldMessage if the message view is smaller than current view
func (c *core) checkMessage(msgCode uint64, view *istanbul.View) error {
	if !validView(view) {
		return errInvalidMessage
	}

	cv := c.currentView()
	if view.Sequence.Cmp(cv.Sequence) > 0 {
		return errFutureMessage
	}
	if view.Sequence.Cmp(cv.Sequence) < 0 {
		return errOldMessage
	}

	cmp := view.Round.Cmp(cv.Round)
	switch msgCode {
	case msgNewView, msgTimeout:
		// For the leader of a view which this validator is not in yet, and for the synchronisation of the views: a message
		// of a view above ours counts, however far (the sets keep a few messages of a validator, see senderViews).
		if cmp < 0 {
			return errOldMessage
		}
		return nil
	}
	// PROPOSE, VOTE and QC of a view above ours wait; of one below are old
	if cmp > 0 {
		return errFutureMessage
	}
	if cmp < 0 {
		return errOldMessage
	}
	// the votes and the QCs are about the proposal of the view, which this validator does not have yet
	if msgCode != msgPropose && c.current.Proposal() == nil {
		return errFutureMessage
	}
	return nil
}

// viewOf is the view in the payload of a message, nil when the payload is not what its code says.
func viewOf(msg *message) *istanbul.View {
	switch msg.Code {
	case msgPropose:
		var p *proposeMsg
		if err := msg.Decode(&p); err == nil {
			return p.View
		}
	case msgVote:
		var v *voteMsg
		if err := msg.Decode(&v); err == nil && v != nil {
			return v.View
		}
	case msgQC:
		var m *qcMsg
		if err := msg.Decode(&m); err == nil && m != nil && m.QC != nil {
			return m.QC.View
		}
	case msgNewView:
		var n *newViewMsg
		if err := msg.Decode(&n); err == nil && n != nil {
			return n.View
		}
	case msgTimeout:
		var t *timeoutMsg
		if err := msg.Decode(&t); err == nil && t != nil {
			return t.View
		}
	}
	return nil
}

func (c *core) storeBacklog(msg *message, src istanbul.Validator) {
	logger := c.logger.New("from", src, "state", c.state)

	if src.Address() == c.Address() {
		logger.Warn("Backlog from self")
		return
	}

	logger.Trace("Store future message")

	c.backlogsMu.Lock()
	defer c.backlogsMu.Unlock()

	logger.Debug("Retrieving backlog queue", "for", src.Address(), "backlogs_size", len(c.backlogs))
	backlog := c.backlogs[src.Address()]
	if backlog == nil {
		backlog = newBacklogQueue()
	}
	view := viewOf(msg)
	if view == nil {
		return
	}
	size := len(msg.Msg)
	if backlog.Size() >= maxBacklogPerValidator || backlog.Bytes()+size > maxBacklogBytes {
		logger.Warn("The backlog of the validator is full, drop the message")
		return
	}
	backlog.Push(&backlogItem{msg: msg, seq: view.Sequence.Uint64(), round: view.Round.Uint64(), rank: msgPriority[msg.Code], size: size})
	c.backlogs[src.Address()] = backlog
}

func (c *core) processBacklog() {
	c.backlogsMu.Lock()
	defer c.backlogsMu.Unlock()

	for addr, backlog := range c.backlogs {
		// the validator of the address in the set of this height; one which is not in it has no backlog any more
		_, src := c.valSet.GetByAddress(addr)
		if src == nil || backlog == nil || backlog.Empty() {
			delete(c.backlogs, addr)
			continue
		}
		//if c.valSet != nil {
		//	_, src := c.valSet.GetByAddress(src.Address())
		//	if src == nil {
		//		// validator is not available
		//		delete(c.backlogs, src)
		//		continue
		//	}
		//} else {
		//	log.Warn("c.valSet is nil, wtf ?")
		//}
		logger := c.logger.New("from", src, "state", c.state)
		// The messages which are still of the future wait here, and go back into the queue after it was gone through: the
		// order of the queue is not the order in which messages become processable (a ROUND-CHANGE or TIMEOUT of a later
		// round is processable before a PREPARE or VOTE of an earlier one is), so a future message does not stop the queue.
		var waiting []*backlogItem

		// We stop processing if
		//   1. backlog is empty
		//   2. The first message in queue is a future message
		for !backlog.Empty() {
			item := backlog.Pop()
			msg := item.msg
			view := viewOf(msg)
			if view == nil {
				logger.Debug("Nil view", "msg", msg)
				continue
			}
			// Push back if it's a future message
			err := c.checkMessage(msg.Code, view)
			if err != nil {
				if err == errFutureMessage {
					log.Debug("istanbul, core/backlog.go, checkMessage, errFutureMessage", "view", view, "c.currentView().Sequence", c.currentView().Sequence)
					logger.Trace("Stop processing backlog", "msg", msg)
					waiting = append(waiting, item)
					continue
				}
				logger.Trace("Skip the backlog event", "msg", msg, "err", err)
				continue
			}
			logger.Trace("Post backlog event", "msg", msg)

			go c.sendEvent(backlogEvent{
				src: src,
				msg: msg,
			})
		}
		for _, item := range waiting {
			backlog.Push(item)
		}
		if backlog.Empty() {
			delete(c.backlogs, addr)
		}
	}
}
