package staking

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/draw"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// The rotation of a stage B chain, the keys a recovery fork names, the reveals missed in the rate.

// rotParams: terms of 100 blocks, epochs of 10, the registration for a term closes 20 blocks before it (the term 1 starts at 101: a
// registration in a block above 80 is closed).
func rotParams() *Params {
	p := sbParams()
	p.EpochPeriod = 10
	p.SlashRevealBps = 10
	p.StageBConfig = &params.ZBFTStageB{ReportReward: new(big.Int)}
	return p
}

func anonKeys(t *testing.T, n int) []NamedKey {
	var out []NamedKey
	for i := 0; i < n; i++ {
		nk, err := crypto.GenerateKey()
		require.NoError(t, err)
		bk, err := blst.RandKey()
		require.NoError(t, err)
		out = append(out, NamedKey{Seal: crypto.PubkeyToAddress(nk.PublicKey), BLS: bk.PublicKey().Marshal()})
	}
	return out
}

// minKeys is the least number of keys the rule accepts for l live seats, by a loop over the definition (a key more than two thirds,
// at least four) and not by the formula of the code.
func minKeys(l, bps uint64) uint64 {
	for r := uint64(0); ; r++ {
		if r >= 4 && r*10000 >= bps*l {
			return r
		}
	}
}

// The rule on both sides of its threshold for many seat counts, at the default, at the least and at the integer-edge setting.
func TestRotationRuleOnBothSidesOfTheThreshold(t *testing.T) {
	for _, bps := range []uint64{5000, 6666, 6667, 9000, 10000} {
		for l := uint64(1); l <= 60; l++ {
			want := minKeys(l, bps)
			require.True(t, RotationAccepts(want, l, bps), "bps %d, %d seats: %d keys", bps, l, want)
			if want > 0 {
				require.False(t, RotationAccepts(want-1, l, bps), "bps %d, %d seats: %d keys", bps, l, want-1)
			}
			require.True(t, RotationAccepts(l+5, l, bps), "all of the seats and more")
		}
	}
	// the documented cases: 6666 is two thirds of every L under 10,000; 6667 asks for one key more at 3, 6, 9...
	for _, c := range []struct{ l, at6666, at6667 uint64 }{{3, 4, 4}, {6, 4, 5}, {9, 6, 7}, {12, 8, 9}, {30, 20, 21}} {
		require.Equal(t, c.at6666, minKeys(c.l, 6666), "L %d", c.l)
		require.Equal(t, c.at6667, minKeys(c.l, 6667), "L %d", c.l)
	}
	for l := uint64(3); l < 10000; l += 3 {
		require.Equal(t, max64(4, (2*l+2)/3), minKeys(l, 6666), "6666 is the same as 3r >= 2L at L=%d", l)
	}
	// the least committee is four whatever the share says, and no overflow at the edge of the numbers
	require.False(t, RotationAccepts(3, 3, 5000))
	require.False(t, RotationAccepts(3, 0, 5000))
	require.True(t, RotationAccepts(4, 0, 5000), "no live seats at all is a rule of the ledger (min-seats), not of this one")
	require.False(t, RotationAccepts(1<<40, 1, 5000))
	require.False(t, RotationAccepts(5, 1<<40, 5000))
	require.False(t, RotationAccepts(^uint64(0), ^uint64(0), 10000))
}

func max64(a, b uint64) uint64 {
	if a > b {
		return a
	}
	return b
}

