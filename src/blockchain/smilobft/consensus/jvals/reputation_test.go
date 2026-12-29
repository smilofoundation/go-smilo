package jvals

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

func raddr(i byte) common.Address { return common.BytesToAddress([]byte{i}) }

// chainOf makes headers 0..len(authors): the header n has the author authors[n-1].
func chainOf(authors []common.Address) (map[common.Hash]*types.Header, []*types.Header) {
	byHash := map[common.Hash]*types.Header{}
	var list []*types.Header
	g := &types.Header{Number: big.NewInt(0), Difficulty: big.NewInt(1)}
	byHash[g.Hash()] = g
	list = append(list, g)
	for i, a := range authors {
		h := &types.Header{Number: big.NewInt(int64(i + 1)), ParentHash: list[i].Hash(), Coinbase: a, Difficulty: big.NewInt(1)}
		byHash[h.Hash()] = h
		list = append(list, h)
	}
	return byHash, list
}

func getter(m map[common.Hash]*types.Header) HeaderOf {
	return func(h common.Hash, n uint64) *types.Header {
		if v, ok := m[h]; ok && v.Number.Uint64() == n {
			return v
		}
		return nil
	}
}

func TestReputationOf(t *testing.T) {
	assert.Nil(t, ReputationOf(nil))
	assert.Nil(t, ReputationOf(&params.LeaderReputation{}))
	r := ReputationOf(&params.LeaderReputation{Window: 12, ActiveWeight: 5, InactiveWeight: 2})
	assert.True(t, r.Enabled())
	assert.Equal(t, uint64(12), r.Window)
	assert.False(t, (&Reputation{}).Enabled())
	assert.False(t, (*Reputation)(nil).Enabled())
}

func TestReputationAnchorNumber(t *testing.T) {
	r := &Reputation{Window: 32} // interval 8
	assert.Equal(t, uint64(8), r.Interval())
	for parent, want := range map[uint64]uint64{0: 0, 1: 0, 7: 0, 8: 8, 9: 8, 15: 8, 16: 16, 100: 96} {
		assert.Equal(t, want, r.AnchorNumber(parent), "parent %d", parent)
	}
	assert.Equal(t, uint64(2), (&Reputation{Window: 8}).Interval())
}

func TestReputationAuthorsAndWeights(t *testing.T) {
	vals := []common.Address{raddr(1), raddr(2), raddr(3), raddr(4)}
	// validator 4 authors nothing
	var authors []common.Address
	for i := 0; i < 40; i++ {
		authors = append(authors, vals[i%3])
	}
	m, list := chainOf(authors)
	r := &Reputation{Window: 16}
	w, ok := r.Of(list[40], vals, getter(m))
	require.True(t, ok)
	assert.Equal(t, []uint64{10, 10, 10, 1}, w.Weights)
	assert.Equal(t, uint64(31), w.Total)
	// the anchor of the block 40 with interval 4 is 40: the window is the blocks 25..40
	// a validator which authored only before the window is inactive
	m2, list2 := chainOf(append([]common.Address{raddr(4)}, authors...))
	w, ok = r.Of(list2[41], vals, getter(m2))
	require.True(t, ok)
	assert.Equal(t, []uint64{10, 10, 10, 1}, w.Weights, "an author of the block 1 is out of the window of the block 41")
	// near the genesis the window is short
	w, ok = r.Of(list[2], vals, getter(m))
	require.True(t, ok)
	assert.Equal(t, []uint64{1, 1, 1, 1}, w.Weights, "the anchor is the genesis (interval 4, block 2): nobody authored in it")
	// custom weights
	r2 := &Reputation{Window: 16, ActiveWeight: 5, InactiveWeight: 2}
	w, _ = r2.Of(list[40], vals, getter(m))
	assert.Equal(t, []uint64{5, 5, 5, 2}, w.Weights)
	// an author which is not in the list is ignored
	w, _ = r.Of(list[40], vals[:2], getter(m))
	assert.Equal(t, []uint64{10, 10}, w.Weights)
}

