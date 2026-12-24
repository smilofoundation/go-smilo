// Package valvote changes the validators of a chain by the votes in its headers, for the engines which keep their
// validators in the header extra (consensus/hotstuff, consensus/qbft).
//
// The header of block N names the validators of block N+1: the ones of its parent, changed by the vote of N. The voter is
// the coinbase. The open votes are not stored: they are read from the headers since the last checkpoint.
//
// With BLS certificates (WithKeys) each validator has a key. A vote to add a validator carries its key, and a checkpoint
// block carries the keys of the validators it names. The checkpoints are the epoch blocks and the first block with keys.
package valvote

import (
	"bytes"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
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
	ErrKeys        = errors.New("inconsistent BLS keys of the validators")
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
	Key    string         `json:"key,omitempty"` // of a vote to add, in hex
}

// State is the validators and the open votes after a block. It is not changed once it is made.
type State struct {
	Validators []common.Address `json:"validators"`
	Keys       []hexutil.Bytes  `json:"keys,omitempty"` // of Validators, from the first block with keys on
	Votes      []Cast           `json:"votes"`
}

// IsValidator tells whether the address is one of the validators.
func (s State) IsValidator(a common.Address) bool { return slices.Contains(s.Validators, a) }

// hasCast tells whether the voter has an open vote of this kind about the target.
func (s State) hasCast(voter, target common.Address, add bool, key []byte) bool {
	return slices.Contains(s.Votes, Cast{Voter: voter, Target: target, Add: add, Key: castKey(add, key)})
}

// hasKey tells whether one of the validators has the key.
func (s State) hasKey(key []byte) bool {
	return slices.ContainsFunc(s.Keys, func(k hexutil.Bytes) bool { return bytes.Equal(k, key) })
}

func castKey(add bool, key []byte) string {
	if !add || len(key) == 0 {
		return ""
	}
	return hexutil.Encode(key)
}

// changes tells whether a vote to add or to drop the target with this key would change the validators if it passed.
func (s State) changes(target common.Address, add bool, key []byte, min int) bool {
	if add {
		return !s.IsValidator(target) && (s.Keys == nil || len(key) > 0 && !s.hasKey(key))
	}
	return s.IsValidator(target) && len(s.Validators) > min
}

// Changes tells whether a vote to add or to drop the target with this key would change the validators if it passed, with at
// least min validators staying; HasCast tells whether the voter has this vote open. Both are for the engines which choose
// their votes themselves (consensus/jvals).
func (s State) Changes(target common.Address, add bool, key []byte, min int) bool {
	return s.changes(target, add, key, min)
}

// HasCast tells whether the voter has an open vote of this kind about the target.
func (s State) HasCast(voter, target common.Address, add bool, key []byte) bool {
	return s.hasCast(voter, target, add, key)
}

// maxOpenPerVoter is how many open votes one validator has at most; the oldest goes for a new one.
const maxOpenPerVoter = 64

// Next is the state after a block of the voter with this vote (nil: none); key is the key of the validator which a vote to
// add names.
//
// A voter has one open vote about a target. A vote passes with more than half of the current validators, counted for the
// target and the key; only the target of this vote is looked at. A vote which would change nothing counts for nothing (it
// still replaces the open one): to add a validator or a key which is one already, to drop a stranger, or the last one.
func (s State) Next(voter common.Address, vote *types.ValidatorVote, key []byte) State {
	return s.NextMin(voter, vote, key, 1)
}

