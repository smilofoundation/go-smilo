package valvote

import (
	"errors"
	"math/big"
	"reflect"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core/types"
)

var (
	v1, v2, v3, v4 = common.Address{1}, common.Address{2}, common.Address{3}, common.Address{4}
	new1, new2     = common.Address{0xa1}, common.Address{0xa2}
)

func add(a common.Address) *types.ValidatorVote {
	return &types.ValidatorVote{RecipientAddress: a, VoteType: types.QBFTAuthVote}
}

func drop(a common.Address) *types.ValidatorVote {
	return &types.ValidatorVote{RecipientAddress: a, VoteType: types.QBFTDropVote}
}

func set(a ...common.Address) []common.Address { return a }

func TestNext(t *testing.T) {
	start := State{Validators: set(v1, v2, v3, v4)}
	type step struct {
		voter common.Address
		vote  *types.ValidatorVote
	}
	for name, c := range map[string]struct {
		steps []step
		want  []common.Address
		open  int
	}{
		"half is not enough":        {[]step{{v1, add(new1)}, {v2, add(new1)}}, set(v1, v2, v3, v4), 2},
		"more than half adds":       {[]step{{v1, add(new1)}, {v2, add(new1)}, {v3, add(new1)}}, set(v1, v2, v3, v4, new1), 0},
		"one voter counts once":     {[]step{{v1, add(new1)}, {v1, add(new1)}, {v1, add(new1)}}, set(v1, v2, v3, v4), 1},
		"more than half drops":      {[]step{{v1, drop(v2)}, {v3, drop(v2)}, {v4, drop(v2)}}, set(v1, v3, v4), 0},
		"a validator drops itself":  {[]step{{v1, drop(v1)}, {v2, drop(v1)}, {v3, drop(v1)}}, set(v2, v3, v4), 0},
		"a member is not added":     {[]step{{v1, add(v2)}, {v2, add(v2)}, {v3, add(v2)}}, set(v1, v2, v3, v4), 0},
		"a stranger is not dropped": {[]step{{v1, drop(new1)}, {v2, drop(new1)}, {v3, drop(new1)}}, set(v1, v2, v3, v4), 0},
		"a stranger does not vote":  {[]step{{new2, add(new1)}, {new1, add(new1)}, {common.Address{9}, add(new1)}}, set(v1, v2, v3, v4), 0},
		"a later vote takes back":   {[]step{{v1, add(new1)}, {v2, add(new1)}, {v1, drop(new1)}, {v3, add(new1)}}, set(v1, v2, v3, v4), 2},
		"targets are apart":         {[]step{{v1, add(new1)}, {v2, add(new2)}, {v3, add(new1)}, {v4, add(new2)}}, set(v1, v2, v3, v4), 4},
		"no vote changes nothing":   {[]step{{v1, add(new1)}, {v2, nil}}, set(v1, v2, v3, v4), 1},
		// v4 voted for new1 and leaves: its vote leaves with it, so two more are two of three
		"the votes of a validator which leaves go": {[]step{{v4, add(new1)}, {v1, drop(v4)}, {v2, drop(v4)}, {v3, drop(v4)}, {v1, add(new1)}}, set(v1, v2, v3), 1},
		// only the target of the vote is looked at: new1 has two of the three which are left, it passes with the next vote for it
		"an open vote does not pass by itself": {[]step{{v1, add(new1)}, {v2, add(new1)}, {v1, drop(v4)}, {v2, drop(v4)}, {v3, drop(v4)}}, set(v1, v2, v3), 2},
		"and passes with the next vote":        {[]step{{v1, add(new1)}, {v2, add(new1)}, {v1, drop(v4)}, {v2, drop(v4)}, {v3, drop(v4)}, {v1, add(new1)}}, set(v1, v2, v3, new1), 0},
	} {
		s := start
		for _, st := range c.steps {
			s = s.Next(st.voter, st.vote, nil)
		}
		if !reflect.DeepEqual(s.Validators, c.want) || len(s.Votes) != c.open {
			t.Errorf("%s: validators %x with %d open votes, want %x with %d", name, s.Validators, len(s.Votes), c.want, c.open)
		}
	}
	if !reflect.DeepEqual(start.Validators, set(v1, v2, v3, v4)) || start.Votes != nil {
		t.Fatalf("Next changed the state it was given: %x %v", start.Validators, start.Votes)
	}
	// the last validator stays
	alone := State{Validators: set(v1)}.Next(v1, drop(v1), nil)
	if !reflect.DeepEqual(alone.Validators, set(v1)) {
		t.Fatalf("the last validator was dropped: %x", alone.Validators)
	}
}

