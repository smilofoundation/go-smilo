// Package jvals changes the validators of a chain of Jolteon or chained HotStuff (consensus/jolteon, consensus/chainedhotstuff)
// by the votes in the block headers.
//
// A block of these engines is certified long before it is committed, and a certified block can be dropped by a later
// timeout certificate, so the validators cannot change with the next block as they do in QBFT (consensus/valvote). The rules:
//
//   - The votes of an epoch (the blocks between two checkpoints) are counted over the list of the last checkpoint. The first
//     vote which passes is the change of the epoch; the others of the epoch wait. A checkpoint is the block whose number is a
//     multiple of the epoch (from the first vote block on). Its header says the new list: the list before, with the change.
//   - A checkpoint makes a change only if the checkpoint before it is committed in the view of its header ("committed" is C
//     below). So a list which has a change is always the only one pending after the last committed checkpoint.
//   - The list in effect at a block (Eff) is the list of the last checkpoint which is committed in the view of that block. A
//     list which is not committed yet is pending (Pend). The certificate of a block must hold in every list of its window:
//     Eff and Pend (see Window). Two chains which share a committed prefix share the list of the last checkpoint which they
//     have in common, and a quorum of the window holds a quorum of it, so the certificates of the two intersect in an honest
//     validator without any arithmetic between different lists.
//   - C of a header is the highest block which the header says is committed: with the QC it carries for its parent P, the
//     parent of P if the rounds of the two are consecutive (Jolteon, depth 2), the grandparent if three rounds are (chained
//     HotStuff, depth 3); else what the parent said. It is a function of the headers of the ancestors only.
package jvals

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	lru "github.com/hashicorp/golang-lru"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/valvote"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// MinValidators is the number of validators which stay: fewer cannot tolerate a fault.
const MinValidators = 4

// DefaultEpoch is the epoch of a chain which names none.
const DefaultEpoch = 30000

// statesKept is the number of states in the cache. A state holds the open votes (at most 64 of each voter), shared with the
// state of the next block when no vote came.
const statesKept = 512

var (
	ErrNotActive    = errors.New("jvals: validator votes are not active at this block")
	ErrInvalidVote  = errors.New("jvals: invalid validator vote")
	ErrCheckpoint   = errors.New("jvals: the checkpoint does not say what the chain says")
	ErrNoCheckpoint = errors.New("jvals: a block which is not a checkpoint carries a checkpoint")
)

// Reader reads the headers of the chain.
type Reader interface {
	GetHeader(hash common.Hash, number uint64) *types.Header
}

// List is a list of validators and, on a chain with BLS certificates, their keys in the same order. A List is not changed
// once it is made.
type List struct {
	Addrs []common.Address
	Keys  [][]byte // nil without BLS certificates
}

// Has tells whether the address is in the list.
func (l List) Has(a common.Address) bool { return slices.Contains(l.Addrs, a) }

// Index is the place of the address in the list, -1 if it is not there.
func (l List) Index(a common.Address) int { return slices.Index(l.Addrs, a) }

// Equal tells whether two lists have the same validators (and keys) in the same order.
func (l List) Equal(o List) bool {
	return slices.Equal(l.Addrs, o.Addrs) && slices.EqualFunc(l.Keys, o.Keys, bytes.Equal) && (l.Keys == nil) == (o.Keys == nil)
}

// Change is the one change of an epoch: a validator to add (with its key, on a chain with BLS certificates) or to drop.
type Change struct {
	Target common.Address
	Add    bool
	Key    []byte
}

// apply is the list with the change.
func (l List) apply(c Change) List {
	out := List{Addrs: make([]common.Address, 0, len(l.Addrs)+1)}
	if l.Keys != nil {
		out.Keys = make([][]byte, 0, len(l.Addrs)+1)
	}
	for i, a := range l.Addrs {
		if a != c.Target {
			out.Addrs = append(out.Addrs, a)
			if l.Keys != nil {
				out.Keys = append(out.Keys, l.Keys[i])
			}
		}
	}
	if c.Add {
		out.Addrs = append(out.Addrs, c.Target)
		if l.Keys != nil {
			out.Keys = append(out.Keys, bytes.Clone(c.Key))
		}
	}
	return out
}

