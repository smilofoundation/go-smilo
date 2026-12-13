package staking

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEpochOf(t *testing.T) {
	p := &Params{EpochPeriod: 30}
	for h, want := range map[uint64]uint64{0: 0, 1: 0, 30: 0, 31: 1, 60: 1, 61: 2, 300: 9, 301: 10} {
		require.Equal(t, want, p.EpochOf(h), "block %d", h)
	}
	require.Zero(t, (&Params{}).EpochOf(500))
}

// The seeds: the genesis has the seeds of the epochs 0 and 1, the end of an epoch makes the seed of the epoch two ahead from the one before it,
// once; each seed differs from the others and the chain id changes all of them.
func TestSeedChain(t *testing.T) {
	db := newMem()
	p := &Params{ChainID: big.NewInt(61), EpochPeriod: 30}
	_, ok := SeedOf(db, 0)
	require.False(t, ok)
	InitSeeds(db, p)
	s0, ok0 := SeedOf(db, 0)
	s1, ok1 := SeedOf(db, 1)
	require.True(t, ok0 && ok1)
	require.NotEqual(t, s0, s1)
	_, ok = SeedOf(db, 2)
	require.False(t, ok, "the seed of the epoch 2 is made at the end of the epoch 0")
	AdvanceSeed(db, 0)
	s2, ok := SeedOf(db, 2)
	require.True(t, ok)
	require.Equal(t, FallbackSeed(s1, 0), s2)
	AdvanceSeed(db, 0) // again: nothing changes
	again, _ := SeedOf(db, 2)
	require.Equal(t, s2, again)
	// the seed of an epoch whose predecessor is not there is not made
	AdvanceSeed(db, 7)
	_, ok = SeedOf(db, 9)
	require.False(t, ok)
	// a chain id of its own
	other := newMem()
	InitSeeds(other, &Params{ChainID: big.NewInt(62), EpochPeriod: 30})
	o0, _ := SeedOf(other, 0)
	require.NotEqual(t, s0, o0)
	// the seeds of a sequence are all different
	seen := map[[32]byte]bool{s0: true, s1: true, s2: true}
	for e := uint64(1); e < 30; e++ {
		AdvanceSeed(db, e)
		s, ok := SeedOf(db, e+2)
		require.True(t, ok)
		require.False(t, seen[s])
		seen[s] = true
	}
}
