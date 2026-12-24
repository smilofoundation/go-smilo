package jvals

import (
	"math/big"
	"math/rand"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

type chain struct {
	byHash map[common.Hash]*types.Header
	tip    *types.Header
	sets   *Sets
	t      *testing.T
	nonce  uint64
}

func (c *chain) GetHeader(h common.Hash, n uint64) *types.Header {
	x := c.byHash[h]
	if x == nil || x.Number.Uint64() != n {
		return nil
	}
	return x
}

func addr(i int) common.Address { return common.Address{byte(i)} }

func addrs(n int) []common.Address {
	out := make([]common.Address, n)
	for i := range out {
		out[i] = addr(i + 1)
	}
	return out
}

func newChain(t *testing.T, cfg Config) *chain {
	g := &types.Header{Number: big.NewInt(0), Difficulty: big.NewInt(1)}
	c := &chain{byHash: map[common.Hash]*types.Header{}, sets: New(cfg), t: t}
	c.byHash[g.Hash()] = g
	c.tip = g
	return c
}

// next makes a header after the tip, with the round, the proposer, and the vote or checkpoint the engine would put in it.
func (c *chain) next(round uint64, proposer common.Address, vote *types.ValidatorVote) *types.Header {
	st, err := c.sets.At(c, c.tip, nil)
	require.NoError(c.t, err)
	v, key, proof, cp := c.sets.Prepare(st, round, proposer)
	if vote != nil {
		v, key, proof = vote, nil, nil
	}
	c.nonce++
	h := &types.Header{Number: new(big.Int).Add(c.tip.Number, big.NewInt(1)), ParentHash: c.tip.Hash(), Coinbase: proposer,
		Difficulty: big.NewInt(1), Time: c.nonce}
	e := &types.JolteonExtra{Round: round, Seal: []byte{1}, Vote: v, Key: key, Proof: proof, Checkpoint: cp}
	require.NoError(c.t, types.SetJolteonExtra(h, e))
	got, err := types.CanonicalJolteonExtra(h)
	require.NoError(c.t, err)
	require.NoError(c.t, c.sets.Verify(h, got, st), "number %d", h.Number)
	c.byHash[h.Hash()] = h
	c.tip = h
	return h
}

func (c *chain) state() *State {
	st, err := c.sets.At(c, c.tip, nil)
	require.NoError(c.t, err)
	return st
}

func vote(a common.Address, add bool) *types.ValidatorVote {
	t := types.QBFTDropVote
	if add {
		t = types.QBFTAuthVote
	}
	return &types.ValidatorVote{RecipientAddress: a, VoteType: t}
}

func TestCheckpointsAndActivation(t *testing.T) {
	s := New(Config{Genesis: List{Addrs: addrs(4)}, Block: 5, Epoch: 8, Depth: 2})
	require.False(t, s.Checkpoint(0))
	require.False(t, s.Checkpoint(4))
	require.True(t, s.Checkpoint(8), "the first checkpoint is the first multiple of the epoch at or after the vote block")
	require.True(t, s.Checkpoint(16))
	require.False(t, s.Checkpoint(9))
	require.False(t, s.Active(4))
	require.True(t, s.Active(5))
	s = New(Config{Genesis: List{Addrs: addrs(4)}, Block: 9, Epoch: 8})
	require.False(t, s.Checkpoint(8), "a multiple of the epoch before the vote block is none")
	require.True(t, s.Checkpoint(16))
	require.False(t, New(Config{Genesis: List{Addrs: addrs(4)}}).Configured())
}

// runs blocks with rounds in a row (a commit at every block) with the rotating proposer of the list in effect.
func (c *chain) run(n int, round *uint64) {
	for i := 0; i < n; i++ {
		*round++
		st := c.state()
		eff := c.sets.Preview(st, *round).Eff
		c.next(*round, eff.Addrs[int(*round)%len(eff.Addrs)], nil)
	}
}

func TestVoteThenCheckpointThenCommit(t *testing.T) {
	genesis := addrs(4)
	c := newChain(t, Config{Genesis: List{Addrs: genesis}, Block: 1, Epoch: 8, Depth: 2})
	round := uint64(0)
	// four validators: three votes to add a fifth, from three different proposers, in the first epoch
	c.run(1, &round)
	for _, voter := range genesis[:3] {
		round++
		c.next(round, voter, vote(addr(9), true))
	}
	st := c.state()
	require.NotNil(t, st.Delta, "the third vote passes (more than half of four)")
	require.Equal(t, addr(9), st.Delta.Target)
	require.Equal(t, genesis, st.Eff.Addrs, "nothing changes before the checkpoint")
	// rounds in a row up to the checkpoint (number 8)
	for c.tip.Number.Uint64() < 8 {
		c.run(1, &round)
	}
	st = c.state()
	require.Equal(t, uint64(8), st.Number)
	require.NotNil(t, st.Pend, "the checkpoint made the change, and it is not committed")
	require.Len(t, st.Pend.List.Addrs, 5)
	require.Equal(t, genesis, st.Eff.Addrs)
	require.Len(t, st.Window(), 2, "a window of both lists while the checkpoint is not committed")
	require.Len(t, Union(st.Window()), 5)
	// the checkpoint is committed when two blocks above it have rounds in a row and the QC of the second is in a header
	for st.Pend != nil {
		c.run(1, &round)
		st = c.state()
		require.Less(t, st.Number, uint64(14), "the checkpoint was never committed")
	}
	require.Len(t, st.Eff.Addrs, 5)
	require.GreaterOrEqual(t, st.Committed, uint64(8))
	require.Equal(t, addr(9), st.Eff.Addrs[4])
	require.Len(t, st.Window(), 1)
}

// R1: a checkpoint changes the list only if the one before it is committed in the view of its header.
func TestACheckpointWithTheOneBeforeUncommittedMakesNoChange(t *testing.T) {
	genesis := addrs(4)
	c := newChain(t, Config{Genesis: List{Addrs: genesis}, Block: 1, Epoch: 8, Depth: 2})
	round := uint64(0)
	votes := func() {
		for _, voter := range genesis[:3] {
			round += 2 // gaps in the rounds: nothing is committed
			c.next(round, voter, vote(addr(9), true))
		}
	}
	votes()
	for c.tip.Number.Uint64() < 8 {
		round += 2
		c.next(round, genesis[int(round)%4], nil)
	}
	st := c.state()
	require.NotNil(t, st.Pend, "the first checkpoint changes the list (the genesis is committed)")
	// a second epoch with a vote to drop addr(1): its checkpoint comes while the first is still uncommitted
	for _, voter := range genesis[1:] {
		round += 2
		c.next(round, voter, vote(addr(1), false))
	}
	for c.tip.Number.Uint64() < 16 {
		round += 2
		c.next(round, genesis[int(round)%4], nil)
	}
	st = c.state()
	require.Equal(t, uint64(16), st.Number)
	require.Equal(t, uint64(0), st.Committed, "rounds with gaps commit nothing")
	require.Equal(t, genesis, st.Eff.Addrs)
	require.Len(t, st.Pend.List.Addrs, 5, "the second checkpoint made no change: the list is the pending one")
	require.True(t, st.Pend.List.Has(addr(1)))
	require.Equal(t, uint64(8), st.Pend.At)
}

// The same state whether the headers are folded from the checkpoint or went one by one, and a cold cache finds it again.
func TestFoldFromACheckpointEqualsTheRunningState(t *testing.T) {
	genesis := addrs(5)
	cfg := Config{Genesis: List{Addrs: genesis}, Block: 3, Epoch: 8, Depth: 3}
	c := newChain(t, cfg)
	rnd := rand.New(rand.NewSource(7))
	round := uint64(0)
	var states []*State
	var heads []*types.Header
	for i := 0; i < 70; i++ {
		round += 1 + uint64(rnd.Intn(2))
		var v *types.ValidatorVote
		if nn := c.tip.Number.Uint64() + 1; nn%5 == 0 && c.sets.Active(nn) && !c.sets.Checkpoint(nn) {
			v = vote(addr(20+rnd.Intn(3)), rnd.Intn(2) == 0)
		}
		eff := c.sets.Preview(c.state(), round).Eff
		c.next(round, eff.Addrs[rnd.Intn(len(eff.Addrs))], v)
		states = append(states, c.state())
		heads = append(heads, c.tip)
	}
	cold := New(cfg)
	for i, h := range heads {
		st, err := cold.At(c, h, nil)
		require.NoError(t, err)
		require.Equal(t, states[i].Eff, st.Eff, "block %d", h.Number)
		require.Equal(t, states[i].Pend, st.Pend, "block %d", h.Number)
		require.Equal(t, states[i].Committed, st.Committed, "block %d", h.Number)
		require.Equal(t, states[i].Rounds, st.Rounds)
		require.Equal(t, states[i].Delta, st.Delta, "block %d", h.Number)
	}
	// and from the other end: only the last state, cold
	cold = New(cfg)
	st, err := cold.At(c, heads[len(heads)-1], nil)
	require.NoError(t, err)
	require.Equal(t, states[len(states)-1].Eff, st.Eff)
	require.Equal(t, states[len(states)-1].Pend, st.Pend)
}

// C against the rule of the engines, written another way: the block i is committed when the blocks above it in a row (2 or 3)
// have consecutive rounds and the last of them is certified by the QC which a header up to the parent carries.
func TestCommittedMatchesTheRuleOfTheEngines(t *testing.T) {
	for _, depth := range []int{2, 3} {
		rnd := rand.New(rand.NewSource(int64(depth)))
		for run := 0; run < 50; run++ {
			cfg := Config{Genesis: List{Addrs: addrs(4)}, Block: 1, Epoch: 8, Depth: depth}
			c := newChain(t, cfg)
			var rounds []uint64 // by number, 1-based
			round := uint64(0)
			for i := 0; i < 40; i++ {
				round += 1 + uint64(rnd.Intn(3)/2)
				rounds = append(rounds, round)
				eff := c.sets.Preview(c.state(), round).Eff
				c.next(round, eff.Addrs[int(round)%len(eff.Addrs)], nil)
				// the header of number n carries the QC of n-1; so evidence is for blocks up to n-1
				n := int(c.tip.Number.Uint64())
				want := uint64(0)
				for j := 1; j+depth-1 <= n-1; j++ {
					ok := true
					for k := 0; k < depth-1; k++ {
						if rounds[j-1+k+1] != rounds[j-1+k]+1 {
							ok = false
						}
					}
					if ok {
						want = uint64(j)
					}
				}
				// the chain is certified up to n-1 by the header n; the block j with its depth-1 successors in a row is committed
				require.Equal(t, want, c.state().Committed, "depth %d run %d number %d rounds %v", depth, run, n, rounds)
			}
		}
	}
}

func bigInt(n int) *big.Int { return big.NewInt(int64(n)) }
