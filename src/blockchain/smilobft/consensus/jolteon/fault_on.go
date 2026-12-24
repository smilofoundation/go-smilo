//go:build faulty

package jolteon

import (
	"os"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// The faults of a validator for the tests: JOLTEON_FAULT names one, and a test of the package sets faults.kind of a core.
const (
	// FaultEquivocate: the leader seals a second block of its round (the same transactions, a later time), sends both and votes
	// for both. The others go on with the first block they get; the two seals and the two votes are what evidence is made of.
	FaultEquivocate = "equivocate"
)

type faultKit struct {
	kind string
	// sibling is the hash of the second block of a round, for the vote
	sibling map[uint64]common.Hash
}

func newFaultKit() faultKit {
	return faultKit{kind: os.Getenv("JOLTEON_FAULT"), sibling: map[uint64]common.Hash{}}
}

// secondBlock is the block again with a later time and the seal of this validator.
func (c *Core) secondBlock(block *types.Block) (*types.Block, error) {
	header := block.Header()
	header.Time++
	extra, err := types.ExtractJolteonExtra(header)
	if err != nil {
		return nil, err
	}
	extra.Seal = nil
	if err := types.SetJolteonExtra(header, extra); err != nil {
		return nil, err
	}
	hash, err := types.JolteonSealHash(header)
	if err != nil {
		return nil, err
	}
	if extra.Seal, err = c.be.Sign(hash); err != nil {
		return nil, err
	}
	if err := types.SetJolteonExtra(header, extra); err != nil {
		return nil, err
	}
	return block.WithSeal(header), nil
}

// outgoing is what this validator sends in place of v; false when it sends nothing.
func (c *Core) outgoing(code uint8, v interface{}) (interface{}, bool) {
	if c.faults.kind != FaultEquivocate {
		return v, true
	}
	switch x := v.(type) {
	case *types.Block:
		if code != msgProposal {
			break
		}
		second, err := c.secondBlock(x)
		if err != nil {
			break
		}
		extra, _ := types.ExtractJolteonExtra(x.Header())
		if err := c.be.StoreBlock(second); err != nil {
			c.logger.Error("Jolteon: fault, the second block does not pass", "err", err)
			break
		}
		c.faults.sibling[extra.Round] = second.Hash()
		c.logger.Error("Jolteon: fault, second proposal", "round", extra.Round, "first", x.Hash(), "second", second.Hash())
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
		c.logger.Error("Jolteon: fault, second vote", "round", x.Round, "second", second)
		_ = c.be.Send(to, encode(msgVote, &voteMsg{Round: x.Round, Hash: second, Sig: sig, Signer: signer}))
	}
	return v, true
}
