package core

import (
	"math/big"
	"sync"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
)

// roundState is the state of one round of one height: the accepted proposal and the PREPARE and COMMIT messages of the
// round. What a validator keeps from earlier rounds of the height (the prepared block and its proof) is in the core.
type roundState struct {
	round    *big.Int
	sequence *big.Int
	proposal istanbul.Proposal
	prepares *messageSet
	commits  *messageSet

	// pendingRequest is the block which the miner built for this height. It lives through the rounds of the height.
	pendingRequest *istanbul.Request

	mu *sync.RWMutex
}

func newRoundState(view *istanbul.View, validatorSet istanbul.ValidatorSet, pendingRequest *istanbul.Request) *roundState {
	return &roundState{
		round:          new(big.Int).Set(view.Round),
		sequence:       new(big.Int).Set(view.Sequence),
		prepares:       newMessageSet(validatorSet),
		commits:        newMessageSet(validatorSet),
		pendingRequest: pendingRequest,
		mu:             new(sync.RWMutex),
	}
}

// Subject is what the PREPARE and COMMIT messages of the round are about: the view and the hash of the proposal.
func (s *roundState) Subject() *istanbul.Subject {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.proposal == nil {
		return nil
	}
	return &istanbul.Subject{
		View:   &istanbul.View{Round: new(big.Int).Set(s.round), Sequence: new(big.Int).Set(s.sequence)},
		Digest: s.proposal.Hash(),
	}
}

func (s *roundState) setProposal(p istanbul.Proposal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.proposal = p
}

func (s *roundState) Proposal() istanbul.Proposal {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.proposal
}

func (s *roundState) Round() *big.Int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.round
}

func (s *roundState) Sequence() *big.Int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sequence
}