// The rotation to the term 1 is decided once, at the first block after which no registration is possible, from the keys and seats of that block.
func TestRotationIsDecidedOnceAtTheClose(t *testing.T) {
	for _, tc := range []struct {
		name         string
		keys         int
		live         uint64
		wantAccepted bool
	}{{"all registered", 9, 9, true}, {"two thirds", 6, 9, true}, {"one short of two thirds", 5, 9, false}, {"four of seven", 4, 7, false}, {"five of seven", 5, 7, true},
		{"fewer than four", 3, 3, false}, {"none", 0, 9, false}} {
		db, p := newMem(), rotParams()
		Init(db)
		for _, k := range anonKeys(t, tc.keys) {
			addAnonKey(db, 1, k.Seal, k.BLS)
		}
		// the registration for the term 1 is open up to the block 80 (a transaction at 80: 80 + 20 < 101), so the first block after which
		// it is closed is the block 80 (the next one, 81, can not register)
		for n := uint64(1); n < 80; n++ {
			_, decided, _ := DecideRotation(db, p, n, tc.live)
			require.False(t, decided, "block %d: a registration is possible in the next block", n)
			require.Equal(t, RotationUndecided, RotationOf(db, 1))
		}
		term, decided, accepted := DecideRotation(db, p, 80, tc.live)
		require.True(t, decided)
		require.Equal(t, uint64(1), term)
		require.Equal(t, tc.wantAccepted, accepted, tc.name)
		want := RotationRefused
		if tc.wantAccepted {
			want = RotationAccepted
		}
		require.Equal(t, want, RotationOf(db, 1))
		// once: another block, even with other seats and more keys, does not decide again
		for n := uint64(81); n <= 100; n++ {
			for _, k := range anonKeys(t, 2) {
				addAnonKey(db, 1, k.Seal, k.BLS)
			}
			_, decided, _ = DecideRotation(db, p, n, 1)
			require.False(t, decided, "block %d", n)
			require.Equal(t, want, RotationOf(db, 1), "block %d", n)
		}
		// the next term has its own decision, at its own close (block 180)
		_, decided, _ = DecideRotation(db, p, 100, 9)
		require.False(t, decided, "the block 100 is in the term 0: the term 2 is decided far later")
		require.Equal(t, RotationUndecided, RotationOf(db, 2))
		_, decided, _ = DecideRotation(db, p, 180, 9)
		require.True(t, decided)
	}
}

// The term 0 needs no decision, a stage A chain decides nothing, and the seed which is made before the freeze closes the registration too.
func TestRotationOtherCases(t *testing.T) {
	db, p := newMem(), rotParams()
	require.Equal(t, RotationAccepted, RotationOf(db, 0))
	a := rotParams()
	a.StageB = false
	_, decided, _ := DecideRotation(db, a, 80, 9)
	require.False(t, decided, "stage A")
	require.Equal(t, RotationUndecided, RotationOf(db, 1))
	_, decided, _ = DecideRotation(db, &Params{ChainID: big.NewInt(1), StageB: true}, 80, 9)
	require.False(t, decided, "no terms")

	// a freeze shorter than the two epochs of the seed (a config Check refuses) is closed by the seed: the first epoch of the term 1 is the
	// epoch 10 (blocks 101 to 110); once its seed is made no registration is possible, whatever the freeze says
	short := rotParams()
	short.TermFreeze = 1
	for _, k := range anonKeys(t, 6) {
		addAnonKey(db, 1, k.Seal, k.BLS)
	}
	_, decided, _ = DecideRotation(db, short, 50, 9)
	require.False(t, decided)
	setSeed(db, short.EpochOf(short.TermStart(1)), draw.Seed{1})
	term, decided, accepted := DecideRotation(db, short, 51, 9)
	require.True(t, decided)
	require.Equal(t, uint64(1), term)
	require.True(t, accepted)
	_ = p
}