// Pending is the list of a checkpoint which is not committed yet, and the number of the checkpoint which brought it in.
type Pending struct {
	At   uint64
	List List
}

// State is the validators after a block, and what is needed to go on to its children. It is not changed once it is made.
type State struct {
	Number    uint64
	Rounds    [3]uint64 // the round of the block, of its parent, of its grandparent (0 where there is none)
	Committed uint64    // C: the number of the highest block which the chain of this block says is committed
	Eff       List
	Pend      *Pending
	Tally     valvote.State // the list the votes of this epoch are counted over (the last checkpoint's), and the open votes
	Delta     *Change       // the change of this epoch, once a vote passed
}

// Latest is the list of the last checkpoint: the pending one, or else the one in effect.
func (s *State) Latest() List {
	if s.Pend != nil {
		return s.Pend.List
	}
	return s.Eff
}

// Window is the lists whose quorums a certificate of this block needs: the one in effect and, if there is one, the pending list.
func (s *State) Window() []List {
	if s.Pend != nil {
		return []List{s.Eff, s.Pend.List}
	}
	return []List{s.Eff}
}

// Union is the validators of the lists of a window, the first list in its order and then the others' own, in theirs: the index
// space of the signer bitmaps of a certificate.
func Union(window []List) []common.Address {
	var out []common.Address
	for _, l := range window {
		for _, a := range l.Addrs {
			if !slices.Contains(out, a) {
				out = append(out, a)
			}
		}
	}
	return out
}

// Holds tells whether the signers hold a quorum in every list of the window.
func Holds(window []List, signed func(common.Address) bool) bool {
	for _, l := range window {
		n := 0
		for _, a := range l.Addrs {
			if signed(a) {
				n++
			}
		}
		if n < types.JolteonQuorum(len(l.Addrs)) {
			return false
		}
	}
	return true
}

// Config is the setting of one chain.
type Config struct {
	Genesis List   // the validators of the genesis, and their keys (nil without BLS certificates)
	Block   uint64 // the first block which may carry a vote
	Epoch   uint64 // blocks of an epoch (0: DefaultEpoch)
	Depth   int    // 2 for Jolteon, Fast-HotStuff and MonadBFT, 3 for chained HotStuff
	// OwnRound is for an engine whose Round (the one Extract gives) is the round of the QC a header carries for its parent, and not the
	// round of the block (MonadBFT: a block proposed again is certified in a later view than its own). C of a block is then computed
	// with the round of the block itself against the round of its parent: the QC it carries is for the parent, and two QC rounds in a
	// row make the grandparent committed. Depth 2 only. False: the rounds of the parent and the grandparent (Jolteon).
	OwnRound bool
	// Extract reads the vote fields of a header (Round, Vote, Key, Proof, Checkpoint of the extra: the QC, the TC and the seal are not
	// read). Nil: the Jolteon extra, which chained HotStuff has too.
	Extract func(h *types.Header) (*types.JolteonExtra, error)
	// Check verifies the proof of the BLS key of a vote to add (nil without BLS certificates).
	Check func(validator common.Address, key, proof []byte) error
}

// Sets is the validators of one chain.
type Sets struct {
	cfg    Config
	epoch  uint64
	first  uint64 // the first checkpoint
	anchor uint64 // the block whose state is the genesis list again: the one before the first vote block
	states *lru.ARCCache

	mu         sync.Mutex
	candidates map[common.Address]candidate
}

type candidate struct {
	add        bool
	key, proof []byte
}

// New is the validators of a chain with the setting.
func New(cfg Config) *Sets {
	epoch := cfg.Epoch
	if epoch == 0 {
		epoch = DefaultEpoch
	}
	if cfg.Depth != 3 || cfg.OwnRound {
		cfg.Depth = 2
	}
	if cfg.Extract == nil {
		cfg.Extract = types.ExtractJolteonExtra
	}
	block := cfg.Block
	if block == 0 {
		block = 1
	}
	anchor := block - 1
	first := (block + epoch - 1) / epoch * epoch
	states, _ := lru.NewARC(statesKept)
	return &Sets{cfg: cfg, epoch: epoch, first: first, anchor: anchor, states: states, candidates: map[common.Address]candidate{}}
}

