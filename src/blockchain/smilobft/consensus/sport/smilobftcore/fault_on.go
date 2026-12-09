//go:build faulty
// +build faulty

// This file turns a node into a byzantine one for the regression tests. It is only
// compiled with "-tags faulty" and must never be part of a release build.

package smilobftcore

import (
	"fmt"
	"math/big"
	"math/rand"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/sport"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// Faulty behaviours, selected with --smilobft.faultymode. The numbering follows
// the one used by the regression test suite.
const (
	FaultyDisabled          uint64 = iota // behave honestly
	FaultyRandom                          // tamper with every message, picking an attack at random
	FaultyNotBroadcast                    // never send consensus messages
	FaultySendWrongMsg                    // send the message under the wrong message code
	FaultyModifySig                       // send the message with a broken signature
	FaultyAlwaysPropose                   // propose also when another node is the speaker
	FaultyAlwaysRoundChange               // answer proposals and votes with a round change
	FaultyBadBlock                        // propose blocks whose body does not match the header
)

var faultyMode = FaultyDisabled

// faults is what a core does wrong.
type faults struct{ mode uint64 }

func newFaults() faults { return faults{mode: faultyMode} }

// SetFaultyMode selects the faulty behaviour. It has to be called before the
// consensus engine is started.
func SetFaultyMode(mode uint64) error {
	if mode > FaultyBadBlock {
		return fmt.Errorf("unsupported faulty mode %d", mode)
	}
	faultyMode = mode
	return nil
}

// injectFault returns the payload to broadcast instead of the honest one, or false
// when nothing has to be sent at all.
func (c *core) injectFault(msg *message, payload []byte) ([]byte, bool) {
	mode := c.faults.mode
	if mode == FaultyRandom {
		// A random attack, never honest behaviour: the tests rely on faulty nodes
		// not contributing to any quorum.
		mode = FaultyNotBroadcast + uint64(rand.Intn(3))
	}
	switch mode {
	case FaultyDisabled, FaultyAlwaysPropose, FaultyAlwaysRoundChange, FaultyBadBlock:
		// these misbehave elsewhere, their messages go out as they are
		return payload, true
	case FaultySendWrongMsg:
		wrong := *msg
		wrong.Code = (msg.Code + 1 + uint64(rand.Intn(3))) % (msgRoundChange + 1)
		data, err := wrong.PayloadNoSig()
		if err == nil {
			wrong.Signature, err = c.backend.Sign(data)
		}
		if err == nil {
			data, err = wrong.Payload()
		}
		if err != nil {
			c.logger.Error("Faulty node failed to build a wrong message", "err", err)
			return nil, false
		}
		c.logger.Warn("Faulty node sends a message with the wrong code", "code", msg.Code, "sent", wrong.Code)
		return data, true
	case FaultyModifySig:
		wrong := *msg
		wrong.Signature = make([]byte, len(msg.Signature))
		rand.Read(wrong.Signature)
		data, err := wrong.Payload()
		if err != nil {
			c.logger.Error("Faulty node failed to build a badly signed message", "err", err)
			return nil, false
		}
		c.logger.Warn("Faulty node sends a message with a broken signature", "code", msg.Code)
		return data, true
	default:
		c.logger.Warn("Faulty node drops a message", "code", msg.Code)
		return nil, false
	}
}

// proposesOutOfTurn lets a node send a proposal although it is not the speaker.
func (c *core) proposesOutOfTurn() bool {
	return c.faults.mode == FaultyAlwaysPropose
}

// answerWithRoundChange asks for a new round instead of handling the message, and
// reports whether it did.
func (c *core) answerWithRoundChange(msg *message) bool {
	if c.faults.mode != FaultyAlwaysRoundChange || msg.Code == msgRoundChange {
		return false
	}
	c.logger.Warn("Faulty node asks for a round change", "code", msg.Code)
	c.sendNextRoundChange()
	return true
}

// proposalToSend returns the block a node puts into its proposal. A bad block has
// one transaction more than its header covers.
func (c *core) proposalToSend(proposal sport.BlockProposal) sport.BlockProposal {
	block, ok := proposal.(*types.Block)
	if c.faults.mode != FaultyBadBlock || !ok {
		return proposal
	}
	c.logger.Warn("Faulty node proposes a block with a bad body", "number", block.Number())
	extra := types.NewTransaction(0, common.Address{}, new(big.Int), 0, new(big.Int), nil)
	txs := append(append([]*types.Transaction{}, block.Transactions()...), extra)
	return block.WithBody(types.Body{Transactions: txs, Uncles: block.Uncles(), Withdrawals: block.Withdrawals()})
}