// A recovery fork names the keys of a term: new keys are registered, registered keys are named as they are, and nothing which is wrong
// changes the state.
func TestNameKeys(t *testing.T) {
	p := rotParams()
	db := newMem()
	Init(db)
	registered := anonKeys(t, 6)
	for _, k := range registered {
		addAnonKey(db, 1, k.Seal, k.BLS)
	}
	setRotation(db, 1, RotationRefused)
	snapshot := func() string {
		var out string
		for _, k := range registered {
			out += common.Bytes2Hex(db.GetState(Address, slot(kNamed, addrHash(k.Seal), 0)).Bytes())
		}
		return out + string(rune(RotationOf(db, 1))) + string(rune(NamedCount(db, 1))) + string(rune(TermKeyCount(db, 1)))
	}
	before := snapshot()
	fresh := anonKeys(t, 4)
	otherTerm := anonKeys(t, 1)[0]
	addAnonKey(db, 2, otherTerm.Seal, otherTerm.BLS)
	settled := anonKeys(t, 1)[0]
	db.SetState(Address, slot(kSealUsed, addrHash(settled.Seal), 0), hashOfU64(2))
	usedBLS := anonKeys(t, 1)[0]
	db.SetState(Address, slot(kKeyOwner, common.BytesToHash(crypto.Keccak256(usedBLS.BLS)), 0), anonMarker)

	bad := map[string][]NamedKey{
		"two keys":             fresh[:2],
		"no key":               nil,
		"a key twice":          {fresh[0], fresh[1], fresh[2], fresh[0]},
		"the same BLS twice":   {fresh[0], fresh[1], fresh[2], {Seal: fresh[3].Seal, BLS: fresh[0].BLS}},
		"the zero address":     {fresh[0], fresh[1], fresh[2], {Seal: common.Address{}, BLS: fresh[3].BLS}},
		"a short BLS key":      {fresh[0], fresh[1], fresh[2], {Seal: fresh[3].Seal, BLS: fresh[3].BLS[:47]}},
		"not a BLS key":        {fresh[0], fresh[1], fresh[2], {Seal: fresh[3].Seal, BLS: make([]byte, 48)}},
		"registered elsewhere": {fresh[0], fresh[1], fresh[2], otherTerm},
		"another BLS key":      {fresh[0], fresh[1], fresh[2], {Seal: registered[0].Seal, BLS: fresh[3].BLS}},
		"a settled seal":       {fresh[0], fresh[1], fresh[2], {Seal: settled.Seal, BLS: fresh[3].BLS}},
		"a used BLS key":       {fresh[0], fresh[1], fresh[2], {Seal: fresh[3].Seal, BLS: usedBLS.BLS}},
	}
	for name, keys := range bad {
		err := NameKeys(db, p, 1, keys)
		require.Error(t, err, name)
		require.True(t, errors.Is(err, ErrFork), name)
		require.Equal(t, before, snapshot(), "%s: nothing is written when a fork is refused", name)
	}
	notB := rotParams()
	notB.StageB = false
	require.Error(t, NameKeys(db, notB, 1, fresh))

	// new keys and one registered key: all named, in the order of the fork, the rotation accepted, the new ones registered for the term
	good := []NamedKey{registered[3], fresh[0], fresh[1], fresh[2]}
	require.NoError(t, NameKeys(db, p, 1, good))
	require.Equal(t, RotationAccepted, RotationOf(db, 1))
	require.Equal(t, uint64(4), NamedCount(db, 1))
	require.Equal(t, uint64(9), TermKeyCount(db, 1), "six registered and three new")
	var seals []common.Address
	for _, k := range CommitteeKeys(db, 1) {
		seals = append(seals, k.Seal)
		require.Equal(t, uint64(1), k.Term)
	}
	require.Equal(t, []common.Address{registered[3].Seal, fresh[0].Seal, fresh[1].Seal, fresh[2].Seal}, seals)
	for _, k := range good {
		require.True(t, IsNamed(db, k.Seal, 1))
		require.False(t, IsNamed(db, k.Seal, 0), "named for the term 1 only")
	}
	require.False(t, IsNamed(db, registered[0].Seal, 1), "a registered key which was not named")
	// without names the committee is every key of the term
	require.Len(t, CommitteeKeys(db, 2), 1, "the term 2 has its one key")
	require.Len(t, CommitteeKeys(db, 5), 0)

	// a second fork for the term replaces the first list (the marks of the keys it left out go)
	second := []NamedKey{registered[0], registered[1], registered[2], fresh[3]}
	require.NoError(t, NameKeys(db, p, 1, second))
	require.Equal(t, uint64(4), NamedCount(db, 1))
	for _, k := range good {
		require.False(t, IsNamed(db, k.Seal, 1), "left out by the second fork")
	}
	for _, k := range second {
		require.True(t, IsNamed(db, k.Seal, 1))
	}
	seals = nil
	for _, k := range CommitteeKeys(db, 1) {
		seals = append(seals, k.Seal)
	}
	require.Equal(t, []common.Address{registered[0].Seal, registered[1].Seal, registered[2].Seal, fresh[3].Seal}, seals)
	// the settlement of the term deletes the names with the records
	clearNames(db, 1)
	require.Zero(t, NamedCount(db, 1))
	for _, k := range second {
		require.False(t, IsNamed(db, k.Seal, 1))
	}
	require.Len(t, CommitteeKeys(db, 1), 10, "no names: every key of the term (six registered, four of the forks)")
}

