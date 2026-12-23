//go:build faulty

package core

import (
	"os"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// The faults of a validator for the tests: HOTSTUFF_FAULT names one, and a test of the package sets faults.kind of a core.
// Each is a thing which a Byzantine validator can do with what it sends, and the others must live through it: the chain
// goes on, and nothing wrong is committed. Equivocation (equivocate_on.go) and the crash points (crash_on.go) are others.
const (
	// FaultSilentLeader: the validator does not send the PROPOSE of the views it leads.
	FaultSilentLeader = "silent-leader"
	// FaultWithholdVotes: the validator sends no vote.
	FaultWithholdVotes = "withhold-votes"
	// FaultInvalidProposal: the PROPOSE of the validator has a block with a state root which is not the one of the execution.
	FaultInvalidProposal = "invalid-proposal"
	// FaultStaleCertificate: the NEW-VIEW of the validator names no QC, whatever it holds (the leader of the next view
	// may then pick a lower block than the one which a quorum prepared; the lock is what keeps the others safe).
	FaultStaleCertificate = "stale-qc"
)

type faultKit struct{ kind string }

func newFaultKit() faultKit { return faultKit{kind: os.Getenv("HOTSTUFF_FAULT")} }

// outgoing is what this validator sends in place of msg; false when it sends nothing.
func (c *core) outgoing(msg *message, seal []byte) (*message, []byte, bool) {
	switch c.faults.kind {
	case FaultSilentLeader:
		if msg.Code == msgPropose {
			c.logger.Error("HotStuff: fault, no proposal", "view", c.currentView())
			return nil, nil, false
		}
	case FaultWithholdVotes:
		if msg.Code == msgVote {
			c.logger.Error("HotStuff: fault, vote withheld", "view", c.currentView())
			return nil, nil, false
		}
	case FaultInvalidProposal:
		if msg.Code != msgPropose {
			break
		}
		var p proposeMsg
		if err := rlpDecode(msg.Msg, &p); err != nil {
			break
		}
		block, ok := p.Proposal.(*types.Block)
		if !ok {
			break
		}
		header := block.Header()
		header.Root = common.Hash{0xde, 0xad}
		bad := block.WithSeal(header)
		payload, err := Encode(&proposeMsg{View: p.View, Proposal: bad, Justify: p.Justify})
		if err != nil {
			break
		}
		var signed []byte
		if c.cert != nil {
			if signed, err = c.sign(proposeData(p.View, bad.Hash())); err != nil {
				break
			}
		}
		c.logger.Error("HotStuff: fault, invalid proposal", "view", p.View, "hash", bad.Hash())
		return &message{Code: msgPropose, Msg: payload}, signed, true
	case FaultStaleCertificate:
		if msg.Code != msgNewView {
			break
		}
		var nv newViewMsg
		if err := rlpDecode(msg.Msg, &nv); err != nil {
			break
		}
		payload, err := Encode(&newViewMsg{View: nv.View})
		if err != nil {
			break
		}
		c.logger.Error("HotStuff: fault, stale certificate", "view", nv.View)
		return &message{Code: msgNewView, Msg: payload}, seal, true
	}
	return msg, seal, true
}
