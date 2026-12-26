//go:build faulty

package fasthotstuff

import (
	"os"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// The faults of a validator for the tests: FASTHOTSTUFF_FAULT names one, and a test of the package sets faults.kind of a core.
const (
	// FaultEquivocate: the leader seals a second block of its round (the same transactions, a later time), sends both and votes
	// for both. The others go on with the first block they get; the two seals and the two votes are what evidence is made of.
	FaultEquivocate = "equivocate"
	// FaultBadProposal: the leader sends, in place of its proposal, the same block with a bit of the signature of its QC flipped
	// and sealed again. The block does not hold: the others refuse it and keep the proof.
	FaultBadProposal = "badproposal"
)

type faultKit struct {
	kind string
	// sibling is the hash of the second block of a round, for the vote
	sibling map[uint64]common.Hash
}

func newFaultKit() faultKit {
	return faultKit{kind: os.Getenv("FASTHOTSTUFF_FAULT"), sibling: map[uint64]common.Hash{}}
}

// resealed is the block with the change of mutate in its extra data, sealed again by this validator.
func (c *Core) resealed(block *types.Block, mutate func(h *types.Header, e *types.FastHotStuffExtra)) (*types.Block, error) {
	header := block.Header()
	extra, err := types.ExtractFastHotStuffExtra(header)
	if err != nil {
		return nil, err
	}
	extra.Seal = nil
	mutate(header, extra)
	if err := types.SetFastHotStuffExtra(header, extra); err != nil {
		return nil, err
	}
	hash, err := types.FastHotStuffSealHash(header)
	if err != nil {
		return nil, err
	}
	if extra.Seal, err = c.be.Sign(hash); err != nil {
		return nil, err
	}
	if err := types.SetFastHotStuffExtra(header, extra); err != nil {
		return nil, err
	}
	return block.WithSeal(header), nil
}

// secondBlock is the block again with a later time and the seal of this validator.
func (c *Core) secondBlock(block *types.Block) (*types.Block, error) {
	return c.resealed(block, func(h *types.Header, _ *types.FastHotStuffExtra) { h.Time++ })
}

// brokenBlock is the block with a bit of the signature of its QC flipped (in the BLS form, of the aggregate).
func (c *Core) brokenBlock(block *types.Block) (*types.Block, error) {
	return c.resealed(block, func(_ *types.Header, e *types.FastHotStuffExtra) {
		qc := *e.QC
		switch {
		case len(qc.Agg) > 0:
			qc.Agg = append([]byte{}, qc.Agg...)
			qc.Agg[len(qc.Agg)/2] ^= 0x01
		case len(qc.Sigs) > 0 && len(qc.Sigs[0]) > 10:
			sigs := make([][]byte, len(qc.Sigs))
			copy(sigs, qc.Sigs)
			sigs[0] = append([]byte{}, sigs[0]...)
			sigs[0][10] ^= 0x01
			qc.Sigs = sigs
		}
		e.QC = &qc
	})
}

// outgoing is what this validator sends in place of v; false when it sends nothing.
func (c *Core) outgoing(code uint8, v interface{}) (interface{}, bool) {
	switch c.faults.kind {
	case FaultBadProposal:
		if x, ok := v.(*types.Block); ok && code == msgProposal && x.NumberU64() > 1 {
			if bad, err := c.brokenBlock(x); err == nil {
				c.logger.Error("Fast-HotStuff: fault, a proposal with a broken QC", "round", x.Number(), "hash", bad.Hash())
				return bad, true
			}
		}
	case FaultEquivocate:
		switch x := v.(type) {
		case *types.Block:
			if code != msgProposal {
				break
			}
			second, err := c.secondBlock(x)
			if err != nil {
				break
			}
			extra, _ := types.ExtractFastHotStuffExtra(x.Header())
			if err := c.be.StoreBlock(second); err != nil {
				c.logger.Error("Fast-HotStuff: fault, the second block does not pass", "err", err)
				break
			}
			c.faults.sibling[extra.Round] = second.Hash()
			c.logger.Error("Fast-HotStuff: fault, second proposal", "round", extra.Round, "first", x.Hash(), "second", second.Hash())
			_ = c.be.Broadcast(encode(msgProposal, second))
		case *voteMsg:
			second, ok := c.faults.sibling[x.Round]
			if code != msgVote || !ok {
				break
			}
			to := c.leaderAfter(second, x.Round+1)
			if to == c.addr || to == (common.Address{}) {
				break
			}
			sig, signer, err := c.signVote(x.Round, second)
			if err != nil {
				break
			}
			c.logger.Error("Fast-HotStuff: fault, second vote", "round", x.Round, "second", second)
			_ = c.be.Send(to, encode(msgVote, &voteMsg{Round: x.Round, Hash: second, Sig: sig, Signer: signer}))
		}
	}
	return v, true
}
