// Package valvote changes the validators of a chain by the votes in its headers, for the engines which keep their
// validators in the header extra (consensus/hotstuff, consensus/qbft).
//
// The header of block N names the validators of block N+1: the ones of its parent, changed by the vote of N. The voter is
// the coinbase. The open votes are not stored: they are read from the headers since the last epoch block.
package valvote

import (
	"bytes"
	"errors"
	"math/big"
	"slices"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	lru "github.com/hashicorp/golang-lru"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// DefaultEpoch is the length of an epoch when the chain names none.
const DefaultEpoch = 30000

// statesKept is the number of blocks whose tally is kept in memory.
const statesKept = 4096

var (
	ErrNotActive   = errors.New("validator votes are not active at this block")
	ErrEpochVote   = errors.New("an epoch block carries no validator vote")
	ErrInvalidVote = errors.New("invalid validator vote")
	ErrValidators  = errors.New("inconsistent validator set")
)

// HeaderReader reads the headers of the chain.
type HeaderReader interface {
	GetHeader(hash common.Hash, number uint64) *types.Header
}

// Cast is an open vote: the last one of the voter about the target.
type Cast struct {
	Voter  common.Address `json:"voter"`
	Target common.Address `json:"target"`
	Add    bool           `json:"add"`
}

// State is the validators and the open votes after a block. It is not changed once it is made.
type State struct {
	Validators []common.Address `json:"validators"`
	Votes      []Cast           `json:"votes"`
}

// IsValidator tells whether the address is one of the validators.
func (s State) IsValidator(a common.Address) bool { return slices.Contains(s.Validators, a) }

// hasCast tells whether the voter has an open vote of this kind about the target.
func (s State) hasCast(voter, target common.Address, add bool) bool {
	return slices.Contains(s.Votes, Cast{Voter: voter, Target: target, Add: add})
}

// Next is the state after a block of the voter with this vote (nil: none).
//
// A voter has one open vote about a target. A vote passes with more than half of the current validators; only the target
// of this vote is looked at. A vote to add a validator or to drop a stranger counts for nothing, and the last validator is
// not dropped.
func (s State) Next(voter common.Address, vote *types.ValidatorVote) State {
	if vote == nil || !s.IsValidator(voter) {
		return s
	}
	target, add := vote.RecipientAddress, vote.VoteType == types.QBFTAuthVote
	votes := make([]Cast, 0, len(s.Votes)+1)
	for _, c := range s.Votes {
		if c.Voter != voter || c.Target != target {
			votes = append(votes, c)
		}
	}
	if add == s.IsValidator(target) {
		return State{Validators: s.Validators, Votes: votes}
	}
	votes = append(votes, Cast{Voter: voter, Target: target, Add: add})
	// the open votes about a target are all of one kind: the other kind changes nothing, and is not kept
	count := 0
	for _, c := range votes {
		if c.Target == target {
			count++
		}
	}
	if 2*count <= len(s.Validators) || (!add && len(s.Validators) == 1) {
		return State{Validators: s.Validators, Votes: votes}
	}
	validators := make([]common.Address, 0, len(s.Validators)+1)
	for _, v := range s.Validators {
		if v != target {
			validators = append(validators, v)
		}
	}
	if add {
		validators = append(validators, target)
	}
	left := votes[:0]
	for _, c := range votes {
		// the votes about the target are done, and a validator which leaves takes its votes with it
		if c.Target != target && (add || c.Voter != target) {
			left = append(left, c)
		}
	}
	return State{Validators: validators, Votes: left}
}

// Voting is the validator voting of one chain.
type Voting struct {
	block *big.Int // the first block which may carry a vote, nil: never
	epoch uint64

	states *lru.ARCCache // block hash -> State

	mu         sync.Mutex
	candidates map[common.Address]bool // what this node votes for: true to add, false to drop
}

// New is the voting from the block on (nil: never), with the open votes dropped every epoch blocks (0: DefaultEpoch).
func New(block *big.Int, epoch uint64) *Voting {
	if epoch == 0 {
		epoch = DefaultEpoch
	}
	states, _ := lru.NewARC(statesKept)
	return &Voting{block: block, epoch: epoch, states: states, candidates: make(map[common.Address]bool)}
}

// Active tells whether the block with this number may carry a vote or change the validators.
func (v *Voting) Active(number uint64) bool {
	return v.block != nil && v.block.IsUint64() && number >= v.block.Uint64()
}

// counts tells whether the block has a part in the tally: it is active and not the start of an epoch.
func (v *Voting) counts(number uint64) bool {
	return number > 0 && v.Active(number) && number%v.epoch != 0
}

// At is the state after the header. parents are headers before it, ascending, which may not be in the chain yet.
func (v *Voting) At(chain HeaderReader, header *types.Header, parents []*types.Header) (State, error) {
	var (
		pending []*types.Header
		state   State
		h       = header
	)
	for {
		if s, ok := v.states.Get(h.Hash()); ok {
			state = s.(State)
			break
		}
		number := h.Number.Uint64()
		if !v.counts(number) {
			extra, err := types.ExtractQBFTExtra(h)
			if err != nil {
				return State{}, err
			}
			state = State{Validators: extra.Validators}
			break
		}
		pending = append(pending, h)
		var parent *types.Header
		if n := len(parents); n > 0 {
			parent, parents = parents[n-1], parents[:n-1]
		} else {
			parent = chain.GetHeader(h.ParentHash, number-1)
		}
		if parent == nil || parent.Number.Uint64() != number-1 || parent.Hash() != h.ParentHash {
			return State{}, consensus.ErrUnknownAncestor
		}
		h = parent
	}
	for i := len(pending) - 1; i >= 0; i-- {
		extra, err := types.ExtractQBFTExtra(pending[i])
		if err != nil {
			return State{}, err
		}
		state = state.Next(pending[i].Coinbase, extra.Vote)
		v.states.Add(pending[i].Hash(), state)
	}
	return state, nil
}

// Verify checks the vote of the header and the validators it names. parent is the header before it, and parents are the
// ones before parent which may not be in the chain yet, ascending.
func (v *Voting) Verify(chain HeaderReader, header, parent *types.Header, parents []*types.Header) error {
	number := header.Number.Uint64()
	extra, err := types.ExtractQBFTExtra(header)
	if err != nil {
		return err
	}
	if err := v.VerifyVote(number, extra.Vote); err != nil {
		return err
	}
	parentExtra, err := types.ExtractQBFTExtra(parent)
	if err != nil {
		return err
	}
	validators := parentExtra.Validators
	if extra.Vote != nil {
		state, err := v.At(chain, parent, parents)
		if err != nil {
			return err
		}
		validators = state.Next(header.Coinbase, extra.Vote).Validators
	}
	// without a vote the validators are the ones of the parent
	if !slices.Equal(validators, extra.Validators) {
		return ErrValidators
	}
	return nil
}

// VerifyVote checks what can be checked of a vote with the block number alone.
func (v *Voting) VerifyVote(number uint64, vote *types.ValidatorVote) error {
	switch {
	case vote == nil:
		return nil
	case !v.Active(number) || number == 0:
		return ErrNotActive
	case number%v.epoch == 0:
		return ErrEpochVote
	case vote.RecipientAddress == (common.Address{}):
		return ErrInvalidVote
	case vote.VoteType != types.QBFTAuthVote && vote.VoteType != types.QBFTDropVote:
		return ErrInvalidVote
	}
	return nil
}

// Prepare is the vote of the block which coinbase makes after parent, and the validators its header names.
func (v *Voting) Prepare(chain HeaderReader, parent *types.Header, coinbase common.Address) (*types.ValidatorVote, []common.Address, error) {
	extra, err := types.ExtractQBFTExtra(parent)
	if err != nil {
		return nil, nil, err
	}
	number := parent.Number.Uint64() + 1
	if !v.counts(number) || len(v.Candidates()) == 0 {
		return nil, extra.Validators, nil
	}
	state, err := v.At(chain, parent, nil)
	if err != nil {
		return nil, nil, err
	}
	vote := v.choose(state, coinbase)
	return vote, state.Next(coinbase, vote).Validators, nil
}

// choose is the first candidate which would change the validators and which the voter has not voted for yet.
func (v *Voting) choose(state State, voter common.Address) *types.ValidatorVote {
	if !state.IsValidator(voter) {
		return nil
	}
	candidates := v.Candidates()
	addresses := make([]common.Address, 0, len(candidates))
	for a := range candidates {
		addresses = append(addresses, a)
	}
	slices.SortFunc(addresses, func(a, b common.Address) int { return bytes.Compare(a[:], b[:]) })
	for _, a := range addresses {
		add := candidates[a]
		if add == state.IsValidator(a) || state.hasCast(voter, a, add) || (!add && len(state.Validators) == 1) {
			continue
		}
		vote := &types.ValidatorVote{RecipientAddress: a, VoteType: types.QBFTDropVote}
		if add {
			vote.VoteType = types.QBFTAuthVote
		}
		return vote
	}
	return nil
}

// Propose makes this node vote to add or to drop the address, in the blocks it makes.
func (v *Voting) Propose(a common.Address, add bool) error {
	if v.block == nil {
		return errors.New("validator voting is not configured for this chain (validator-vote-block)")
	}
	if a == (common.Address{}) {
		return ErrInvalidVote
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.candidates[a] = add
	return nil
}

// Discard stops the votes of this node about the address. The vote which is in a block stays.
func (v *Voting) Discard(a common.Address) {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.candidates, a)
}

// Candidates is what this node votes for.
func (v *Voting) Candidates() map[common.Address]bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make(map[common.Address]bool, len(v.candidates))
	for a, add := range v.candidates {
		out[a] = add
	}
	return out
}
