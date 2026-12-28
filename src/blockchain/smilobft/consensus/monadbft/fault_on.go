//go:build faulty

package monadbft

import (
	"os"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// The faults of a validator for the tests: MONADBFT_FAULT names one, and a test of the package sets faults.kind of a core.
const (
	// FaultEquivocate: the leader signs a second proposal of its view (the same block with a later time, sealed again), sends both to
	// everyone and votes for both. The others go on with the first block they get; the two proposal signatures and the two votes are what
	// evidence is made of.
	FaultEquivocate = "equivocate"
	// FaultBadTC: the leader attaches to its proposal a TC which does not hold (a proposal after the QC of the view before has none) and
	// signs it with its Bind. The others refuse the proposal and keep the proof.
	FaultBadTC = "badtc"
	// FaultBadNEC: as FaultBadTC with an NEC whose shape is wrong.
	FaultBadNEC = "badnec"
)

type faultKit struct {
	kind string
	// sibling is the hash of the second block of a view, for the vote
	sibling map[uint64]common.Hash
}

func newFaultKit() faultKit {
	return faultKit{kind: os.Getenv("MONADBFT_FAULT"), sibling: map[uint64]common.Hash{}}
}

// secondBlock is the block again with a later time and the seal of this validator.
func (c *Core) secondBlock(block *types.Block) (*types.Block, error) {
	header := block.Header()
	extra, err := types.ExtractMonadExtra(header)
	if err != nil {
		return nil, err
	}
	extra.Seal = nil
	header.Time++
	if err := types.SetMonadExtra(header, extra); err != nil {
		return nil, err
	}
	hash, err := types.MonadSealHash(header)
	if err != nil {
		return nil, err
	}
	if extra.Seal, err = c.be.Sign(hash); err != nil {
		return nil, err
	}
	if err := types.SetMonadExtra(header, extra); err != nil {
		return nil, err
	}
	return block.WithSeal(header), nil
}

// bound is the proposal with a TC and an NEC of this validator's choice and the Bind of its leader over them: what a leader which means
// to be caught signs.
func (c *Core) bound(p *proposalMsg, tc *types.MonadTC, nec *types.MonadNEC) (*proposalMsg, error) {
	th, nh := types.MonadAttachmentHashes(tc, nec)
	bind, err := c.be.Sign(types.MonadBindHash(types.MonadProposalID(p.Block.Hash(), p.View), th, nh))
	if err != nil {
		return nil, err
	}
	q := *p
	q.TC, q.NEC, q.Bind = tc, nec, bind
	return &q, nil
}

// outgoing is what this validator sends in place of v; false when it sends nothing.
func (c *Core) outgoing(code uint8, v interface{}) (interface{}, bool) {
	p, ok := v.(*proposalMsg)
	if !ok || code != msgProposal || c.faults.kind == "" || p.TC != nil || p.NEC != nil {
		return v, true
	}
	switch c.faults.kind {
	case FaultEquivocate:
		second, err := c.secondBlock(p.Block)
		if err != nil {
			break
		}
		if err := c.be.StoreBlock(second); err != nil {
			c.logger.Error("MonadBFT: fault, the second block does not pass", "err", err)
			break
		}
		sig, err := c.be.Sign(types.MonadProposalID(second.Hash(), p.View))
		if err != nil {
			break
		}
		c.faults.sibling[p.View] = second.Hash()
		c.logger.Error("MonadBFT: fault, second proposal", "view", p.View, "first", p.Block.Hash(), "second", second.Hash())
		_ = c.be.Broadcast(encode(msgProposal, &proposalMsg{View: p.View, Block: second, Sig: sig}))
	case FaultBadTC:
		_, e, okb := blockView(p.Block)
		if !okb || e == nil || p.View < 2 {
			break
		}
		if q, err := c.bound(p, &types.MonadTC{View: p.View - 1, HighQC: e.QC}, nil); err == nil {
			c.logger.Error("MonadBFT: fault, a proposal with a TC which does not hold", "view", p.View)
			return q, true
		}
	case FaultBadNEC:
		if p.View < 2 {
			break
		}
		if q, err := c.bound(p, nil, &types.MonadNEC{View: p.View, HighTipQCView: p.View}); err == nil {
			c.logger.Error("MonadBFT: fault, a proposal with an NEC which does not hold", "view", p.View)
			return q, true
		}
	}
	return v, true
}

// extraVoteLocked is the vote of the leader which equivocated for its second block: sent to the validators which count it (the leader of
// the view and the one of the next view).
func (c *Core) extraVoteLocked(v *voteMsg) {
	second, ok := c.faults.sibling[v.View]
	if c.faults.kind != FaultEquivocate || !ok || second == v.BlockHash {
		return
	}
	sig, signer, err := c.signVote(v.View, second)
	if err != nil {
		return
	}
	c.logger.Error("MonadBFT: fault, second vote", "view", v.View, "second", second)
	_ = c.be.Broadcast(encode(msgVote, &voteMsg{View: v.View, BlockHash: second, Sig: sig, Signer: signer}))
}