// testChain is a chain of headers which the tests build with their votes.
type testChain struct {
	headers map[common.Hash]*types.Header
	reads   int
}

func (c *testChain) GetHeader(hash common.Hash, _ uint64) *types.Header {
	c.reads++
	return c.headers[hash]
}

func header(t *testing.T, number uint64, parent *types.Header, coinbase common.Address, vote *types.ValidatorVote, validators []common.Address) *types.Header {
	t.Helper()
	h := &types.Header{Number: new(big.Int).SetUint64(number), Coinbase: coinbase, Difficulty: big.NewInt(1), MixDigest: types.HotStuffDigest}
	if parent != nil {
		h.ParentHash = parent.Hash()
	}
	if err := types.SetQBFTExtra(h, &types.QBFTExtra{Validators: validators, Vote: vote, CommittedSeal: [][]byte{}}); err != nil {
		t.Fatal(err)
	}
	return h
}

// build makes a chain of genesis and one block per vote, made by the validators in turn, as a node would.
func build(t *testing.T, v *Voting, votes ...*types.ValidatorVote) (*testChain, []*types.Header) {
	t.Helper()
	chain := &testChain{headers: map[common.Hash]*types.Header{}}
	genesis := header(t, 0, nil, common.Address{}, nil, set(v1, v2, v3, v4))
	chain.headers[genesis.Hash()] = genesis
	headers := []*types.Header{genesis}
	for i, vote := range votes {
		parent := headers[len(headers)-1]
		number := uint64(i + 1)
		extra, _ := types.ExtractQBFTExtra(parent)
		coinbase := extra.Validators[i%len(extra.Validators)]
		validators := extra.Validators
		if v.Active(number) && !v.Checkpoint(number) {
			state, err := v.At(chain, parent, nil)
			if err != nil {
				t.Fatal(err)
			}
			validators = state.Next(coinbase, vote, nil).Validators
		}
		h := header(t, number, parent, coinbase, vote, validators)
		if err := v.Verify(chain, h, parent, nil); err != nil {
			t.Fatalf("block %d: %v", number, err)
		}
		chain.headers[h.Hash()] = h
		headers = append(headers, h)
	}
	return chain, headers
}

func validatorsAt(t *testing.T, h *types.Header) []common.Address {
	t.Helper()
	extra, err := types.ExtractQBFTExtra(h)
	if err != nil {
		t.Fatal(err)
	}
	return extra.Validators
}