// A key which a fork did not name is neutral in the settlement (no reward, no silent rate, whatever it was measured to be before), a key
// which is guilty stays guilty, a named key is judged as before, and the names are deleted when the term is settled.
func TestSettlementIsNeutralForTheKeysAForkDidNotName(t *testing.T) {
	// keys: 0 active, 1 active, 2 silent, 3 active, 4 active, 5 never seated (in the list, not measured)
	f := newSBFixture(t, 6, 5, 1000, 2)
	f.p.SlashRevealBps = 10
	named := []NamedKey{{f.keys[0].seal, f.keys[0].bls}, {f.keys[1].seal, f.keys[1].bls}, {f.keys[3].seal, f.keys[3].bls}, {f.keys[4].seal, f.keys[4].bls}}
	require.NoError(t, NameKeys(f.db, f.p, 0, named))
	// key 2 is silent and not named, and it is reported guilty: guilt is a fact, the silent rate is a judgement
	_, _, err := f.report(2, 120)
	require.NoError(t, err)
	f.settle(201, 201)
	v := f.verd()
	require.Equal(t, uint64(1), v.JudgedCount())
	unit := int64(250)
	want := []struct {
		reward int64
		rate   uint64
	}{{unit, 0}, {unit, 0}, {0, 1000}, {unit, 0}, {unit, 0}, {0, 0}}
	for i, w := range want {
		r, ok := v.Record(0, uint64(i))
		require.True(t, ok)
		require.Equal(t, w.reward, r.Reward.Int64(), "reward of key %d", i)
		require.Equal(t, w.rate, r.Rate, "rate of key %d", i)
	}
	require.Zero(t, NamedCount(f.db, 0), "the names go with the settlement")
	require.False(t, IsNamed(f.db, f.keys[0].seal, 0))

	// an unnamed key which would be judged active gets no reward, and its share is not counted as given: keys 0, 1 (active), 2 (silent) and 3
	// named, key 4 (active) not. The unit is the pool over the four keys counted active (250): the three named keys of them are paid.
	k := newSBFixture(t, 6, 5, 1000, 2)
	require.NoError(t, NameKeys(k.db, k.p, 0, []NamedKey{{k.keys[0].seal, k.keys[0].bls}, {k.keys[1].seal, k.keys[1].bls}, {k.keys[2].seal, k.keys[2].bls}, {k.keys[3].seal, k.keys[3].bls}}))
	k.settle(201, 201)
	for i, w := range []struct {
		reward int64
		rate   uint64
	}{{unit, 0}, {unit, 0}, {0, 500}, {unit, 0}, {0, 0}, {0, 0}} {
		r, _ := k.verd().Record(0, uint64(i))
		require.Equal(t, w.reward, r.Reward.Int64(), "reward of key %d", i)
		require.Equal(t, w.rate, r.Rate, "rate of key %d", i)
	}
	require.Equal(t, int64(250), RewardPool(k.db, 1).Int64(), "the share of the unnamed key went on to the pool of the next term")
	require.Equal(t, int64(750), k.shielded().Int64(), "and only what was given stays in Shielded")

	// the same term without names: the silent key is silent
	g := newSBFixture(t, 6, 5, 1000, 2)
	g.settle(201, 201)
	r, _ := g.verd().Record(0, 2)
	require.Equal(t, uint64(500), r.Rate)

	// a key which was not named and was silent is neutral
	h := newSBFixture(t, 6, 5, 1000, 2)
	require.NoError(t, NameKeys(h.db, h.p, 0, named))
	h.settle(201, 201)
	r, _ = h.verd().Record(0, 2)
	require.Zero(t, r.Rate)
	require.Zero(t, r.Reward.Sign())
}

func TestAddRate(t *testing.T) {
	for _, c := range []struct{ rate, misses, each, want uint64 }{
		{0, 0, 10, 0}, {0, 3, 10, 30}, {500, 2, 10, 520}, {9990, 1, 10, 10000}, {9995, 1, 10, 10000}, {10000, 5, 10, 10000},
		{0, 1 << 62, 10, 10000}, {9990, 2, 10, 10000}, {9990, 1, 10, 10000}, {0, 1 << 63, 10, 10000}, {9000, 1<<63 + 100, 10, 10000}, {20000, 3, 10, 10000}, {^uint64(0), ^uint64(0), ^uint64(0), 10000}, {0, ^uint64(0), 10000, 10000}, {7, 5, 0, 7}, {0, 1000, 10, 10000}, {0, 999, 10, 9990},
	} {
		require.Equal(t, c.want, addRate(c.rate, c.misses, c.each), "%+v", c)
	}
}

