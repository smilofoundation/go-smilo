package staking

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

func partParams() *Params {
	p := *slashParams // term length 100, unbonding 100
	p.RewardShareBps, p.SilentBps, p.MinSample = 2500, 500, 4
	return &p
}

func sealsOf(n int) []common.Address {
	out := make([]common.Address, n)
	for i := range out {
		out[i] = common.Address{0x50, byte(i + 1)}
	}
	return out
}

// Blocks are measured one by one; a key absent in a block gets a pending miss; the fold at the end of the epoch adds the pending misses
// and the measured blocks to each seat and keeps the number of active keys of the term.
func TestParticipationIsMeasuredAndFoldedAtTheEndOfTheEpoch(t *testing.T) {
	db, p, seals := newMem(), partParams(), sealsOf(4)
	absent := func(who int) func(int) bool { return func(i int) bool { return i != who } }

	// 10 blocks of the epoch: the key 3 is absent in 6, the others always there
	for h := uint64(1); h <= 10; h++ {
		if h <= 6 {
			Measure(db, p, h, seals, absent(3))
		} else {
			Measure(db, p, h, seals, func(int) bool { return true })
		}
	}
	require.Equal(t, uint64(10), Measured(db))
	m, s, pend := Participation(db, seals[3])
	require.Equal(t, [3]uint64{0, 0, 6}, [3]uint64{m, s, pend}, "pending until the fold")
	require.Equal(t, uint64(0), Eligible(db, 0))

	FoldEpoch(db, p, 10, seals)
	m, s, pend = Participation(db, seals[3])
	require.Equal(t, [3]uint64{6, 10, 0}, [3]uint64{m, s, pend})
	m, s, _ = Participation(db, seals[0])
	require.Equal(t, [2]uint64{0, 10}, [2]uint64{m, s})
	require.Equal(t, uint64(0), Measured(db))
	// the key 3 missed 6 of 10 (more than half): silent; the three others are active
	j, silent := p.Verdict(6, 10)
	require.True(t, j && silent)
	require.Equal(t, uint64(3), Eligible(db, 0))
}

func TestParticipationVerdictEdges(t *testing.T) {
	p := partParams() // min sample 4
	for _, c := range []struct {
		missed, seated uint64
		judged, silent bool
	}{
		{0, 3, false, false},   // too few blocks: no verdict
		{3, 3, false, false},   // all missed, still no verdict
		{0, 4, true, false},    // at the minimum
		{2, 4, true, false},    // exactly half: not silent (more than half is)
		{3, 4, true, true},     // more than half
		{50, 100, true, false}, // exactly half
		{51, 100, true, true},
	} {
		j, s := p.Verdict(c.missed, c.seated)
		require.Equal(t, c.judged, j, "%+v", c)
		require.Equal(t, c.silent, s, "%+v", c)
	}
	p.MinSample = 0 // the default is one block
	j, _ := p.Verdict(0, 1)
	require.True(t, j)
	j, _ = p.Verdict(0, 0)
	require.False(t, j)
}

// A block is measured once: a second call for the same block, or for an older one, changes nothing.
func TestMeasureOncePerBlock(t *testing.T) {
	db, p, seals := newMem(), partParams(), sealsOf(4)
	none := func(int) bool { return false }
	Measure(db, p, 5, seals, none)
	Measure(db, p, 5, seals, none)
	Measure(db, p, 4, seals, none)
	require.Equal(t, uint64(1), Measured(db))
	_, _, pend := Participation(db, seals[0])
	require.Equal(t, uint64(1), pend)
}

// Nothing is written when the chain has no rewards and no penalty (the state of a chain which does not use them is unchanged).
func TestParticipationOffWritesNothing(t *testing.T) {
	db, seals := newMem(), sealsOf(4)
	p := *slashParams
	require.False(t, p.MeasureOn())
	Measure(db, &p, 1, seals, func(int) bool { return false })
	FoldEpoch(db, &p, 1, seals)
	require.Equal(t, uint64(0), Measured(db))
	_, _, pend := Participation(db, seals[0])
	require.Equal(t, uint64(0), pend)
	// nor without terms
	q := partParams()
	q.TermLength = 0
	require.False(t, q.MeasureOn())
}

// A seat is counted only for the epochs it was in the committee, so a key of a drawn committee which sat one epoch of three is judged on
// that epoch alone; the active count follows a key which becomes silent and a key which becomes active again.
func TestFoldTracksTheActiveKeysAcrossEpochs(t *testing.T) {
	db, p, seals := newMem(), partParams(), sealsOf(5)
	epoch := func(from uint64, committee []common.Address, absent common.Address, nAbsent int) {
		for h := from; h < from+10; h++ {
			miss := int(h-from) < nAbsent
			Measure(db, p, h, committee, func(i int) bool { return !(miss && committee[i] == absent) })
		}
		FoldEpoch(db, p, from+9, committee)
	}
	epoch(1, seals[:4], seals[0], 0) // epoch 1: seats 0..3, all there
	require.Equal(t, uint64(4), Eligible(db, 0))
	epoch(11, seals[1:], seals[1], 10) // epoch 2: seats 1..4, the key 1 absent in all 10: it has missed 10 of 20: not silent yet (half)
	require.Equal(t, uint64(5), Eligible(db, 0), "key 4 joined, key 1 still active")
	epoch(21, seals[1:], seals[1], 10) // epoch 3: missed 20 of 30: silent
	require.Equal(t, uint64(4), Eligible(db, 0))
	m, s, _ := Participation(db, seals[0])
	require.Equal(t, [2]uint64{0, 10}, [2]uint64{m, s}, "the key 0 sat the first epoch only")
	epoch(31, seals[1:], seals[2], 0) // epoch 4, all there: the key 1 has missed 20 of 40: back to half, active
	require.Equal(t, uint64(5), Eligible(db, 0))
}

// A recovery fork drops what the epoch measured before it: the count and the pending misses of the committee which is gone. The block last
// measured stays (a block is measured once), the folded counts of earlier epochs stay, and the next epoch counts its own blocks only.
func TestDiscardMeasurementAtAFork(t *testing.T) {
	db, p, seals := newMem(), partParams(), sealsOf(4)
	absent3 := func(i int) bool { return i != 3 }
	for h := uint64(1); h <= 10; h++ {
		Measure(db, p, h, seals, absent3)
	}
	FoldEpoch(db, p, 10, seals) // the first epoch: key 3 missed 10 of 10
	for h := uint64(11); h <= 14; h++ {
		Measure(db, p, h, seals, absent3)
	}
	require.Equal(t, uint64(4), Measured(db))
	_, _, pend := Participation(db, seals[3])
	require.Equal(t, uint64(4), pend)

	DiscardMeasurement(db, p, seals)
	require.Equal(t, uint64(0), Measured(db))
	m, s, pend := Participation(db, seals[3])
	require.Equal(t, [3]uint64{10, 10, 0}, [3]uint64{m, s, pend}, "the folded counts stay, the pending misses go")
	Measure(db, p, 14, seals, absent3) // the block last measured is not measured again
	require.Equal(t, uint64(0), Measured(db))
	// nothing measured: the fold of the epoch changes nothing, and a chain which does not measure writes nothing
	FoldEpoch(db, p, 20, seals)
	m, s, _ = Participation(db, seals[3])
	require.Equal(t, [2]uint64{10, 10}, [2]uint64{m, s})
	off := *p
	off.RewardShareBps, off.SilentBps = 0, 0
	DiscardMeasurement(db, &off, seals)
}
