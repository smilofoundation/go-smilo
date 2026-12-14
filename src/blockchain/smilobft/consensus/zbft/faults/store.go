// Package faults is the pure rule engine of the accountability of ZBFT: it reads the consensus messages of a height from the message store
// and returns the proofs of the rules of the paper "The latest gossip on BFT consensus" (misbehaviours and accusations), and it builds the
// proof of innocence which answers an accusation. It comes from the fault detector of Autonity (a copy of it in this tree, removed with this change) without what
// couples it to the Autonity contract, to a transaction pool and to a chain: the proofs are the types of consensus/zbft/rules, which has the
// verifiers the chain runs, so that a proof built here is a proof the chain accepts.
//
// The rules which assume one proposer for each round (InvalidProposer) are not in the engine: ZBFT draws a lottery of proposers, any winner
// may propose. Equivocation has its own operation of the chain, so the engine does not make proofs of it, it skips the messages which are
// equivocated, as the original did.
package faults

import (
	"math/big"

	engineCore "go-smilo/src/blockchain/smilobft/consensus/zbft/core"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"

	"github.com/ethereum/go-ethereum/common"
)

// Store is what the engine reads of the message store of the consensus: exactly the methods of *engineCore.MsgStore it calls.
type Store interface {
	// GetMaxRoundSeen is the highest round with a message at the height, -1 if there is none.
	GetMaxRoundSeen(height uint64) int64

	// The messages of every round of the height which the query accepts (nil: all), rounds in ascending order.
	GetProposals(height uint64, query func(*message.Propose) bool) []*message.Propose
	GetPrecommits(height uint64, query func(*message.Precommit) bool) []*message.Precommit

	// The messages of one round which the query accepts (nil: all).
	GetProposalsByRound(height uint64, round int64, query func(*message.Propose) bool) []*message.Propose
	GetPrevotesByRound(height uint64, round int64, query func(*message.Prevote) bool) []*message.Prevote
	GetPrecommitsByRound(height uint64, round int64, query func(*message.Precommit) bool) []*message.Precommit

	// GetPrevotesByRoundAndValue are the prevotes of the round for the value (cmn.NilValue: the nil prevotes).
	GetPrevotesByRoundAndValue(height uint64, round int64, value common.Hash) []*message.Prevote

	// PrevotesPowerFor is the voting power which prevoted the value at the round (every signer counted once).
	PrevotesPowerFor(height uint64, round int64, value common.Hash) *big.Int

	// SearchQuorum are the prevotes of a value other than excludedValue which reach the quorum at the round, nil if no value does.
	SearchQuorum(height uint64, round int64, excludedValue common.Hash, quorum *big.Int) []*message.Prevote
}

var _ Store = (*engineCore.MsgStore)(nil)