// The reveals a key missed in its term are added to the rate of its verdict, whatever the class of the key, capped at the whole balance,
// and the count is deleted with the record.
func TestMissedRevealsEnterTheRate(t *testing.T) {
	f := newSBFixture(t, 6, 5, 1000, 2) // 0, 1, 3, 4 active, 2 silent, 5 never seated
	f.p.SlashRevealBps = 10
	for seal, n := range map[common.Address]uint64{f.keys[0].seal: 3, f.keys[2].seal: 2, f.keys[3].seal: 2000, f.keys[5].seal: 1} {
		f.db.SetState(Address, slot(kMissTotal, addrHash(seal), 0), hashOfU64(n))
	}
	_, _, err := f.report(1, 120) // guilty, rate 1000
	require.NoError(t, err)
	f.db.SetState(Address, slot(kMissTotal, addrHash(f.keys[1].seal), 0), hashOfU64(4))
	f.settle(201, 201)
	v := f.verd()
	unit := int64(250)
	want := []struct {
		reward int64
		rate   uint64
	}{{unit, 30}, {0, 1040}, {0, 520}, {unit, 10000}, {unit, 0}, {0, 10}}
	for i, w := range want {
		r, ok := v.Record(0, uint64(i))
		require.True(t, ok)
		require.Equal(t, w.reward, r.Reward.Int64(), "reward of key %d", i)
		require.Equal(t, w.rate, r.Rate, "rate of key %d", i)
		require.Zero(t, MissedInTerm(f.db, f.keys[i].seal), "the count of key %d goes with its record", i)
	}
	// the reveal fine of stage A is 0 on a chain which has none set: the rate does not move
	g := newSBFixture(t, 6, 5, 1000, 2)
	g.p.SlashRevealBps = 0
	g.db.SetState(Address, slot(kMissTotal, addrHash(g.keys[0].seal), 0), hashOfU64(9))
	g.settle(201, 201)
	r, _ := g.verd().Record(0, 0)
	require.Zero(t, r.Rate)
}

// The beacon on a stage B chain: the keys are anonymous (no staker), the seed is made from the reveals, a member which did not reveal is
// counted (in a row and in its term), nobody is fined or jailed, and a reveal resets the streak and not the term count.
func TestBeaconOnAStageBChain(t *testing.T) {
	p := rotParams()
	p.EpochPeriod = 20
	db := newMem()
	InitSeeds(db, p)
	var members []BeaconMember
	var secrets []blst.SecretKey
	for i := 0; i < 5; i++ {
		nk, err := crypto.GenerateKey()
		require.NoError(t, err)
		bk, err := blst.RandKey()
		require.NoError(t, err)
		seal := crypto.PubkeyToAddress(nk.PublicKey)
		addAnonKey(db, 0, seal, bk.PublicKey().Marshal())
		members = append(members, BeaconMember{Seal: seal, BLS: bk.PublicKey().Marshal()})
		secrets = append(secrets, bk)
	}
	reveal := func(epoch uint64, i int) {
		seed, ok := SeedOf(db, epoch)
		require.True(t, ok)
		in := RevealInput(p.ChainID, epoch, seed)
		sig := secrets[i].Sign(in[:]).Marshal()
		require.NoError(t, CheckReveal(db, p, epoch, 4*uint64(i)+1+epoch*20, uint64(i), sig, members))
		RecordReveal(db, epoch, uint64(i), sig)
	}
	for _, i := range []int{0, 2, 4} {
		reveal(0, i)
	}
	EndEpoch(db, p, 0, 20, members)
	seed2, ok := SeedOf(db, 2)
	require.True(t, ok)
	require.NotEqual(t, FallbackSeed(mustSeed(t, db, 1), 0), seed2, "the seed holds the three reveals")
	for i, want := range []uint64{0, 1, 0, 1, 0} {
		require.Equal(t, want, MissedInTerm(db, members[i].Seal), "member %d", i)
		require.Equal(t, want, Missed(db, members[i].Seal), "member %d in a row", i)
		require.Zero(t, JailedUntil(db, common.Address{}), "the zero staker is never jailed")
		_, rv := Debts(db, common.Address{})
		require.Zero(t, rv.Sign(), "nobody is fined")
	}
	// the epoch after: the member 1 reveals (the streak ends, the count of the term stays), the member 3 misses again
	for _, i := range []int{0, 1, 2, 4} {
		reveal(1, i)
	}
	EndEpoch(db, p, 1, 40, members)
	for i, want := range []uint64{0, 1, 0, 2, 0} {
		require.Equal(t, want, MissedInTerm(db, members[i].Seal), "member %d after the second epoch", i)
	}
	require.Zero(t, Missed(db, members[1].Seal), "a reveal ends the streak")
	require.Equal(t, uint64(2), Missed(db, members[3].Seal))
}

// params.TermOfBlock (which the config check uses) and Params.TermOf (which the chain uses) are the same function.
func TestTermOfBlockIsTermOf(t *testing.T) {
	for _, length := range []uint64{30, 120, 6000} {
		z := &params.ZBFTConfig{TermLength: length}
		p := &Params{TermLength: length}
		for h := uint64(0); h < 3*length+2; h++ {
			require.Equal(t, p.TermOf(h), z.TermOfBlock(h), "term length %d, block %d", length, h)
		}
	}
	require.Equal(t, (&Params{}).TermOf(77), (&params.ZBFTConfig{}).TermOfBlock(77), "no terms")
}