// Three blocks with a vote for the same validator add it in the header of the third; a node which starts now reads the
// same from the headers, also when the headers before are not in its chain yet.
func TestAtReadsTheHeaders(t *testing.T) {
	v := New(big.NewInt(0), 100)
	chain, headers := build(t, v, add(new1), add(new1), add(new1), nil, drop(v1))
	if got := validatorsAt(t, headers[2]); len(got) != 4 {
		t.Fatalf("added after two votes: %x", got)
	}
	if got := validatorsAt(t, headers[3]); !reflect.DeepEqual(got, set(v1, v2, v3, v4, new1)) {
		t.Fatalf("after three votes: %x", got)
	}
	want, err := v.At(chain, headers[5], nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(want.Votes) != 1 {
		t.Fatalf("open votes %v", want.Votes)
	}
	cold, err := New(big.NewInt(0), 100).At(chain, headers[5], nil)
	if err != nil || !reflect.DeepEqual(cold, want) {
		t.Fatalf("a node which starts: %v %+v", err, cold)
	}
	// a batch: nothing but the genesis is in the chain
	batch := &testChain{headers: map[common.Hash]*types.Header{headers[0].Hash(): headers[0]}}
	fromBatch, err := New(big.NewInt(0), 100).At(batch, headers[5], headers[1:5])
	if err != nil || !reflect.DeepEqual(fromBatch, want) {
		t.Fatalf("from a batch: %v %+v", err, fromBatch)
	}
	if batch.reads != 1 {
		t.Fatalf("%d headers read from the chain, one (the genesis) was not in the batch", batch.reads)
	}
	// a header is missing
	if _, err := New(big.NewInt(0), 100).At(batch, headers[5], headers[3:5]); !errors.Is(err, consensus.ErrUnknownAncestor) {
		t.Fatalf("without the headers: %v", err)
	}
	// parents which are not the parents
	if _, err := New(big.NewInt(0), 100).At(chain, headers[5], []*types.Header{headers[1]}); !errors.Is(err, consensus.ErrUnknownAncestor) {
		t.Fatalf("with another header for the parent: %v", err)
	}
}

// The open votes are dropped at the epoch block, which carries none, and the walk stops there.
func TestEpoch(t *testing.T) {
	v := New(big.NewInt(0), 4)
	// blocks 1, 2 vote; 4 is the epoch block; 5, 6 vote again: two votes, not four
	chain, headers := build(t, v, add(new1), add(new1), nil, nil, add(new1), nil)
	state, err := v.At(chain, headers[6], nil)
	if err != nil || len(state.Votes) != 1 || len(state.Validators) != 4 {
		t.Fatalf("after the epoch: %v %+v", err, state)
	}
	cold := &testChain{headers: map[common.Hash]*types.Header{headers[4].Hash(): headers[4], headers[5].Hash(): headers[5]}}
	if _, err := New(big.NewInt(0), 4).At(cold, headers[6], nil); err != nil {
		t.Fatalf("the walk went past the epoch block: %v", err)
	}
	h := header(t, 8, headers[6], v1, add(new1), set(v1, v2, v3, v4))
	if err := v.VerifyVote(h.Number.Uint64(), v1, &types.HeaderValidators{Vote: add(new1)}); !errors.Is(err, ErrEpochVote) {
		t.Fatalf("a vote in an epoch block: %v", err)
	}
}

// Before its block the voting is not there: no vote is taken, and the walk stops at the block before it.
func TestForkBlock(t *testing.T) {
	v := New(big.NewInt(3), 100)
	chain, headers := build(t, v, nil, nil, add(new1), add(new1), add(new1))
	if got := validatorsAt(t, headers[5]); !reflect.DeepEqual(got, set(v1, v2, v3, v4, new1)) {
		t.Fatalf("after three votes from the fork: %x", got)
	}
	cold := &testChain{headers: map[common.Hash]*types.Header{}}
	for _, h := range headers[2:] {
		cold.headers[h.Hash()] = h
	}
	if _, err := New(big.NewInt(3), 100).At(cold, headers[5], nil); err != nil {
		t.Fatalf("the walk went past the fork: %v", err)
	}
	for _, v := range []*Voting{New(nil, 0), New(big.NewInt(3), 0), New(new(big.Int).Lsh(big.NewInt(1), 70), 0)} {
		if err := v.VerifyVote(2, v1, &types.HeaderValidators{Vote: add(new1)}); !errors.Is(err, ErrNotActive) {
			t.Fatalf("before the fork: %v", err)
		}
	}
	if chain == nil {
		t.Fatal("no chain")
	}
}

func TestVerify(t *testing.T) {
	v := New(big.NewInt(0), 100)
	chain, headers := build(t, v, add(new1), add(new1))
	parent := headers[2]
	all := set(v1, v2, v3, v4, new1)
	for name, c := range map[string]struct {
		h    *types.Header
		want error
	}{
		"the third vote, the set changed":  {header(t, 3, parent, v3, add(new1), all), nil},
		"the third vote, the set kept":     {header(t, 3, parent, v3, add(new1), set(v1, v2, v3, v4)), ErrValidators},
		"a set changed without a vote":     {header(t, 3, parent, v3, nil, all), ErrValidators},
		"a set changed with another vote":  {header(t, 3, parent, v3, add(new2), all), ErrValidators},
		"a voter which voted already":      {header(t, 3, parent, v2, add(new1), all), ErrValidators},
		"another order":                    {header(t, 3, parent, v3, add(new1), set(new1, v1, v2, v3, v4)), ErrValidators},
		"an unknown kind of vote":          {header(t, 3, parent, v3, &types.ValidatorVote{RecipientAddress: new1, VoteType: 1}, set(v1, v2, v3, v4)), ErrInvalidVote},
		"a vote about the zero address":    {header(t, 3, parent, v3, add(common.Address{}), set(v1, v2, v3, v4)), ErrInvalidVote},
		"no vote, the validators are kept": {header(t, 3, parent, v3, nil, set(v1, v2, v3, v4)), nil},
	} {
		if err := v.Verify(chain, c.h, parent, nil); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

func TestPrepare(t *testing.T) {
	v := New(big.NewInt(0), 100)
	chain, headers := build(t, v, add(new1), nil)
	head := headers[2]
	check := func(what string, voter common.Address, want *types.ValidatorVote, n int) {
		t.Helper()
		got, err := v.Prepare(chain, head, voter)
		if err != nil || !reflect.DeepEqual(got.Vote, want) || len(got.Validators) != n {
			t.Fatalf("%s: %+v, %v", what, got, err)
		}
	}
	check("nothing proposed", v2, nil, 4)
	if err := v.Propose(new2, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := v.Propose(new1, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := v.Propose(v4, false, nil, nil); err != nil {
		t.Fatal(err)
	}
	check("the lowest address first", v1, drop(v4), 4) // v1 voted for new1 already, v4 comes before new2
	check("then in order", v2, drop(v4), 4)
	v.Discard(v4)
	check("not the one it voted for", v1, add(new2), 4)
	check("another votes for it", v2, add(new1), 4)
	check("a stranger does not vote", new2, nil, 4)
	v.Discard(new2)
	check("nothing left for this voter", v1, nil, 4)
	v.Discard(new1)
	if err := v.Propose(v1, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	check("a member is not added", v2, nil, 4)
	if got := v.Candidates(); !reflect.DeepEqual(got, map[common.Address]bool{v1: true}) {
		t.Fatalf("candidates %v", got)
	}
	if err := v.Propose(common.Address{}, true, nil, nil); !errors.Is(err, ErrInvalidVote) {
		t.Fatalf("the zero address: %v", err)
	}
	if err := New(nil, 0).Propose(new1, true, nil, nil); err == nil {
		t.Fatal("proposed on a chain without voting")
	}
}

func TestEarly(t *testing.T) {
	var e Early
	if got := e.Take(); len(got) != 0 {
		t.Fatalf("%d messages of nothing", len(got))
	}
	p := []byte{0}
	for i := 0; i < maxEarly+3; i++ {
		p[0] = byte(i)
		e.Keep(p) // the caller reuses its buffer
	}
	got := e.Take()
	if len(got) != maxEarly || got[0][0] != 3 || got[maxEarly-1][0] != maxEarly+2 {
		t.Fatalf("%d messages, first %v, last %v", len(got), got[0], got[len(got)-1])
	}
	if got := e.Take(); len(got) != 0 {
		t.Fatalf("taken twice: %d", len(got))
	}
}

// The kept messages are limited in bytes too, and one larger than the limit is not kept.
func TestEarlyBytes(t *testing.T) {
	var e Early
	e.Keep(make([]byte, maxEarlyBytes+1))
	if got := e.Take(); len(got) != 0 {
		t.Fatalf("%d messages above the limit kept", len(got))
	}
	half := make([]byte, maxEarlyBytes/2)
	for i := byte(1); i <= 3; i++ {
		half[0] = i
		e.Keep(half)
	}
	got := e.Take()
	if len(got) != 2 || got[0][0] != 2 || got[1][0] != 3 {
		t.Fatalf("%d messages kept of three halves", len(got))
	}
	e.Keep(half)
	e.Keep(half)
	if got := e.Take(); len(got) != 2 {
		t.Fatalf("after Take the size starts again: %d", len(got))
	}
}

// A vote which came to be a majority because the set shrank is cast again by a supporter, and passes then. A vote which
// would still not pass is not cast twice.
func TestRecastAfterTheSetShrank(t *testing.T) {
	v := New(big.NewInt(0), 100)
	if err := v.Propose(new1, true, nil, nil); err != nil {
		t.Fatal(err)
	}
	s := State{Validators: set(v1, v2, v3, v4)}
	s = s.Next(v1, add(new1), nil).Next(v2, add(new1), nil)
	if vote, _, _ := v.choose(s, v1, false); vote != nil {
		t.Fatalf("cast again while two of four is not enough: %+v", vote)
	}
	for _, voter := range []common.Address{v1, v2, v3} {
		s = s.Next(voter, drop(v4), nil)
	}
	vote, _, _ := v.choose(s, v1, false)
	if !reflect.DeepEqual(vote, add(new1)) {
		t.Fatalf("two of three is a majority, the supporter does not cast again: %+v", vote)
	}
	if got := s.Next(v1, vote, nil).Validators; !reflect.DeepEqual(got, set(v1, v2, v3, new1)) {
		t.Fatalf("validators %x", got)
	}
}

// An open vote to drop an address does not say that it can join.
func TestAdding(t *testing.T) {
	s := State{Validators: set(v1, v2, v3, v4)}.Next(v1, drop(v2), nil).Next(v1, add(new1), nil)
	if s.Adding(v2) || !s.Adding(new1) || s.Adding(new2) {
		t.Fatalf("adding: %v", s.Votes)
	}
}

func TestOpenVotesOfOneValidatorAreLimited(t *testing.T) {
	s := State{Validators: set(v1, v2, v3, v4)}
	s = s.Next(v2, add(new1), nil)
	target := func(i int) common.Address { return common.Address{0xaa, byte(i >> 8), byte(i)} }
	for i := 0; i < maxOpenPerVoter+5; i++ {
		s = s.Next(v1, add(target(i)), nil)
	}
	if len(s.Votes) != maxOpenPerVoter+1 {
		t.Fatalf("%d open votes, want %d of v1 and one of v2", len(s.Votes), maxOpenPerVoter)
	}
	if s.Votes[0].Voter != v2 || s.Adding(target(4)) || !s.Adding(target(5)) {
		t.Fatal("not the oldest votes of that validator went")
	}
	// a vote about an address which has one already replaces it, and drops no other
	s = s.Next(v1, add(target(5)), nil)
	if !s.Adding(target(6)) || len(s.Votes) != maxOpenPerVoter+1 {
		t.Fatalf("%d open votes after a repeat", len(s.Votes))
	}
}

func TestUnkeyed(t *testing.T) {
	v := New(big.NewInt(1), 100)
	if got := v.Unkeyed(set(v1, v2)); got != nil {
		t.Fatalf("a chain without keys: %x", got)
	}
	v.WithKeys(big.NewInt(5), map[common.Address][]byte{v1: {1}}, nil)
	if got := v.Unkeyed(set(v1, v2, v3)); !reflect.DeepEqual(got, set(v2, v3)) {
		t.Fatalf("without a key: %x", got)
	}
}

// A chain which wants at least min validators to stay does not drop below it (the chained engines: four).
func TestNextMinKeepsTheMinimum(t *testing.T) {
	vals := []common.Address{{1}, {2}, {3}, {4}, {5}}
	drop := &types.ValidatorVote{RecipientAddress: vals[4], VoteType: types.QBFTDropVote}
	s := State{Validators: vals}
	for _, v := range vals[:3] {
		s = s.NextMin(v, drop, nil, 4)
	}
	if len(s.Validators) != 4 || s.IsValidator(vals[4]) {
		t.Fatalf("a drop to four did not pass: %v", s.Validators)
	}
	drop = &types.ValidatorVote{RecipientAddress: vals[3], VoteType: types.QBFTDropVote}
	for _, v := range vals[:3] {
		s = s.NextMin(v, drop, nil, 4)
	}
	if len(s.Validators) != 4 {
		t.Fatalf("a drop below four passed: %v", s.Validators)
	}
	// with the minimum of 1 the same votes pass, as they did before
	s = State{Validators: vals[:4]}
	for _, v := range vals[:3] {
		s = s.Next(v, drop, nil)
	}
	if len(s.Validators) != 3 {
		t.Fatalf("Next changed: %v", s.Validators)
	}
}
