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

	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
)

const (
	// maxRoundsAhead is how far above the round of the validator a PRE-PREPARE can be.
	maxRoundsAhead = 1000
	// maxBacklogPerValidator is the number of future messages kept for one validator.
	maxBacklogPerValidator = 2048
)

var (
	// msgPriority is defined for calculating processing priority to speedup consensus
	// msgPreprepare > msgCommit > msgPrepare
	msgPriority = map[uint64]int{
		msgPreprepare: 1,
		msgCommit:     2,
		msgPrepare:    3,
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

	// The messages of a round which the validator is not in yet:
	//   - a ROUND-CHANGE of the current round or a later one counts
	//   - a PRE-PREPARE of a later round is looked at by its handler: its justification may move the validator to that round
	//   - the PREPARE and COMMIT messages of a later round wait in the backlog
	cmp := view.Round.Cmp(cv.Round)
	switch msgCode {
	case msgRoundChange:
		// A round far ahead counts: a validator which was away for long learns the round of the network from these.
		// The sets stay small because a validator has only a few messages in them (roundChangeSet.add).
		if cmp < 0 {
			return errOldMessage
		}
		return nil
	case msgPreprepare:
		if cmp < 0 {
			return errOldMessage
		}
		// A PRE-PREPARE of a round far ahead costs a verification of its justification (a quorum of messages each with
		// a quorum of signatures): it is not looked at. The ROUND-CHANGE messages bring the validator to such a round.
		if new(big.Int).Sub(view.Round, cv.Round).Cmp(big.NewInt(maxRoundsAhead)) > 0 {
			return errInvalidMessage
		}
		return nil
	}
	if cmp > 0 {
		return errFutureMessage
	}
	if cmp < 0 {
		return errOldMessage
	}

	// StateAcceptRequest only accepts msgPreprepare: PREPARE and COMMIT need the proposal
	if c.state == StateAcceptRequest {
		return errFutureMessage
	}
	return nil
}

// viewOf is the view in the payload of a message, nil when the payload is not what its code says.
func viewOf(msg *message) *istanbul.View {
	switch msg.Code {
	case msgPreprepare:
		var p *preprepareMsg
		if err := msg.Decode(&p); err == nil {
			return p.View
		}
	case msgRoundChange:
		var r *roundChangeMsg
		if err := msg.Decode(&r); err == nil {
			return r.View
		}
	default:
		var s *istanbul.Subject
		if err := msg.Decode(&s); err == nil && s != nil {
			return s.View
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