// NextMin is Next for a chain which wants at least min validators to stay: a drop which would leave fewer counts for
// nothing (min is 1 for QBFT and HotStuff, where only the last validator stays; 4 for the chained engines, which have no
// tolerance of a fault with fewer).
func (s State) NextMin(voter common.Address, vote *types.ValidatorVote, key []byte, min int) State {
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
	if !s.changes(target, add, key, min) {
		return State{Validators: s.Validators, Keys: s.Keys, Votes: votes}
	}
	// a validator has a limited number of open votes, so a Byzantine one cannot make the tally grow without end
	open, oldest := 0, -1
	for i, c := range votes {
		if c.Voter == voter {
			if oldest < 0 {
				oldest = i
			}
			open++
		}
	}
	if open >= maxOpenPerVoter {
		votes = append(votes[:oldest], votes[oldest+1:]...)
	}
	mine := Cast{Voter: voter, Target: target, Add: add, Key: castKey(add, key)}
	votes = append(votes, mine)
	// the open votes about a target are all of one kind: the other kind changes nothing, and is not kept
	count := 0
	for _, c := range votes {
		if c.Target == target && c.Key == mine.Key {
			count++
		}
	}
	if 2*count <= len(s.Validators) {
		return State{Validators: s.Validators, Keys: s.Keys, Votes: votes}
	}
	next := State{Validators: make([]common.Address, 0, len(s.Validators)+1)}
	for i, v := range s.Validators {
		if v != target {
			next.Validators = append(next.Validators, v)
			if s.Keys != nil {
				next.Keys = append(next.Keys, s.Keys[i])
			}
		}
	}
	if add {
		next.Validators = append(next.Validators, target)
		if s.Keys != nil {
			next.Keys = append(next.Keys, bytes.Clone(key))
		}
	}
	for _, c := range votes {
		// the votes about the target are done, and a validator which leaves takes its votes with it
		if c.Target != target && (add || c.Voter != target) {
			next.Votes = append(next.Votes, c)
		}
	}
	return next
}

// Voting is the validator voting of one chain.
type Voting struct {
	block *big.Int // the first block which may carry a vote, nil: never
	epoch uint64

	// with BLS certificates: the first block with keys, the keys of the validators of that block, and the check of the
	// proof which comes with the key of a vote
	keysFrom *big.Int
	firstKey map[common.Address][]byte
	check    func(validator common.Address, key, proof []byte) error

	states *lru.ARCCache // block hash -> State

	mu         sync.Mutex
	candidates map[common.Address]candidate // what this node votes for
}

type candidate struct {
	add        bool
	key, proof []byte
}

// Unkeyed are the validators which have no key in the config of the chain: the first block with keys cannot be made while
// one of the set is in it. Nil on a chain without keys.
func (v *Voting) Unkeyed(validators []common.Address) []common.Address {
	if v.keysFrom == nil {
		return nil
	}
	var out []common.Address
	for _, a := range validators {
		if _, ok := v.firstKey[a]; !ok {
			out = append(out, a)
		}
	}
	return out
}

// Configured is true when the chain config has a block from which on the validators vote.
func (v *Voting) Configured() bool { return v.block != nil }

// New is the voting from the block on (nil: never), with the open votes dropped every epoch blocks (0: DefaultEpoch).
func New(block *big.Int, epoch uint64) *Voting {
	if epoch == 0 {
		epoch = DefaultEpoch
	}
	states, _ := lru.NewARC(statesKept)
	return &Voting{block: block, epoch: epoch, states: states, candidates: make(map[common.Address]candidate)}
}

// WithKeys gives the validators BLS keys from the block on (nil: never): keys are the ones of the validators of that
// block, and check verifies the proof of the key of a vote.
func (v *Voting) WithKeys(from *big.Int, keys map[common.Address][]byte, check func(common.Address, []byte, []byte) error) *Voting {
	v.keysFrom, v.firstKey, v.check = from, keys, check
	return v
}

// HasKeys tells whether the chain has BLS keys from some block on.
func (v *Voting) HasKeys() bool { return v.keysFrom != nil }

// Active tells whether voting is on at the block with this number.
func (v *Voting) Active(number uint64) bool {
	return reached(v.block, number)
}

// Keyed tells whether the validators have BLS keys at the block with this number.
func (v *Voting) Keyed(number uint64) bool {
	return reached(v.keysFrom, number)
}

func reached(block *big.Int, number uint64) bool {
	return block != nil && block.IsUint64() && number >= block.Uint64()
}

// Checkpoint tells whether the block carries no vote and, with keys, the keys of all its validators.
func (v *Voting) Checkpoint(number uint64) bool {
	if number == 0 || !v.Active(number) && !v.Keyed(number) {
		return false
	}
	return number%v.epoch == 0 || v.Keyed(number) && number == v.keysFrom.Uint64()
}

// whole tells whether the header of the block says the whole state after it by itself.
func (v *Voting) whole(number uint64) bool {
	return number == 0 || v.Checkpoint(number) || !v.Active(number) && !v.Keyed(number)
}

