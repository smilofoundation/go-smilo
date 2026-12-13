package staking

import (
	"go-smilo/src/blockchain/smilobft/consensus/zbft/draw"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

var beaconParams = &Params{ChainID: big.NewInt(1337), SeatSize: big.NewInt(1000), UnbondingPeriod: 100, MaxCommitteeSize: 10, TermLength: 100, TermFreeze: 20,
	EpochPeriod: 20, SlashEquivocationBps: 1000, SlashRevealBps: 100, ReporterShareBps: 1000, JailTerms: 2}

// a committee of five stakers with a seat and a term key each
type beaconFixture struct {
	db      *memState
	members []BeaconMember
	secrets []blst.SecretKey
	stakers []actor
}

func newBeaconFixture(t *testing.T) *beaconFixture {
	f := &beaconFixture{db: newMem()}
	InitSeeds(f.db, beaconParams)
	for i := 0; i < 5; i++ {
		a := newActor(t, i)
		require.NoError(t, a.bond(t, f.db, beaconParams, 10))
		in, bk := termKeySecret(t, beaconParams, a.addr)
		require.NoError(t, InitGenesisTermKeys(f.db, beaconParams, a.addr, []TermKeyInput{in}))
		f.members = append(f.members, BeaconMember{Seal: in.Seal, BLS: in.BLS})
		f.secrets = append(f.secrets, bk)
		f.stakers = append(f.stakers, a)
	}
	return f
}

func (f *beaconFixture) reveal(t *testing.T, epoch uint64, i int) []byte {
	seed, ok := SeedOf(f.db, epoch)
	require.True(t, ok)
	in := RevealInput(beaconParams.ChainID, epoch, seed)
	return f.secrets[i].Sign(in[:]).Marshal()
}

func TestRevealWindow(t *testing.T) {
	win := func(period, h uint64, n int) uint64 {
		w, ok := RevealWindow(period, h, n)
		require.True(t, ok)
		return w
	}
	// 20 blocks, 5 members: windows of 4 blocks
	for h, want := range map[uint64]uint64{1: 0, 4: 0, 5: 1, 8: 1, 9: 2, 17: 4, 20: 4, 21: 0, 24: 0, 25: 1, 40: 4} {
		require.Equal(t, want, win(20, h, 5), "block %d", h)
	}
	// the last window takes the rest: 20 blocks, 3 members, windows of 6, the member 2 has 13 to 20
	for h, want := range map[uint64]uint64{1: 0, 6: 0, 7: 1, 12: 1, 13: 2, 20: 2} {
		require.Equal(t, want, win(20, h, 3), "block %d", h)
	}
	// more members than blocks: a window of one block, the index is capped: the members past the length of the epoch have no window
	require.Equal(t, uint64(4), win(5, 5, 100))
	for _, bad := range [][3]uint64{{0, 5, 5}, {20, 0, 5}, {20, 5, 0}} {
		_, ok := RevealWindow(bad[0], bad[1], int(bad[2]))
		require.False(t, ok, "%v", bad)
	}
}

// A committee larger than the epoch: the members past the length of the epoch have no window, so they are not fined for it.
func TestEndEpochSkipsMembersWithoutAWindow(t *testing.T) {
	f := newBeaconFixture(t)
	short := *beaconParams
	short.EpochPeriod = 3 // five members, three blocks: the members 3 and 4 can not reveal
	for i := 0; i < 3; i++ {
		RecordReveal(f.db, 0, uint64(i), f.reveal(t, 0, i))
	}
	EndEpoch(f.db, &short, 0, 3, f.members)
	for i := 0; i < 5; i++ {
		_, rv := Debts(f.db, f.stakers[i].addr)
		require.Zero(t, rv.Sign(), "member %d", i)
		require.Zero(t, Missed(f.db, f.members[i].Seal), "member %d", i)
	}
	// with one of the three missing, it is fined and the others past the window are not
	g := newBeaconFixture(t)
	for _, i := range []int{0, 2} {
		RecordReveal(g.db, 0, uint64(i), g.reveal(t, 0, i))
	}
	EndEpoch(g.db, &short, 0, 3, g.members)
	_, rv := Debts(g.db, g.stakers[1].addr)
	require.Equal(t, int64(100), rv.Int64())
	_, rv = Debts(g.db, g.stakers[4].addr)
	require.Zero(t, rv.Sign())
}

func TestCheckAndRecordReveal(t *testing.T) {
	f := newBeaconFixture(t)
	good := f.reveal(t, 0, 1)
	// the window of the member 1 is the blocks 5 to 8
	require.NoError(t, CheckReveal(f.db, beaconParams, 0, 6, 1, good, f.members))
	requireIs(t, CheckReveal(f.db, beaconParams, 0, 4, 1, good, f.members), ErrRevealWindow)
	requireIs(t, CheckReveal(f.db, beaconParams, 0, 9, 1, good, f.members), ErrRevealWindow)
	requireIs(t, CheckReveal(f.db, beaconParams, 0, 6, 9, good, f.members), ErrRevealIndex)
	requireIs(t, CheckReveal(f.db, beaconParams, 0, 6, 1, f.reveal(t, 0, 2), f.members), ErrRevealSig)
	requireIs(t, CheckReveal(f.db, beaconParams, 0, 6, 1, make([]byte, 96), f.members), ErrRevealSig)
	requireIs(t, CheckReveal(f.db, beaconParams, 0, 6, 1, good[:90], f.members), ErrRevealSig)
	// a reveal for another epoch (another message) does not verify for this one
	requireIs(t, CheckReveal(f.db, beaconParams, 7, 6, 1, good, f.members), ErrRevealSeed)
	// recorded once
	RecordReveal(f.db, 0, 1, good)
	requireIs(t, CheckReveal(f.db, beaconParams, 0, 6, 1, good, f.members), ErrRevealRecorded)
	h, ok := RevealOf(f.db, 0, 1)
	require.True(t, ok)
	require.Equal(t, crypto.Keccak256Hash(good), h)
	_, ok = RevealOf(f.db, 0, 2)
	require.False(t, ok)
}

// The seed of the epoch two ahead is made of the reveals: a member who reveals changes it, the order of the reveals does not matter
// (the index does), and without any reveal it is the fallback.
func TestEndEpochMakesTheSeedAndPunishesTheMisses(t *testing.T) {
	f := newBeaconFixture(t)
	for _, i := range []int{0, 1, 3} { // the members 2 and 4 do not reveal
		RecordReveal(f.db, 0, uint64(i), f.reveal(t, 0, i))
	}
	total := sumCounters(f.db)
	EndEpoch(f.db, beaconParams, 0, 20, f.members)
	seed2, ok := SeedOf(f.db, 2)
	require.True(t, ok)
	s1, _ := SeedOf(f.db, 1)
	require.NotEqual(t, FallbackSeed(s1, 0), seed2, "the reveals are in the seed")

	// the members who missed have a debt of 1% of 10 seats (100 of 10000) and a miss in a row; the ones who revealed have none
	for i, want := range []int64{0, 0, 100, 0, 100} {
		ev, rv := Debts(f.db, f.stakers[i].addr)
		require.Zero(t, ev.Sign())
		require.Equal(t, want, rv.Int64(), "member %d", i)
		require.Equal(t, uint64(want/100), Missed(f.db, f.members[i].Seal))
	}
	require.Equal(t, total, sumCounters(f.db), "a debt below a seat moves no coin")
	// the reveals are pruned: the seed is what is left of them (the state does not grow with the epochs)
	for i := range f.members {
		_, kept := RevealOf(f.db, 0, uint64(i))
		require.False(t, kept, "the reveal of the member %d is still in the state", i)
	}
	// once: the same epoch again changes nothing
	EndEpoch(f.db, beaconParams, 0, 20, f.members)
	_, rv := Debts(f.db, f.stakers[2].addr)
	require.Equal(t, int64(100), rv.Int64())
	again, _ := SeedOf(f.db, 2)
	require.Equal(t, seed2, again)

	// the same reveals in another database give the same seed, one reveal fewer another
	g := newBeaconFixture(t)
	g.members, g.secrets = f.members, f.secrets
	for _, i := range []int{3, 1, 0} {
		RecordReveal(g.db, 0, uint64(i), f.reveal(t, 0, i))
	}
	// the seeds 0 and 1 are the ones of the same chain id: the same
	EndEpoch(g.db, beaconParams, 0, 20, f.members)
	gs, _ := SeedOf(g.db, 2)
	require.Equal(t, seed2, gs)
	h := newBeaconFixture(t)
	for _, i := range []int{3, 1} {
		RecordReveal(h.db, 0, uint64(i), f.reveal(t, 0, i))
	}
	EndEpoch(h.db, beaconParams, 0, 20, f.members)
	hs, _ := SeedOf(h.db, 2)
	require.NotEqual(t, seed2, hs, "a reveal less is another seed")

	// no reveal at all: the fallback, and everybody has a miss
	n := newBeaconFixture(t)
	EndEpoch(n.db, beaconParams, 0, 20, n.members)
	ns, _ := SeedOf(n.db, 2)
	require.Equal(t, FallbackSeed(s1, 0), ns)
}

// Three misses in a row jail the staker for the next term, a reveal clears the count, and one fine is a debt (below a seat) which a claim pays.
func TestMissesInARow(t *testing.T) {
	f := newBeaconFixture(t)
	// epochs 0, 1, 2: the member 4 never reveals, the others do
	for epoch := uint64(0); epoch < 3; epoch++ {
		if epoch >= 2 {
			// the seed of the epoch 2 is the one made at the end of the epoch 0
			_, ok := SeedOf(f.db, epoch)
			require.True(t, ok)
		}
		for i := 0; i < 4; i++ {
			RecordReveal(f.db, epoch, uint64(i), f.reveal(t, epoch, i))
		}
		EndEpoch(f.db, beaconParams, epoch, (epoch+1)*20, f.members)
		if epoch < 2 {
			require.False(t, Jailed(f.db, f.stakers[4].addr, 1), "after %d misses", epoch+1)
		}
	}
	require.Equal(t, uint64(3), Missed(f.db, f.members[4].Seal))
	require.True(t, Jailed(f.db, f.stakers[4].addr, 1), "jailed for the next term (the epochs 0 to 2 are in the term 0)")
	require.False(t, Jailed(f.db, f.stakers[4].addr, 2))
	_, rv := Debts(f.db, f.stakers[4].addr)
	require.Equal(t, int64(300), rv.Int64())
	require.False(t, Jailed(f.db, f.stakers[0].addr, 1))

	// a reveal clears the count
	RecordReveal(f.db, 3, 4, f.reveal(t, 3, 4))
	for i := 0; i < 4; i++ {
		RecordReveal(f.db, 3, uint64(i), f.reveal(t, 3, i))
	}
	EndEpoch(f.db, beaconParams, 3, 80, f.members)
	require.Zero(t, Missed(f.db, f.members[4].Seal))
	// a key which is not registered has no staker to fine: its miss is counted only
	EndEpoch(f.db, beaconParams, 4, 100, []BeaconMember{{Seal: common.Address{9}}})
	require.Equal(t, uint64(1), Missed(f.db, common.Address{9}))
}

// The message of a reveal names the chain, the epoch and the seed: a signature for one is no signature for another.
func TestRevealInputBindsChainEpochAndSeed(t *testing.T) {
	seed := GenesisSeed(big.NewInt(1))
	other := GenesisSeed(big.NewInt(2))
	base := RevealInput(big.NewInt(1), 3, seed)
	require.Equal(t, base, RevealInput(big.NewInt(1), 3, seed))
	require.NotEqual(t, base, RevealInput(big.NewInt(2), 3, seed), "another chain")
	require.NotEqual(t, base, RevealInput(big.NewInt(1), 4, seed), "another epoch")
	require.NotEqual(t, base, RevealInput(big.NewInt(1), 3, other), "another seed")
}

// Eject (the social recovery) jails a staker until a term, and never shortens a jail it has.
func TestEject(t *testing.T) {
	db := newMem()
	a := common.Address{7}
	require.False(t, Jailed(db, a, 0))
	Eject(db, a, 3)
	require.True(t, Jailed(db, a, 0))
	require.True(t, Jailed(db, a, 2))
	require.False(t, Jailed(db, a, 3))
	Eject(db, a, 1)
	require.Equal(t, uint64(3), JailedUntil(db, a), "a shorter jail does not replace a longer one")
	Eject(db, a, 5)
	require.Equal(t, uint64(5), JailedUntil(db, a))
}

// A recovery fork in an epoch: the reveals recorded for the committee which is gone are cleared (they were made by indexes of that
// committee), the epoch is marked, the reveals made after the fork count in the seed, and nobody of the new committee is fined or has a
// miss for that epoch (a window which closed before the fork could not be used); the epoch after is judged as always.
func TestRecoveryClearsTheRevealsAndFinesNobodyInItsEpoch(t *testing.T) {
	f := newBeaconFixture(t)
	for _, i := range []int{0, 1} { // revealed before the fork, by the old committee
		RecordReveal(f.db, 0, uint64(i), f.reveal(t, 0, i))
	}
	require.False(t, Recovered(f.db, 0))
	StartRecovery(f.db, beaconParams, 0)
	require.True(t, Recovered(f.db, 0))
	require.False(t, Recovered(f.db, 1), "only the epoch of the fork")
	for i := 0; i < 5; i++ {
		_, kept := RevealOf(f.db, 0, uint64(i))
		require.False(t, kept, "the reveal of the index %d of the old committee is gone", i)
	}
	RecordReveal(f.db, 0, 3, f.reveal(t, 0, 3)) // a member of the new committee, in its window
	EndEpoch(f.db, beaconParams, 0, 20, f.members)
	for i := range f.members {
		_, rv := Debts(f.db, f.stakers[i].addr)
		require.Zero(t, rv.Sign(), "member %d is not fined in the epoch of the fork", i)
		require.Zero(t, Missed(f.db, f.members[i].Seal), "member %d has no miss", i)
	}
	seed, ok := SeedOf(f.db, 2)
	require.True(t, ok)
	s1, _ := SeedOf(f.db, 1)
	require.NotEqual(t, FallbackSeed(s1, 0), seed, "the reveal after the fork is in the seed")

	// the same epoch with the old reveals kept and no clearing gives another seed (the old reveals do not count)
	g := newBeaconFixture(t)
	for _, i := range []int{0, 1, 3} {
		RecordReveal(g.db, 0, uint64(i), g.reveal(t, 0, i))
	}
	EndEpoch(g.db, beaconParams, 0, 20, g.members)
	other, _ := SeedOf(g.db, 2)
	require.NotEqual(t, other, seed)

	// the next epoch is not marked: a miss is fined
	h := newBeaconFixture(t)
	StartRecovery(h.db, beaconParams, 0)
	EndEpoch(h.db, beaconParams, 0, 20, h.members)
	EndEpoch(h.db, beaconParams, 1, 40, h.members)
	_, rv := Debts(h.db, h.stakers[0].addr)
	require.Equal(t, int64(100), rv.Int64(), "the epoch after the fork is judged as always")
}

func mustSeed(t *testing.T, db StateDB, epoch uint64) draw.Seed {
	t.Helper()
	s, ok := SeedOf(db, epoch)
	require.True(t, ok)
	return s
}