// Depth is the number of consecutive rounds which commit a checkpoint: 2, or 3 for chained HotStuff.
func (s *Sets) Depth() int { return s.cfg.Depth }

// Configured tells whether the chain has validator votes.
func (s *Sets) Configured() bool { return s.cfg.Block != 0 }

// Keyed tells whether the validators have BLS keys.
func (s *Sets) Keyed() bool { return s.cfg.Genesis.Keys != nil }

// Active tells whether a block with this number may carry a vote or a checkpoint.
func (s *Sets) Active(number uint64) bool { return s.Configured() && number >= s.cfg.Block }

// Checkpoint tells whether the block with this number is a checkpoint.
func (s *Sets) Checkpoint(number uint64) bool {
	return s.Configured() && number >= s.first && number%s.epoch == 0
}

// GenesisState is the state of a block before the first vote block (and of the genesis).
func (s *Sets) genesisState(number uint64, rounds [3]uint64) *State {
	return &State{Number: number, Rounds: rounds, Eff: s.cfg.Genesis,
		Tally: valvote.State{Validators: s.cfg.Genesis.Addrs, Keys: keysOf(s.cfg.Genesis)}}
}

func keysOf(l List) []hexutil.Bytes {
	if l.Keys == nil {
		return nil
	}
	out := make([]hexutil.Bytes, len(l.Keys))
	for i, k := range l.Keys {
		out[i] = k
	}
	return out
}

func listOf(addrs []common.Address, keys []hexutil.Bytes) List {
	l := List{Addrs: slices.Clone(addrs)}
	if keys != nil {
		l.Keys = make([][]byte, len(keys))
		for i, k := range keys {
			l.Keys[i] = bytes.Clone(k)
		}
	}
	return l
}

// roundOf is the round a header says; the genesis has none.
func (s *Sets) roundOf(h *types.Header) (uint64, error) {
	if h.Number.Sign() == 0 {
		return 0, nil
	}
	e, err := s.cfg.Extract(h)
	if err != nil {
		return 0, err
	}
	return e.Round, nil
}

// rounds of a block, its parent and its grandparent.
func (s *Sets) roundsOf(r Reader, h *types.Header, parents []*types.Header) ([3]uint64, error) {
	var out [3]uint64
	cur := h
	for i := 0; i < 3; i++ {
		round, err := s.roundOf(cur)
		if err != nil {
			return out, err
		}
		out[i] = round
		if cur.Number.Sign() == 0 || i == 2 {
			break
		}
		number := cur.Number.Uint64()
		var parent *types.Header
		if n := len(parents); n > 0 {
			parent, parents = parents[n-1], parents[:n-1]
		} else {
			parent = r.GetHeader(cur.ParentHash, number-1)
		}
		if parent == nil || parent.Number.Uint64() != number-1 || parent.Hash() != cur.ParentHash {
			return out, consensus.ErrUnknownAncestor
		}
		cur = parent
	}
	return out, nil
}

// checkpointFormed tells whether the lists of a checkpoint are well made: the state is built from them as they are said, before they are
// compared with what the chain says (a header of a batch which is not checked yet can be the parent of the next one).
func checkpointFormed(cp *types.JolteonCheckpoint) bool {
	listOK := func(addrs []common.Address, keys []hexutil.Bytes) bool {
		if len(addrs) == 0 || len(keys) != 0 && len(keys) != len(addrs) {
			return false
		}
		seen := make(map[common.Address]struct{}, len(addrs))
		for _, a := range addrs {
			if _, dup := seen[a]; dup {
				return false
			}
			seen[a] = struct{}{}
		}
		return true
	}
	if !listOK(cp.Validators, hexKeys(cp.Keys)) {
		return false
	}
	return cp.PendAt == 0 || listOK(cp.Effective, hexKeys(cp.EffectiveKeys))
}

