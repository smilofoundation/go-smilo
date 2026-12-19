package core

import (
	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
)

// The validators of a network need not all be peers of each other: a validator passes on what another one needs. The
// PROPOSE, the QC and the TIMEOUT of a message which it handled are gossiped anyway (relay); forward passes on what is left,
// the VOTE and the NEW-VIEW for the leader of a view, and a message which this validator could not handle itself.

// forwardViews is how far above its own view a validator passes messages on.
const forwardViews = 8

// forwardKey is one message of a validator: it is passed on once, so that a validator which sends many different ones for
// a view does not make the others multiply them.
type forwardKey struct {
	sender common.Address
	code   uint64
	view   uint64
	phase  uint64
}

// sentView is the view and the phase which a message says it is of, nil when it cannot be read.
func sentView(msg *message) (*istanbul.View, uint64) {
	switch msg.Code {
	case msgPropose:
		var p *proposeMsg
		if msg.Decode(&p) == nil && p != nil {
			return p.View, 0
		}
	case msgVote:
		var v *voteMsg
		if msg.Decode(&v) == nil && v != nil {
			return v.View, v.Phase
		}
	case msgQC:
		var q *qcMsg
		if msg.Decode(&q) == nil && q != nil && q.QC != nil {
			return q.QC.View, q.QC.Phase
		}
	case msgNewView:
		var n *newViewMsg
		if msg.Decode(&n) == nil && n != nil {
			return n.View, 0
		}
	case msgTimeout:
		var t *timeoutMsg
		if msg.Decode(&t) == nil && t != nil {
			return t.View, 0
		}
	}
	return nil, 0
}

// forward passes a signed message of a validator on. handled says that this validator used it.
func (c *core) forward(msg *message, payload []byte, handled bool) {
	if msg == nil || c.current == nil || msg.Address == c.address {
		return
	}
	directed := msg.Code == msgVote || msg.Code == msgNewView
	if handled && !directed {
		return // relay has gossiped it
	}
	view, phase := sentView(msg)
	if !validView(view) || view.Sequence.Cmp(c.current.Sequence()) != 0 {
		return
	}
	round, current := view.Round.Uint64(), c.current.Round().Uint64()
	if round+1 < current || round > current+forwardViews {
		return
	}
	var leader common.Address
	if directed || msg.Code == msgPropose || msg.Code == msgQC {
		leader = c.leaderOf(round)
	}
	switch {
	case directed && leader == c.address:
		return // it is for this validator
	case (msg.Code == msgPropose || msg.Code == msgQC) && msg.Address != leader:
		return // only the leader of a view proposes in it and certifies
	}
	key := forwardKey{sender: msg.Address, code: msg.Code, view: round, phase: phase}
	if _, done := c.forwarded[key]; done {
		return
	}
	c.forwarded[key] = struct{}{}
	if directed {
		c.sendTowards(leader, payload)
		return
	}
	if err := c.backend.Gossip(c.valSet, payload); err != nil {
		c.logger.Debug("Failed to gossip", "err", err)
	}
}

// sendTowards sends a message for one validator: to it when it is a peer, else to all peers, which pass it on.
func (c *core) sendTowards(to common.Address, payload []byte) {
	if err := c.backend.Send(to, payload); err != nil {
		if err := c.backend.Gossip(c.valSet, payload); err != nil {
			c.logger.Warn("Failed to send towards the leader", "leader", to, "err", err)
		}
	}
}
