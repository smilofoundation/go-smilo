//go:build faulty

package core

import (
	"os"
	"strings"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// equivocate makes this validator, when QBFT_EQUIVOCATE names the message ("proposal", "prepare", "commit", a list with
// commas), send a second signed message of that code in every round it signs one, about another block: for the live test
// of the evidence. It is sent after the first, to all validators; the safety file is not asked, which is the point.
func (c *core) equivocate(code uint64, proposal istanbul.Proposal) {
	want := map[uint64]string{msgPreprepare: "proposal", msgPrepare: "prepare", msgCommit: "commit"}[code]
	if want == "" || !strings.Contains(","+os.Getenv("QBFT_EQUIVOCATE")+",", ","+want+",") {
		return
	}
	var msg *message
	view := c.currentView()
	switch code {
	case msgPreprepare:
		block, ok := proposal.(*types.Block)
		if !ok {
			return
		}
		header := block.Header()
		header.Time++
		payload, err := Encode(&preprepareMsg{View: view, Proposal: block.WithSeal(header)})
		if err != nil {
			return
		}
		msg = &message{Code: msgPreprepare, Msg: payload}
	default:
		sub := c.current.Subject()
		if sub == nil {
			return
		}
		other := *sub
		other.Digest[0] ^= 1
		payload, err := Encode(&other)
		if err != nil {
			return
		}
		msg = &message{Code: code, Msg: payload}
	}
	data, err := c.finalizeMessage(msg)
	if err != nil {
		return
	}
	c.logger.Error("QBFT: equivocating", "code", code, "view", view)
	_ = c.backend.Broadcast(c.valSet, data)
}
