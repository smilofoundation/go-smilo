package message

import (
	"math/big"
	"sync"

	"github.com/ethereum/go-ethereum/common"
)

// NewSet makes a set of the votes of one kind (the prevotes or the precommits of a round). Upstream types the
// set with generics; the votes are Msg here and the caller converts the votes it asks for.
func NewSet() *Set {
	return &Set{
		votes:    make(map[common.Hash]map[common.Address]Msg),
		messages: make(map[common.Address]Msg),
	}
}

type Set struct {
	// In some conditions we might receive prevotes or precommit before
	// receiving a proposal, so we must save received message with different proposed block hash.
	votes    map[common.Hash]map[common.Address]Msg // map[proposedBlockHash]map[validatorAddress]vote
	messages map[common.Address]Msg
	sync.RWMutex
}

func (s *Set) Add(vote Msg) {
	s.Lock()
	defer s.Unlock()
	sender := vote.Sender()
	value := vote.Value()
	// Check first if we already received a message from this pal.
	if _, ok := s.messages[sender]; ok {
		// TODO : double signing fault ! Accountability
		return
	}

	if _, ok := s.votes[value]; !ok {
		s.votes[value] = make(map[common.Address]Msg)
	}
	s.votes[value][sender] = vote
	s.messages[sender] = vote
}

func (s *Set) Messages() []Msg {
	s.RLock()
	defer s.RUnlock()
	result := make([]Msg, len(s.messages))
	k := 0
	for _, v := range s.messages {
		result[k] = v
		k++
	}
	return result
}

func (s *Set) PowerFor(h common.Hash) *big.Int {
	s.RLock()
	defer s.RUnlock()
	if votes, ok := s.votes[h]; ok {
		power := new(big.Int)
		for _, v := range votes {
			power.Add(power, v.Power())
		}
		return power
	}
	return new(big.Int)
}

func (s *Set) TotalPower() *big.Int {
	s.RLock()
	defer s.RUnlock()
	power := new(big.Int)
	for _, msg := range s.messages {
		power.Add(power, msg.Power())
	}
	return power
}

func (s *Set) VotesFor(blockHash common.Hash) []Msg {
	s.RLock()
	defer s.RUnlock()
	if _, ok := s.votes[blockHash]; !ok {
		return nil
	}
	messages := make([]Msg, 0, len(s.votes[blockHash]))
	for _, v := range s.votes[blockHash] {
		messages = append(messages, v)
	}
	return messages
}
