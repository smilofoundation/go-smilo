//go:build faulty

package core

import (
	"os"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// equivocate makes this validator, when HOTSTUFF_EQUIVOCATE is set, send a second signed proposal for every view it leads
// with BLS certificates: the block of the first with another time. For the live test of the evidence.
func (c *core) equivocate(proposal istanbul.Proposal) {
	block, ok := proposal.(*types.Block)
	if os.Getenv("HOTSTUFF_EQUIVOCATE") == "" || c.cert == nil || !ok {
		return
	}
	header := block.Header()
	header.Time++
	other := block.WithSeal(header)
	signed, err := c.sign(proposeData(c.currentView(), other.Hash()))
	if err != nil {
		return
	}
	payload, err := Encode(&proposeMsg{View: c.currentView(), Proposal: other})
	if err != nil {
		return
	}
	c.logger.Error("HotStuff: equivocating", "number", block.Number(), "hash", other.Hash())
	c.toAll(&message{Code: msgPropose, Msg: payload}, signed)
}