// anchorState is the state of a block which says it by itself: a checkpoint, or a block before the first one.
func (s *Sets) anchorState(r Reader, h *types.Header, parents []*types.Header) (*State, bool, error) {
	number := h.Number.Uint64()
	switch {
	case s.Checkpoint(number):
		e, err := s.cfg.Extract(h)
		if err != nil {
			return nil, false, err
		}
		cp := e.Checkpoint
		if cp == nil || !checkpointFormed(cp) {
			return nil, false, ErrCheckpoint
		}
		rounds, err := s.roundsOf(r, h, parents)
		if err != nil {
			return nil, false, err
		}
		latest := listOf(cp.Validators, hexKeys(cp.Keys))
		st := &State{Number: number, Rounds: rounds, Committed: cp.Committed, Eff: latest,
			Tally: valvote.State{Validators: latest.Addrs, Keys: keysOf(latest)}}
		if cp.PendAt != 0 {
			st.Eff = listOf(cp.Effective, hexKeys(cp.EffectiveKeys))
			st.Pend = &Pending{At: cp.PendAt, List: latest}
		}
		return st, true, nil
	case number <= s.anchor || !s.Active(number):
		rounds, err := s.roundsOf(r, h, parents)
		if err != nil {
			return nil, false, err
		}
		return s.genesisState(number, rounds), true, nil
	}
	return nil, false, nil
}

func hexKeys(keys [][]byte) []hexutil.Bytes {
	if len(keys) == 0 {
		return nil
	}
	out := make([]hexutil.Bytes, len(keys))
	for i, k := range keys {
		out[i] = k
	}
	return out
}

// At is the state after the header. parents are headers before it, ascending, which may not be in the chain yet. The fold
// goes back to the last checkpoint at most, and a state is kept by the hash of its block.
func (s *Sets) At(r Reader, header *types.Header, parents []*types.Header) (*State, error) {
	var (
		pending []*types.Header
		state   *State
		h       = header
		rest    = parents
	)
	for {
		if v, ok := s.states.Get(h.Hash()); ok {
			state = v.(*State)
			break
		}
		st, ok, err := s.anchorState(r, h, rest)
		if err != nil {
			return nil, err
		}
		if ok {
			state = st
			s.states.Add(h.Hash(), st)
			break
		}
		pending = append(pending, h)
		var parent *types.Header
		if n := len(rest); n > 0 {
			parent, rest = rest[n-1], rest[:n-1]
		} else {
			parent = r.GetHeader(h.ParentHash, h.Number.Uint64()-1)
		}
		if parent == nil || parent.Number.Uint64() != h.Number.Uint64()-1 || parent.Hash() != h.ParentHash {
			return nil, consensus.ErrUnknownAncestor
		}
		h = parent
	}
	for i := len(pending) - 1; i >= 0; i-- {
		e, err := s.cfg.Extract(pending[i])
		if err != nil {
			return nil, err
		}
		next := s.step(state, pending[i].Number.Uint64(), e.Round, pending[i].Coinbase, e.Vote, e.Key)
		s.states.Add(pending[i].Hash(), next)
		state = next
	}
	return state, nil
}

// committedAfter is C of a block whose parent has this state, with the rounds the parent's chain has (with OwnRound: and the round of
// the block, which is the round of the QC it carries for the parent).
func (s *Sets) committedAfter(parent *State, round uint64) uint64 {
	c := parent.Committed
	if s.cfg.OwnRound {
		if p := parent.Number; p >= 2 && round == parent.Rounds[0]+1 && p-1 > c {
			c = p - 1
		}
		return c
	}
	switch s.cfg.Depth {
	case 3:
		if p := parent.Number; p >= 3 && parent.Rounds[0] == parent.Rounds[1]+1 && parent.Rounds[1] == parent.Rounds[2]+1 && p-2 > c {
			c = p - 2
		}
	default:
		if p := parent.Number; p >= 2 && parent.Rounds[0] == parent.Rounds[1]+1 && p-1 > c {
			c = p - 1
		}
	}
	return c
}