// keysOfFirst are the keys of the validators of the first block with keys, from the config.
func (v *Voting) keysOfFirst(validators []common.Address) ([]hexutil.Bytes, error) {
	keys := make([]hexutil.Bytes, len(validators))
	for i, a := range validators {
		key, ok := v.firstKey[a]
		if !ok {
			return nil, fmt.Errorf("%w: no key in bls-keys for the validator %s", ErrKeys, a)
		}
		keys[i] = key
	}
	return keys, nil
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
		if v.whole(number) {
			said, err := types.ReadHeaderValidators(h)
			if err != nil {
				return State{}, err
			}
			state = State{Validators: said.Validators}
			if v.Keyed(number) {
				if len(said.Keys) != len(said.Validators) {
					return State{}, ErrKeys
				}
				for _, k := range said.Keys {
					state.Keys = append(state.Keys, k)
				}
			}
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
		said, err := types.ReadHeaderValidators(pending[i])
		if err != nil {
			return State{}, err
		}
		state = state.Next(pending[i].Coinbase, said.Vote, said.Key)
		v.states.Add(pending[i].Hash(), state)
	}
	return state, nil
}

// Verify checks the vote of the header, the validators it names and their keys. parent is the header before it, and
// parents are the ones before parent which may not be in the chain yet, ascending.
func (v *Voting) Verify(chain HeaderReader, header, parent *types.Header, parents []*types.Header) error {
	number := header.Number.Uint64()
	said, err := types.ReadHeaderValidators(header)
	if err != nil {
		return err
	}
	if err := v.VerifyVote(number, header.Coinbase, said); err != nil {
		return err
	}
	before, err := types.ReadHeaderValidators(parent)
	if err != nil {
		return err
	}
	// without a vote the validators are the ones of the parent
	next := State{Validators: before.Validators}
	carriesKeys := v.Keyed(number) && v.Checkpoint(number)
	first := carriesKeys && number == v.keysFrom.Uint64()
	if said.Vote != nil || carriesKeys && !first {
		state, err := v.At(chain, parent, parents)
		if err != nil {
			return err
		}
		next = state.Next(header.Coinbase, said.Vote, said.Key)
	}
	if !slices.Equal(next.Validators, said.Validators) {
		return ErrValidators
	}
	if !carriesKeys {
		if len(said.Keys) != 0 {
			return ErrKeys
		}
		return nil
	}
	if first {
		if next.Keys, err = v.keysOfFirst(next.Validators); err != nil {
			return err
		}
	}
	if !slices.EqualFunc(next.Keys, said.Keys, func(a hexutil.Bytes, b []byte) bool { return bytes.Equal(a, b) }) {
		return ErrKeys
	}
	return nil
}

// VerifyVote checks what can be checked of the vote of a header without the validators before it.
func (v *Voting) VerifyVote(number uint64, voter common.Address, said *types.HeaderValidators) error {
	vote := said.Vote
	switch {
	case vote == nil:
		return nil
	case !v.Active(number) || number == 0:
		return ErrNotActive
	case v.Checkpoint(number):
		return ErrEpochVote
	case vote.RecipientAddress == (common.Address{}):
		return ErrInvalidVote
	case vote.VoteType != types.QBFTAuthVote && vote.VoteType != types.QBFTDropVote:
		return ErrInvalidVote
	}
	if v.Keyed(number) && vote.VoteType == types.QBFTAuthVote {
		if err := v.check(vote.RecipientAddress, said.Key, said.Proof); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidVote, err)
		}
	} else if len(said.Key) != 0 || len(said.Proof) != 0 {
		return ErrInvalidVote
	}
	return nil
}