func TestReputationMissingHeader(t *testing.T) {
	vals := []common.Address{raddr(1), raddr(2), raddr(3), raddr(4)}
	m, list := chainOf(make([]common.Address, 0))
	_ = m
	var authors []common.Address
	for i := 0; i < 40; i++ {
		authors = append(authors, vals[i%4])
	}
	m, list = chainOf(authors)
	r := &Reputation{Window: 16}
	delete(m, list[30].Hash()) // inside the window
	_, ok := r.Of(list[40], vals, getter(m))
	assert.False(t, ok, "a header of the window is missing: no weights, no verdict")
	m, list = chainOf(authors)
	delete(m, list[38].Hash()) // in the window of the anchor 40
	_, ok = r.Of(list[40], vals, getter(m))
	assert.False(t, ok)
	m, list = chainOf(authors)
	delete(m, list[20].Hash()) // before the window (25..40): not read
	_, ok = r.Of(list[40], vals, getter(m))
	assert.True(t, ok, "a header before the window is not needed")
	// block 42 has the anchor 40: a missing header between 40 and 42 is a header of the walk to the anchor
	m, list = chainOf(append(authors, vals[0], vals[1]))
	delete(m, list[41].Hash())
	_, ok = r.Of(list[42], vals, getter(m))
	assert.False(t, ok)
}

// weightsOf makes weights and their schedule from the numbers.
func weightsOf(ws ...uint64) *Weights {
	w := &Weights{Weights: ws}
	for _, x := range ws {
		w.Total += x
	}
	w.Schedule = schedule(w.Weights, w.Total)
	return w
}

func TestScheduleHasAsManyPlacesAsTheWeight(t *testing.T) {
	for _, ws := range [][]uint64{{10, 10, 10, 1}, {1, 1, 1, 1}, {5, 2, 2, 2, 7}, {10, 1, 1, 1, 1, 1, 10}, {1, 100}, {3}} {
		w := weightsOf(ws...)
		require.Len(t, w.Schedule, int(w.Total), "%v", ws)
		counts := make([]uint64, len(ws))
		for _, i := range w.Schedule {
			counts[i]++
		}
		assert.Equal(t, ws, counts, "a validator has as many places in the cycle as its weight")
		for slot := uint64(0); slot < 3*w.Total; slot++ {
			assert.Equal(t, int(w.Schedule[slot%w.Total]), w.Pick(slot), "the cycle repeats")
		}
	}
	assert.Equal(t, -1, (&Weights{}).Pick(3))
	assert.Equal(t, -1, weightsOf().Pick(3))
	assert.Equal(t, 0, weightsOf(1).Pick(12345))
}

// With equal weights the schedule is the rotation, in the order of the list.
func TestScheduleOfEqualWeightsIsTheRotation(t *testing.T) {
	for _, n := range []int{2, 3, 4, 7, 10} {
		for _, wt := range []uint64{1, 10, 100} {
			ws := make([]uint64, n)
			for i := range ws {
				ws[i] = wt
			}
			w := weightsOf(ws...)
			for slot := uint64(0); slot < uint64(3*n); slot++ {
				require.Equal(t, int(slot%uint64(n)), w.Pick(slot), "n %d weight %d slot %d", n, wt, slot)
			}
		}
	}
}

// A validator which is down has one place in the cycle, so it never leads two rounds in a row: for any list of 4 to 40 validators and
// wherever in the list it stands. (With several down, two of them can be next to each other in the schedule, as in the rotation when they
// are next to each other in the list: nothing is claimed for that.)
func TestScheduleDoesNotRepeatTheValidatorWhichIsDown(t *testing.T) {
	for n := 4; n <= 40; n++ {
		for down := 1; down <= 1; down++ {
			ws := make([]uint64, n)
			for i := range ws {
				ws[i] = 10
				if i < down {
					ws[i] = 1
				}
			}
			// the down validators at the start of the list, the end and spread: the schedule is a function of the order
			for _, rot := range []int{0, n / 2, n - down} {
				rotated := make([]uint64, n)
				for i := range ws {
					rotated[(i+rot)%n] = ws[i]
				}
				w := weightsOf(rotated...)
				for k := range w.Schedule {
					a, b := w.Schedule[k], w.Schedule[(k+1)%len(w.Schedule)]
					if w.Weights[a] == 1 {
						require.NotEqual(t, a, b, "n %d, %d down at %d: the validator which is down leads twice at place %d", n, down, rot, k)
					}
				}
			}
		}
	}
	// and the share of the rounds which they lead is their share of the weights
	w := weightsOf(1, 10, 10, 10)
	led := 0
	for slot := uint64(0); slot < 3100; slot++ {
		if w.Pick(slot) == 0 {
			led++
		}
	}
	assert.Equal(t, 100, led)
}