// step is the state of the block with this number, round and proposer, with this vote, after the state of its parent.
func (s *Sets) step(parent *State, number, round uint64, proposer common.Address, vote *types.ValidatorVote, key []byte) *State {
	st := &State{Number: number, Rounds: [3]uint64{round, parent.Rounds[0], parent.Rounds[1]}, Committed: s.committedAfter(parent, round),
		Eff: parent.Eff, Pend: parent.Pend, Tally: parent.Tally, Delta: parent.Delta}
	if st.Pend != nil && st.Pend.At <= st.Committed {
		st.Eff, st.Pend = st.Pend.List, nil
	}
	switch {
	case s.Checkpoint(number):
		latest := st.Latest()
		if st.Pend == nil && st.Delta != nil {
			// the checkpoint before is committed in the view of this header: the change of the epoch is made
			latest = latest.apply(*st.Delta)
			st.Pend = &Pending{At: number, List: latest}
		}
		st.Delta = nil
		st.Tally = valvote.State{Validators: latest.Addrs, Keys: keysOf(latest)}
	case vote != nil && s.Active(number) && st.Delta == nil:
		next := st.Tally.NextMin(proposer, vote, key, MinValidators)
		if len(next.Validators) != len(st.Tally.Validators) {
			st.Delta = &Change{Target: vote.RecipientAddress, Add: vote.VoteType == types.QBFTAuthVote, Key: bytes.Clone(key)}
			// the votes of the epoch are done: the rest of it only waits
			st.Tally = valvote.State{Validators: st.Tally.Validators, Keys: st.Tally.Keys}
		} else {
			st.Tally = next
		}
	}
	return st
}

// Preview is the state a child of this block with this round would have if it carried no vote: its list in effect, its window
// and C. The leader of a round, and the quorum of the votes for a block, are those of the child.
func (s *Sets) Preview(parent *State, round uint64) *State {
	return s.step(parent, parent.Number+1, round, common.Address{}, nil, nil)
}

// CheckpointOf is what the header of the checkpoint with this state says.
func (s *Sets) CheckpointOf(st *State) *types.JolteonCheckpoint {
	latest := st.Latest()
	cp := &types.JolteonCheckpoint{Validators: slices.Clone(latest.Addrs), Keys: slices.Clone(latest.Keys), Committed: st.Committed}
	if st.Pend != nil {
		cp.Effective, cp.EffectiveKeys, cp.PendAt = slices.Clone(st.Eff.Addrs), slices.Clone(st.Eff.Keys), st.Pend.At
	}
	return cp
}

func sameCheckpoint(a, b *types.JolteonCheckpoint) bool {
	if a == nil || b == nil {
		return a == b
	}
	return slices.Equal(a.Validators, b.Validators) && slices.EqualFunc(a.Keys, b.Keys, bytes.Equal) && len(a.Keys) == len(b.Keys) &&
		slices.Equal(a.Effective, b.Effective) && slices.EqualFunc(a.EffectiveKeys, b.EffectiveKeys, bytes.Equal) && len(a.EffectiveKeys) == len(b.EffectiveKeys) &&
		a.PendAt == b.PendAt && a.Committed == b.Committed
}

// Verify checks what the header says about validators against the state of its parent: the vote, and the checkpoint.
func (s *Sets) Verify(header *types.Header, extra *types.JolteonExtra, parent *State) error {
	number := header.Number.Uint64()
	if !extra.HasVoteFields() {
		if s.Checkpoint(number) {
			return fmt.Errorf("%w: a checkpoint without its list", ErrCheckpoint)
		}
		return nil
	}
	if !s.Active(number) {
		return ErrNotActive
	}
	if s.Checkpoint(number) {
		if extra.Vote != nil || len(extra.Key) != 0 || len(extra.Proof) != 0 {
			return fmt.Errorf("%w: a checkpoint carries no vote", ErrInvalidVote)
		}
		want := s.CheckpointOf(s.step(parent, number, extra.Round, header.Coinbase, nil, nil))
		if !sameCheckpoint(extra.Checkpoint, want) {
			return ErrCheckpoint
		}
		return nil
	}
	if extra.Checkpoint != nil {
		return ErrNoCheckpoint
	}
	vote := extra.Vote
	switch {
	case vote == nil:
		return ErrInvalidVote // a key or a proof without a vote
	case vote.RecipientAddress == (common.Address{}):
		return ErrInvalidVote
	case vote.VoteType != types.QBFTAuthVote && vote.VoteType != types.QBFTDropVote:
		return ErrInvalidVote
	}
	if s.Keyed() && vote.VoteType == types.QBFTAuthVote {
		if err := s.cfg.Check(vote.RecipientAddress, extra.Key, extra.Proof); err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidVote, err)
		}
	} else if len(extra.Key) != 0 || len(extra.Proof) != 0 {
		return ErrInvalidVote
	}
	return nil
}