// Prepare is what the header of the block which coinbase makes after parent says: its vote, the validators it names, and
// their keys when it is a checkpoint of a chain with keys.
func (v *Voting) Prepare(chain HeaderReader, parent *types.Header, coinbase common.Address) (*types.HeaderValidators, error) {
	before, err := types.ReadHeaderValidators(parent)
	if err != nil {
		return nil, err
	}
	number := parent.Number.Uint64() + 1
	out := &types.HeaderValidators{Validators: before.Validators}
	if v.Keyed(number) && v.Checkpoint(number) {
		var keys []hexutil.Bytes
		if number == v.keysFrom.Uint64() {
			if keys, err = v.keysOfFirst(before.Validators); err != nil {
				return nil, err
			}
		} else {
			state, err := v.At(chain, parent, nil)
			if err != nil {
				return nil, err
			}
			keys = state.Keys
		}
		for _, k := range keys {
			out.Keys = append(out.Keys, k)
		}
		return out, nil
	}
	if !v.Active(number) || v.Checkpoint(number) || len(v.Candidates()) == 0 {
		return out, nil
	}
	state, err := v.At(chain, parent, nil)
	if err != nil {
		return nil, err
	}
	out.Vote, out.Key, out.Proof = v.choose(state, coinbase, v.Keyed(number))
	out.Validators = state.Next(coinbase, out.Vote, out.Key).Validators
	return out, nil
}

// choose is the first candidate which would change the validators and which the voter has not voted for yet, or has voted
// for and whose vote would pass if it were cast again: a majority can come to be because the set shrank.
func (v *Voting) choose(state State, voter common.Address, keyed bool) (*types.ValidatorVote, []byte, []byte) {
	if !state.IsValidator(voter) {
		return nil, nil, nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	addresses := make([]common.Address, 0, len(v.candidates))
	for a := range v.candidates {
		addresses = append(addresses, a)
	}
	slices.SortFunc(addresses, func(a, b common.Address) int { return bytes.Compare(a[:], b[:]) })
	for _, a := range addresses {
		c := v.candidates[a]
		key, proof := c.key, c.proof
		if !keyed || !c.add {
			key, proof = nil, nil
		}
		if !state.changes(a, c.add, key, 1) {
			continue
		}
		vote := &types.ValidatorVote{RecipientAddress: a, VoteType: types.QBFTDropVote}
		if c.add {
			vote.VoteType = types.QBFTAuthVote
		}
		if state.hasCast(voter, a, c.add, key) && len(state.Next(voter, vote, key).Validators) == len(state.Validators) {
			continue
		}
		return vote, key, proof
	}
	return nil, nil, nil
}

// Propose makes this node vote to add or to drop the address, in the blocks it makes. key and proof are the BLS key of a
// validator to add, on a chain with BLS certificates.
func (v *Voting) Propose(a common.Address, add bool, key, proof []byte) error {
	if v.block == nil {
		return errors.New("validator voting is not configured for this chain (validator-vote-block)")
	}
	if a == (common.Address{}) {
		return ErrInvalidVote
	}
	if add && (len(key) > 0 || len(proof) > 0) {
		if v.check == nil {
			return errors.New("this chain has no BLS certificates: propose without a key")
		}
		if err := v.check(a, key, proof); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidVote, err)
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.candidates[a] = candidate{add: add, key: bytes.Clone(key), proof: bytes.Clone(proof)}
	return nil
}

// Discard stops the votes of this node about the address. The vote which is in a block stays.
func (v *Voting) Discard(a common.Address) {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.candidates, a)
}

// Candidates is what this node votes for: true to add, false to drop.
func (v *Voting) Candidates() map[common.Address]bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	out := make(map[common.Address]bool, len(v.candidates))
	for a, c := range v.candidates {
		out[a] = c.add
	}
	return out
}

// KeysFor are the validators which sign the block after parent and their keys, in the order of the header of parent: the
// order of the bits of a certificate. Both nil for a block before the first one with keys.
func (v *Voting) KeysFor(chain HeaderReader, parent *types.Header, parents []*types.Header) ([]common.Address, [][]byte, error) {
	number := parent.Number.Uint64() + 1
	if !v.Keyed(number) {
		return nil, nil, nil
	}
	said, err := types.ReadHeaderValidators(parent)
	if err != nil {
		return nil, nil, err
	}
	var keys []hexutil.Bytes
	if number == v.keysFrom.Uint64() {
		if keys, err = v.keysOfFirst(said.Validators); err != nil {
			return nil, nil, err
		}
	} else {
		state, err := v.At(chain, parent, parents)
		if err != nil {
			return nil, nil, err
		}
		keys = state.Keys
	}
	out := make([][]byte, len(keys))
	for i, k := range keys {
		out[i] = k
	}
	return said.Validators, out, nil
}