// A model of the whole function written the long way, against random chains.
func TestReputationAgainstAModel(t *testing.T) {
	vals := []common.Address{raddr(1), raddr(2), raddr(3), raddr(4), raddr(5)}
	seed := uint64(12345)
	next := func() uint64 { seed = seed*6364136223846793005 + 1442695040888963407; return seed >> 33 }
	for trial := 0; trial < 50; trial++ {
		n := int(next()%80) + 1
		var authors []common.Address
		for i := 0; i < n; i++ {
			authors = append(authors, vals[next()%uint64(len(vals))])
		}
		m, list := chainOf(authors)
		r := &Reputation{Window: 8 + next()%30}
		for p := 0; p <= n; p++ {
			anchor := int(r.AnchorNumber(uint64(p)))
			active := map[common.Address]bool{}
			for k := anchor; k > 0 && k > anchor-int(r.Window); k-- {
				active[authors[k-1]] = true
			}
			w, ok := r.Of(list[p], vals, getter(m))
			require.True(t, ok)
			for i, v := range vals {
				want := uint64(params.DefaultInactiveWeight)
				if active[v] {
					want = params.DefaultActiveWeight
				}
				require.Equal(t, want, w.Weights[i], "trial %d block %d validator %d", trial, p, i)
			}
		}
	}
}

// counting wraps a getter and counts the lookups.
func counting(m map[common.Hash]*types.Header, n *int) HeaderOf {
	g := getter(m)
	return func(h common.Hash, num uint64) *types.Header { *n++; return g(h, num) }
}

func TestRepReaderMatchesTheFunctionAndKeepsWhatItFound(t *testing.T) {
	vals := []common.Address{raddr(1), raddr(2), raddr(3), raddr(4)}
	var authors []common.Address
	for i := 0; i < 200; i++ {
		authors = append(authors, vals[i%3]) // the fourth is down
	}
	m, list := chainOf(authors)
	r := Reputation{Window: 16}
	x := NewRepReader(r)
	id := common.Hash{9}
	calls := 0
	get := counting(m, &calls)
	for p := 0; p < 200; p++ {
		want, ok := r.Of(list[p], vals, getter(m))
		require.True(t, ok)
		got, ok := x.WeightsAfter(list[p], id, vals, get)
		require.True(t, ok)
		require.Equal(t, want.Weights, got.Weights, "block %d", p)
	}
	// in a chain which is read in order, each block costs the lookup of its parent at most, and each anchor one walk of the window
	assert.Less(t, calls, 200*2+(200/4+1)*16, "lookups: %d", calls)
	before := calls
	for p := 0; p < 200; p++ {
		_, ok := x.WeightsAfter(list[p], id, vals, get)
		require.True(t, ok)
	}
	assert.Equal(t, before, calls, "the second pass is all from the caches")
	// a leader is one of the list, and the same as the pick of the weights
	l, ok := x.Leader(list[100], id, vals, 77, get)
	require.True(t, ok)
	w, _ := x.WeightsAfter(list[100], id, vals, get)
	assert.Equal(t, vals[w.Pick(77)], l)
	// a missing header: no leader, no panic
	m2, list2 := chainOf(authors)
	delete(m2, list2[30].Hash())
	y := NewRepReader(r)
	_, ok = y.Leader(list2[40], id, vals, 1, getter(m2))
	assert.False(t, ok)
	// another list id at the same anchor: other weights
	w2, ok := x.WeightsAfter(list[100], common.Hash{10}, vals[:3], get)
	require.True(t, ok)
	assert.Equal(t, []uint64{10, 10, 10}, w2.Weights)
}