// Prepare is what the header of the block this validator makes after the parent says: its vote with the key and the proof of
// a validator to add, or the checkpoint, both nil when there is nothing to say. round is the round of the block.
func (s *Sets) Prepare(parent *State, round uint64, proposer common.Address) (vote *types.ValidatorVote, key, proof []byte, cp *types.JolteonCheckpoint) {
	number := parent.Number + 1
	if !s.Active(number) {
		return nil, nil, nil, nil
	}
	st := s.step(parent, number, round, proposer, nil, nil)
	if s.Checkpoint(number) {
		return nil, nil, nil, s.CheckpointOf(st)
	}
	if st.Delta != nil {
		return nil, nil, nil, nil
	}
	vote, key, proof = s.choose(st.Tally, proposer)
	return vote, key, proof, nil
}

// choose is the first candidate which would change the validators and which the voter has not voted for yet.
func (s *Sets) choose(tally valvote.State, voter common.Address) (*types.ValidatorVote, []byte, []byte) {
	if !tally.IsValidator(voter) {
		return nil, nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	addrs := make([]common.Address, 0, len(s.candidates))
	for a := range s.candidates {
		addrs = append(addrs, a)
	}
	slices.SortFunc(addrs, func(a, b common.Address) int { return bytes.Compare(a[:], b[:]) })
	for _, a := range addrs {
		c := s.candidates[a]
		key, proof := c.key, c.proof
		if !s.Keyed() || !c.add {
			key, proof = nil, nil
		}
		if !tally.Changes(a, c.add, key, MinValidators) {
			continue
		}
		vote := &types.ValidatorVote{RecipientAddress: a, VoteType: types.QBFTDropVote}
		if c.add {
			vote.VoteType = types.QBFTAuthVote
		}
		if tally.HasCast(voter, a, c.add, key) {
			continue
		}
		return vote, key, proof
	}
	return nil, nil, nil
}

// Propose makes this node vote to add or to drop the address in the blocks it makes; key and proof are the BLS key of a
// validator to add on a chain with BLS certificates.
func (s *Sets) Propose(a common.Address, add bool, key, proof []byte) error {
	if !s.Configured() {
		return errors.New("validator voting is not configured for this chain (validator-vote-block)")
	}
	if a == (common.Address{}) {
		return errors.New("the zero address is not a validator")
	}
	if s.Keyed() && add {
		if err := s.cfg.Check(a, key, proof); err != nil {
			return err
		}
	} else if len(key) != 0 || len(proof) != 0 {
		return errors.New("a key is for a vote to add a validator on a chain with BLS certificates only")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.candidates) >= 64 {
		if _, ok := s.candidates[a]; !ok {
			return errors.New("too many open proposals")
		}
	}
	s.candidates[a] = candidate{add: add, key: bytes.Clone(key), proof: bytes.Clone(proof)}
	return nil
}

// Discard stops this node from voting about the address.
func (s *Sets) Discard(a common.Address) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.candidates, a)
}

// Candidates is what this node votes for: true to add, false to drop.
func (s *Sets) Candidates() map[common.Address]bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[common.Address]bool, len(s.candidates))
	for a, c := range s.candidates {
		out[a] = c.add
	}
	return out
}

// Genesis is the state of the genesis block.
func (s *Sets) Genesis() *State { return s.genesisState(0, [3]uint64{}) }
