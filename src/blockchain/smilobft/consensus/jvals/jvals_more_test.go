package jvals

import (
	"errors"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

func header(t *testing.T, number int, coinbase common.Address, e *types.JolteonExtra) *types.Header {
	h := &types.Header{Number: bigInt(number), Coinbase: coinbase}
	require.NoError(t, types.SetJolteonExtra(h, e))
	return h
}

func TestVerifyRules(t *testing.T) {
	genesis := addrs(4)
	c := newChain(t, Config{Genesis: List{Addrs: genesis}, Block: 2, Epoch: 8, Depth: 2})
	round := uint64(0)
	c.run(1, &round) // number 1: before the vote block
	st := c.state()
	s := c.sets
	ok := func(number int, e *types.JolteonExtra, parent *State) error {
		e.Seal = []byte{1}
		e.Round = 9
		return s.Verify(header(t, number, genesis[0], e), e, parent)
	}
	v := vote(addr(9), true)
	require.NoError(t, ok(2, &types.JolteonExtra{}, st), "a plain header is fine")
	require.NoError(t, ok(2, &types.JolteonExtra{Vote: v}, st))
	// before the vote block no field is allowed
	st0 := s.Genesis()
	isErr(t, ok(1, &types.JolteonExtra{Vote: v}, st0), ErrNotActive)
	// a vote without a recipient, of a wrong kind, a key without a vote, a key where there is no BLS
	isErr(t, ok(2, &types.JolteonExtra{Vote: &types.ValidatorVote{}}, st), ErrInvalidVote)
	isErr(t, ok(2, &types.JolteonExtra{Vote: &types.ValidatorVote{RecipientAddress: addr(9), VoteType: 7}}, st), ErrInvalidVote)
	isErr(t, ok(2, &types.JolteonExtra{Key: []byte{1}}, st), ErrInvalidVote)
	isErr(t, ok(2, &types.JolteonExtra{Vote: v, Key: []byte{1}}, st), ErrInvalidVote)
	// a checkpoint block (8): no vote, and the list the chain says
	for c.tip.Number.Uint64() < 7 {
		c.run(1, &round)
	}
	st = c.state()
	want := s.CheckpointOf(s.step(st, 8, 9, genesis[0], nil, nil))
	require.NoError(t, ok(8, &types.JolteonExtra{Checkpoint: want}, st))
	isErr(t, ok(8, &types.JolteonExtra{}, st), ErrCheckpoint, "a checkpoint without its list")
	isErr(t, ok(8, &types.JolteonExtra{Vote: v, Checkpoint: want}, st), ErrInvalidVote)
	bad := *want
	bad.Validators = append(append([]common.Address{}, want.Validators...), addr(9))
	isErr(t, ok(8, &types.JolteonExtra{Checkpoint: &bad}, st), ErrCheckpoint, "a list which is not the chain's")
	bad = *want
	bad.Committed++
	isErr(t, ok(8, &types.JolteonExtra{Checkpoint: &bad}, st), ErrCheckpoint)
	// and a checkpoint on a block which is not one
	isErr(t, ok(7, &types.JolteonExtra{Checkpoint: want}, st), ErrNoCheckpoint)
}

func TestFirstPassWinsAndTheOthersWait(t *testing.T) {
	genesis := addrs(5)
	c := newChain(t, Config{Genesis: List{Addrs: genesis}, Block: 1, Epoch: 8, Depth: 2})
	round := uint64(0)
	for _, voter := range genesis[:3] { // 3 of 5 is more than half
		round++
		c.next(round, voter, vote(addr(9), true))
	}
	require.NotNil(t, c.state().Delta)
	require.Equal(t, addr(9), c.state().Delta.Target)
	for _, voter := range genesis[:4] { // a second change, passing too
		round++
		c.next(round, voter, vote(addr(1), false))
	}
	st := c.state()
	require.Equal(t, addr(9), st.Delta.Target, "the first pass stays the change of the epoch")
	require.Empty(t, st.Tally.Votes, "the votes after it are not counted")
	for c.tip.Number.Uint64() < 8 {
		round++
		c.next(round, genesis[0], nil)
	}
	st = c.state()
	require.True(t, st.Pend.List.Has(addr(9)))
	require.True(t, st.Pend.List.Has(addr(1)), "the drop did not pass in this epoch")
	require.Nil(t, st.Delta)
}

func TestDropNeverLeavesFewerThanFour(t *testing.T) {
	genesis := addrs(4)
	c := newChain(t, Config{Genesis: List{Addrs: genesis}, Block: 1, Epoch: 8, Depth: 2})
	for i, voter := range genesis[:3] {
		c.next(uint64(i+1), voter, vote(addr(4), false))
	}
	require.Nil(t, c.state().Delta, "dropping one of four passed")
}

func TestPrepareVotesForTheCandidatesOnce(t *testing.T) {
	genesis := addrs(4)
	c := newChain(t, Config{Genesis: List{Addrs: genesis}, Block: 1, Epoch: 8, Depth: 2})
	require.NoError(t, c.sets.Propose(addr(9), true, nil, nil))
	require.Error(t, c.sets.Propose(common.Address{}, true, nil, nil))
	require.Error(t, c.sets.Propose(addr(9), true, []byte{1}, nil), "a key where the chain has no BLS")
	require.Equal(t, map[common.Address]bool{addr(9): true}, c.sets.Candidates())
	// a validator which proposes puts the vote in its block, a stranger does not
	v, _, _, _ := c.sets.Prepare(c.state(), 1, genesis[0])
	require.NotNil(t, v)
	require.Equal(t, addr(9), v.RecipientAddress)
	v, _, _, _ = c.sets.Prepare(c.state(), 1, addr(7))
	require.Nil(t, v, "a stranger has no vote")
	// after its vote is in the chain it does not repeat it
	c.next(1, genesis[0], nil)
	v, _, _, _ = c.sets.Prepare(c.state(), 2, genesis[0])
	require.Nil(t, v)
	c.sets.Discard(addr(9))
	require.Empty(t, c.sets.Candidates())
}

func TestHoldsNeedsAQuorumInEveryList(t *testing.T) {
	a, b := List{Addrs: addrs(4)}, List{Addrs: append(addrs(4), addr(5))} // quorums 3 and 4
	signed := func(n int) func(common.Address) bool {
		return func(x common.Address) bool { return int(x[0]) <= n }
	}
	require.True(t, Holds([]List{a}, signed(3)))
	require.False(t, Holds([]List{a, b}, signed(3)), "3 of 5 is not a quorum of the list of five")
	require.True(t, Holds([]List{a, b}, signed(4)))
	require.Equal(t, addrs(5), Union([]List{a, b}))
}

// The quorums of two lists which are a change apart (neighbours in the committed order) share f+1 members, which is why a window
// joins them; two lists which are siblings (two changes from one base) do not, which is why a pending list never certifies alone.
func TestQuorumOverlapOfNeighboursAndSiblings(t *testing.T) {
	q := types.JolteonQuorum
	f := func(n int) int { return (n - 1) / 3 }
	for base := 4; base <= 400; base++ {
		for _, d := range []int{-1, 1} {
			n2 := base + d
			if n2 < MinValidators {
				continue
			}
			union := base
			if n2 > union {
				union = n2
			}
			need := f(base)
			if f(n2) < need {
				need = f(n2)
			}
			require.GreaterOrEqual(t, q(base)+q(n2)-union, need+1, "base %d change %d", base, d)
		}
	}
	// siblings: base 5, two different drops: two lists of 4 in a union of 5
	require.Less(t, q(4)+q(4)-5, f(4)+1, "the counter-example of the siblings")
}

func TestKeyedListsFollowTheirKeys(t *testing.T) {
	genesis := addrs(4)
	keys := [][]byte{{1}, {2}, {3}, {4}}
	checked := 0
	cfg := Config{Genesis: List{Addrs: genesis, Keys: keys}, Block: 1, Epoch: 8, Depth: 2,
		Check: func(v common.Address, key, proof []byte) error {
			checked++
			if len(key) == 0 || len(proof) == 0 {
				return errors.New("no key")
			}
			return nil
		}}
	c := newChain(t, cfg)
	require.True(t, c.sets.Keyed())
	require.Error(t, c.sets.Propose(addr(9), true, nil, nil))
	require.NoError(t, c.sets.Propose(addr(9), true, []byte{9}, []byte{9}))
	round := uint64(0)
	for _, voter := range genesis[:3] {
		round++
		c.next(round, voter, nil) // Prepare puts the vote and its key in the header
	}
	st := c.state()
	require.NotNil(t, st.Delta)
	require.Equal(t, []byte{9}, st.Delta.Key)
	for c.tip.Number.Uint64() < 8 {
		round++
		c.next(round, genesis[0], nil)
	}
	st = c.state()
	require.Equal(t, [][]byte{{1}, {2}, {3}, {4}, {9}}, st.Pend.List.Keys)
	cp := c.sets.CheckpointOf(st)
	require.Equal(t, [][]byte{{1}, {2}, {3}, {4}, {9}}, cp.Keys)
	require.Equal(t, [][]byte{{1}, {2}, {3}, {4}}, cp.EffectiveKeys)
	require.True(t, checked > 0)
}

// isErr: the vendored testify has no ErrorIs.
func isErr(t *testing.T, err, target error, msg ...interface{}) {
	t.Helper()
	require.True(t, errors.Is(err, target), "got %v, want %v %v", err, target, msg)
}