func TestRepReaderTheDeadValidatorLeadsRarely(t *testing.T) {
	vals := []common.Address{raddr(1), raddr(2), raddr(3), raddr(4)}
	var authors []common.Address
	for i := 0; i < 100; i++ {
		authors = append(authors, vals[i%3])
	}
	m, list := chainOf(authors)
	x := NewRepReader(Reputation{Window: 16})
	led, run, longest := 0, 0, 0
	const rounds = 3100
	for r := uint64(0); r < rounds; r++ {
		l, ok := x.Leader(list[100], common.Hash{2}, vals, r, getter(m))
		require.True(t, ok)
		if l == vals[3] {
			led++
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	assert.Equal(t, rounds/31, led, "one round in 31, not one in four")
	assert.Equal(t, 1, longest, "never two in a row")
}

// The schedule is consensus: every node must make the same one, so it is pinned. {5,1,1} is the example of the smooth weighted round
// robin of nginx (a a b a c a a); the others were written down from this implementation after the reading above.
func TestScheduleVectors(t *testing.T) {
	for _, c := range []struct {
		weights []uint64
		want    []uint16
	}{
		{[]uint64{5, 1, 1}, []uint16{0, 0, 1, 0, 2, 0, 0}},
		{[]uint64{1, 1, 1, 1}, []uint16{0, 1, 2, 3}},
		{[]uint64{10, 10, 10, 1}, []uint16{0, 1, 2, 0, 1, 2, 0, 1, 2, 3, 0, 1, 2, 0, 1, 2, 0, 1, 2, 0, 1, 2, 0, 1, 2, 0, 1, 2, 0, 1, 2}},
		{[]uint64{3, 2}, []uint16{0, 1, 0, 1, 0}},
		{[]uint64{2, 3}, []uint16{1, 0, 1, 0, 1}},
		{[]uint64{1, 3}, []uint16{1, 0, 1, 1}},
	} {
		assert.Equal(t, c.want, weightsOf(c.weights...).Schedule, "%v", c.weights)
	}
}

// A tree of blocks with forks: the reader which keeps what it found gives, for every block and every list, what the function without
// caches gives (every cache is keyed by hash, so a fork needs no flush). The authors differ on the branches, so a result of one branch used
// for another would show.
func TestRepReaderOnATreeWithForks(t *testing.T) {
	vals := []common.Address{raddr(1), raddr(2), raddr(3), raddr(4), raddr(5)}
	seed := uint64(99)
	next := func(n int) int { seed = seed*6364136223846793005 + 1442695040888963407; return int(seed>>33) % n }
	for _, window := range []uint64{8, 12, 33} {
		r := Reputation{Window: window}
		g := &types.Header{Number: big.NewInt(0), Difficulty: big.NewInt(1)}
		byHash := map[common.Hash]*types.Header{g.Hash(): g}
		all := []*types.Header{g}
		for len(all) < 1500 {
			parent := all[len(all)-1-next(min(len(all), 6))] // the tip or one of the last blocks: forks of a few blocks
			h := &types.Header{Number: new(big.Int).Add(parent.Number, big.NewInt(1)), ParentHash: parent.Hash(), Coinbase: vals[next(len(vals))], Difficulty: big.NewInt(1), Time: uint64(len(all))}
			byHash[h.Hash()] = h
			all = append(all, h)
		}
		x := NewRepReader(r)
		lists := [][]common.Address{vals, vals[:4], {vals[4], vals[0], vals[2]}}
		for q := 0; q < 6000; q++ {
			p := all[next(len(all))]
			li := next(len(lists))
			id := common.Hash{byte(li + 1)}
			slot := uint64(next(500))
			want, ok := r.Of(p, lists[li], getter(byHash))
			require.True(t, ok)
			got, ok := x.WeightsAfter(p, id, lists[li], getter(byHash))
			require.True(t, ok)
			require.Equal(t, want.Schedule, got.Schedule, "window %d block %d list %d", window, p.Number, li)
			leader, ok := x.Leader(p, id, lists[li], slot, getter(byHash))
			require.True(t, ok)
			require.Equal(t, lists[li][want.Pick(slot)], leader)
		}
	}
}
