//go:build faulty

package chainedhotstuff

import (
	"os"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// The faults of a validator for the tests: HOTSTUFF_FAULT names one, and a test of the package sets faults.kind of a core.
// Each is a thing which a Byzantine validator can do with what it sends, and the others must live through it: the chain
// goes on, and nothing wrong is committed. The names are the ones of the hotstuff engine (consensus/hotstuff/core/fault_on.go).
const (
	// FaultSilentLeader: the validator does not send the proposals of the rounds it leads.
	FaultSilentLeader = "silent-leader"
	// FaultWithholdVotes: the validator sends no vote.
	FaultWithholdVotes = "withhold-votes"
	// FaultInvalidProposal: the proposal of the validator is a block with a state root which is not the one of the execution
	// (with the seal of the leader on it).
	FaultInvalidProposal = "invalid-proposal"
	// FaultStaleCertificate: the timeouts of the validator name the QC of the genesis, whatever it holds (a timeout which
	// is signed for round 0: it can only lower what the TC of the round learns of the highest QC, not the TC's own).
	FaultStaleCertificate = "stale-qc"
)

type faultKit struct{ kind string }

func newFaultKit() faultKit { return faultKit{kind: os.Getenv("HOTSTUFF_FAULT")} }

// outgoing is what this validator sends in place of v; false when it sends nothing.
func (c *Core) outgoing(code uint8, v interface{}) (interface{}, bool) {
	switch c.faults.kind {
	case FaultSilentLeader:
		if code == msgProposal {
			c.logger.Error("Chained HotStuff: fault, no proposal", "round", c.round)
			return nil, false
		}
	case FaultWithholdVotes:
		if code == msgVote {
			c.logger.Error("Chained HotStuff: fault, vote withheld", "round", c.round)
			return nil, false
		}
	case FaultInvalidProposal:
		block, ok := v.(*types.Block)
		if code != msgProposal || !ok {
			break
		}
		header := block.Header()
		extra, err := types.ExtractJolteonExtra(header)
		if err != nil {
			break
		}
		header.Root = common.Hash{0xde, 0xad}
		extra.Seal = nil
		if err := types.SetJolteonExtra(header, extra); err != nil {
			break
		}
		hash, err := types.JolteonSealHash(header)
		if err != nil {
			break
		}
		if extra.Seal, err = c.be.Sign(hash); err != nil {
			break
		}
		if err := types.SetJolteonExtra(header, extra); err != nil {
			break
		}
		bad := block.WithSeal(header)
		c.logger.Error("Chained HotStuff: fault, invalid proposal", "round", extra.Round, "hash", bad.Hash())
		return bad, true
	case FaultStaleCertificate:
		t, ok := v.(*timeoutMsg)
		if code != msgTimeout || !ok {
			break
		}
		sig, err := c.be.Sign(types.JolteonTimeoutHash(c.genesis, t.Round, 0))
		if err != nil {
			break
		}
		c.logger.Error("Chained HotStuff: fault, stale certificate", "round", t.Round)
		return &timeoutMsg{Round: t.Round, HighQC: &types.JolteonQC{Hash: c.genesis}, Sig: sig}, true
	}
	return v, true
}
