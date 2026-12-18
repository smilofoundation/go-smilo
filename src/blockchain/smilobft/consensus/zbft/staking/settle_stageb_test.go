package staking

import (
	"math/big"
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// The settlement of stage B: the verdict lists, the pool and the Shielded counter, the report of an equivocation.

// stageBParams: terms of 100 blocks, the evidence window of the term 0 closes at the block 200 (the term ends at 100, plus 100), all fees set aside, a key which
// is absent in more than half of at least 4 measured blocks is silent (5% rate), a key reported guilty pays 10% plus 1% for each key of
// the term reported before it.
func sbParams() *Params {
	return &Params{ChainID: big.NewInt(1337), SeatSize: big.NewInt(1000), UnbondingPeriod: 100, MaxCommitteeSize: 10, TermLength: 100, TermFreeze: 20,
		SlashEquivocationBps: 1000, SlashCorrelationBps: 100, RewardShareBps: 10000, SilentBps: 500, MinSample: 4,
		StageB: true, StageBConfig: &params.ZBFTStageB{ReportReward: new(big.Int)}}
}

type sbKey struct {
	seal common.Address
	bls  []byte
	sk   blst.SecretKey
}

type sbFixture struct {
	t    *testing.T
	db   *memState
	p    *Params
	keys []sbKey
}

// newSBFixture registers n keys of the term 0 (real BLS keys, so they can sign evidence), a pool of the term of `pool` coin, and measures
// 10 blocks of the first `seated` keys in which the keys of `silent` are absent in 8 (the keys past `seated` are never seated).
func newSBFixture(t *testing.T, n, seated int, pool int64, silent ...int) *sbFixture {
	f := &sbFixture{t: t, db: newMem(), p: sbParams()}
	Init(f.db)
	for i := 0; i < n; i++ {
		nk, err := crypto.GenerateKey()
		require.NoError(t, err)
		bk, err := blst.RandKey()
		require.NoError(t, err)
		k := sbKey{seal: crypto.PubkeyToAddress(nk.PublicKey), bls: bk.PublicKey().Marshal(), sk: bk}
		addAnonKey(f.db, 0, k.seal, k.bls)
		f.keys = append(f.keys, k)
	}
	if pool > 0 {
		AddToRewardPool(f.db, f.p, 5, big.NewInt(pool))
	}
	isSilent := map[int]bool{}
	for _, i := range silent {
		isSilent[i] = true
	}
	seals := make([]common.Address, seated)
	for i := range seals {
		seals[i] = f.keys[i].seal
	}
	for h := uint64(1); h <= 10; h++ {
		Measure(f.db, f.p, h, seals, func(i int) bool { return !(isSilent[i] && h <= 8) })
	}
	FoldEpoch(f.db, f.p, 10, seals)
	return f
}

func (f *sbFixture) verd() *stageb.Verdicts {
	return stageb.NewVerdicts(stageb.NewStateStorage(f.db, Address))
}

func (f *sbFixture) shielded() *big.Int {
	return stageb.NewCounters(stageb.NewStateStorage(f.db, Address)).Shielded()
}

func (f *sbFixture) settle(from, to uint64) {
	for h := from; h <= to; h++ {
		require.NoError(f.t, SettleStageB(f.db, f.p, h))
	}
}

func (f *sbFixture) report(i int, h uint64) (uint64, *big.Int, error) {
	k := f.keys[i]
	ev := &Equivocation{Seal: k.seal, A: vote(f.t, k.sk, message.PrevoteCode, 60, uint64(i), hashA), B: vote(f.t, k.sk, message.PrevoteCode, 60, uint64(i), hashB)}
	return ReportEquivocationB(f.db, f.p, common.Address{0xee}, ev, h)
}

// naiveRoot is the root of a tree of a depth over leaves, built level by level with the empty subtrees of the library: an independent way
// to the one of the append tree (frontier and path).
func naiveRoot(leaves []fr.Element, depth int) fr.Element {
	level := append([]fr.Element{}, leaves...)
	for d := 0; d < depth; d++ {
		if len(level) == 0 {
			return stageb.EmptyRootOf(depth)
		}
		if len(level)%2 == 1 {
			level = append(level, stageb.EmptyRootOf(d))
		}
		var next []fr.Element
		for i := 0; i < len(level); i += 2 {
			next = append(next, stageb.Compress(&level[i], &level[i+1]))
		}
		level = next
	}
	return level[0]
}

func leafOf(t *testing.T, r stageb.Record) fr.Element {
	l, err := stageb.VerdictLeaf(r.KeyHash, r.Reward, r.Rate)
	require.NoError(t, err)
	return l
}

// Every class of key gets its verdict in the order of registration, the list is the tree of those leaves, the key hash is the one of the
// registration, the coin moves from the pool to Shielded, and what is not given goes to the next pool.
func TestSettleStageBWritesTheVerdicts(t *testing.T) {
	// keys: 0 active, 1 guilty (also active in the fold), 2 silent, 3 active, 4 active, 5 never seated
	f := newSBFixture(t, 6, 5, 1000, 2)
	require.Equal(t, uint64(4), Eligible(f.db, 0), "the keys 0, 1, 3, 4 are active at the fold (the guilt is not in the count)")
	rate, paid, err := f.report(1, 120)
	require.NoError(t, err)
	require.Equal(t, uint64(1000), rate)
	require.Zero(t, paid.Sign(), "no report-reward configured")

	f.settle(200, 200)
	require.Equal(t, uint64(0), f.verd().JudgedCount(), "the window of the term is open at 200")
	f.settle(201, 201)
	v := f.verd()
	require.Equal(t, uint64(1), v.JudgedCount())
	require.Equal(t, uint64(6), v.Count(0))

	unit := int64(250) // 1000 / 4
	want := []struct {
		reward int64
		rate   uint64
	}{{unit, 0}, {0, 1000}, {0, 500}, {unit, 0}, {unit, 0}, {0, 0}}
	var leaves []fr.Element
	for i, w := range want {
		r, ok := v.Record(0, uint64(i))
		require.True(t, ok, "key %d", i)
		kh, err := stageb.KeyHash(f.keys[i].seal, f.keys[i].bls)
		require.NoError(t, err)
		require.True(t, r.KeyHash.Equal(&kh), "the key hash of key %d is the one of its registration", i)
		require.Equal(t, w.reward, r.Reward.Int64(), "reward of key %d", i)
		require.Equal(t, w.rate, r.Rate, "rate of key %d", i)
		leaves = append(leaves, leafOf(t, r))
	}
	root := naiveRoot(leaves, stageb.VerdictDepth)
	got := v.Root(0)
	require.True(t, root.Equal(&got), "the list is the tree of its leaves in the order of registration")
	acc := naiveRoot([]fr.Element{root}, stageb.AccDepth)
	gotAcc := v.Acc()
	require.True(t, acc.Equal(&gotAcc), "the accumulator holds the root of the list at the index of the term")

	// the coin: 3 rewards of 250 left the pool for Shielded, 250 (the share of the guilty key and the silent one, the unseated) go on
	require.Equal(t, int64(750), f.shielded().Int64())
	require.Equal(t, int64(250), counter(f.db, cRewards).Int64())
	require.Equal(t, int64(0), RewardPool(f.db, 0).Int64())
	require.Equal(t, int64(250), RewardPool(f.db, 1).Int64())
	require.Equal(t, int64(1000), f.shielded().Int64()+counter(f.db, cRewards).Int64(), "the coin only moves")

	// the records of the keys are deleted, the keys stay used for ever, the counts are cleared
	for i, k := range f.keys {
		_, known := SealOwner(f.db, k.seal)
		require.False(t, known, "key %d", i)
		require.Equal(t, hashOfU64(2), f.db.GetState(Address, slot(kSealUsed, addrHash(k.seal), 0)))
		require.Equal(t, part{}, readPart(f.db, k.seal))
		require.Equal(t, common.Hash{}, f.db.GetState(Address, slot(kTermList, hashOfU64(0), uint64(i))))
	}
	require.Equal(t, uint64(0), Eligible(f.db, 0))
	require.Equal(t, common.Hash{}, f.db.GetState(Address, slot(kPrune, common.Hash{}, slotUnit)))
	require.Equal(t, common.Hash{}, f.db.GetState(Address, slot(kPrune, common.Hash{}, slotDistributed)))
	require.Equal(t, common.Hash{}, f.db.GetState(Address, slot(kPrune, common.Hash{}, 1)))
}

// 130 keys are three chunks; nothing is written before the window closes, a second call in the same block does nothing, and the list
// is closed only by the last chunk.
func TestSettleStageBChunksAndOncePerBlock(t *testing.T) {
	f := newSBFixture(t, 130, 130, 1300)
	f.settle(100, 200)
	require.Equal(t, uint64(0), f.verd().Count(0), "nothing up to EvidenceEnd")
	require.Equal(t, uint64(130), termCount(f.db, 0))

	f.settle(201, 201)
	require.Equal(t, uint64(64), f.verd().Count(0))
	require.NoError(t, SettleStageB(f.db, f.p, 201))
	require.Equal(t, uint64(64), f.verd().Count(0), "once for a block")
	require.Equal(t, uint64(0), f.verd().JudgedCount())
	require.Equal(t, int64(0), counter(f.db, cRewards).Int64(), "the coin of the rewards moved to Shielded when the settlement started: it cannot fail at the end")
	require.Equal(t, int64(1300), f.shielded().Int64())

	f.settle(202, 202)
	require.Equal(t, uint64(128), f.verd().Count(0))
	require.Equal(t, uint64(0), f.verd().JudgedCount())
	f.settle(203, 203)
	require.Equal(t, uint64(130), f.verd().Count(0))
	require.Equal(t, uint64(1), f.verd().JudgedCount())
	f.settle(204, 400)
	require.Equal(t, uint64(130), f.verd().Count(0), "a settled term is not settled again")
	// the term 1 has no key: its list is empty and is closed at the first block after its window (300)
	require.Equal(t, uint64(2), f.verd().JudgedCount())
	require.Equal(t, uint64(0), f.verd().Count(1))
	for i := uint64(0); i < 130; i++ {
		r, ok := f.verd().Record(0, i)
		require.True(t, ok)
		require.Equal(t, int64(10), r.Reward.Int64(), "1300 over 130 active keys")
	}
	require.Equal(t, int64(1300), f.shielded().Int64())
	require.Equal(t, int64(0), counter(f.db, cRewards).Int64())
}

// Terms without keys are closed one a block, in order, once their window is over.
func TestSettleStageBEmptyTermsCatchUp(t *testing.T) {
	f := newSBFixture(t, 0, 0, 0)
	f.settle(1, 200)
	require.Equal(t, uint64(0), f.verd().JudgedCount())
	f.settle(201, 201)
	require.Equal(t, uint64(1), f.verd().JudgedCount())
	f.settle(202, 300)
	require.Equal(t, uint64(1), f.verd().JudgedCount(), "the window of the term 1 closes at 300")
	f.settle(301, 301)
	require.Equal(t, uint64(2), f.verd().JudgedCount())
	// a chain which skipped many blocks (a node resyncing sees each block): each block settles one term
	f.settle(302, 1000)
	require.Equal(t, uint64(8), f.verd().JudgedCount(), "the term k is settled at the block 100(k+2) + 1: the terms 0 to 7 by the block 1000")
	acc := f.verd().Acc()
	var roots []fr.Element
	for i := 0; i < 8; i++ {
		roots = append(roots, stageb.EmptyRootOf(stageb.VerdictDepth))
	}
	want := naiveRoot(roots, stageb.AccDepth)
	require.True(t, want.Equal(&acc))
}

// The sum given as reward is never more than the pool, whatever the counts say.
func TestSettleStageBNeverPaysMoreThanThePool(t *testing.T) {
	f := newSBFixture(t, 6, 6, 1000)
	require.Equal(t, uint64(6), Eligible(f.db, 0))
	// a count which disagrees with the fold: one active key only is counted, six are active
	f.db.SetState(Address, slot(kEligible, hashOfU64(0), 0), hashOfU64(1))
	f.settle(201, 201)
	var total int64
	for i := uint64(0); i < 6; i++ {
		r, _ := f.verd().Record(0, i)
		total += r.Reward.Int64()
	}
	require.Equal(t, int64(1000), total, "the first key took the whole pool, the others none")
	require.Equal(t, int64(1000), f.shielded().Int64())
	require.Equal(t, int64(0), counter(f.db, cRewards).Int64())
	require.Equal(t, int64(0), RewardPool(f.db, 1).Int64())
}

// A term whose rewards would take Shielded past 96 bits pays none: the settlement does not fail, and the pool goes on.
func TestSettleStageBShieldedOverflowGuard(t *testing.T) {
	f := newSBFixture(t, 4, 4, 1000)
	max := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 96), big.NewInt(500))
	require.NoError(t, stageb.NewCounters(stageb.NewStateStorage(f.db, Address)).AddShielded(max))
	f.settle(201, 201)
	require.Equal(t, uint64(1), f.verd().JudgedCount(), "the term is settled")
	for i := uint64(0); i < 4; i++ {
		r, _ := f.verd().Record(0, i)
		require.Zero(t, r.Reward.Sign(), "no reward: Shielded could not take it")
	}
	require.Zero(t, f.shielded().Cmp(max), "Shielded is not touched")
	require.Equal(t, int64(1000), RewardPool(f.db, 1).Int64(), "the pool of the term goes on")
	require.Equal(t, int64(1000), counter(f.db, cRewards).Int64())
}

// A key which was reported pays no silent rate on top, and silent-bps 0 makes a silent key neutral.
func TestSettleStageBSilentRateAndGuilt(t *testing.T) {
	f := newSBFixture(t, 4, 4, 0, 1, 2)
	_, _, err := f.report(2, 150)
	require.NoError(t, err)
	f.settle(201, 201)
	r1, _ := f.verd().Record(0, 1)
	r2, _ := f.verd().Record(0, 2)
	require.Equal(t, uint64(500), r1.Rate, "silent")
	require.Equal(t, uint64(1000), r2.Rate, "guilty and silent: the rate of the guilt only")

	g := newSBFixture(t, 4, 4, 0, 1)
	g.p.SilentBps = 0
	g.settle(201, 201)
	n, _ := g.verd().Record(0, 1)
	require.Zero(t, n.Rate, "no silent rate: neutral")
}

// The settlement is the same function of the state on every node: two states which are equal are equal after it, and it writes nothing
// on a chain which is not stage B.
func TestSettleStageBIsDeterministicAndOnlyStageB(t *testing.T) {
	a := newSBFixture(t, 70, 70, 700)
	b := &sbFixture{t: t, db: newMem(), p: a.p, keys: a.keys}
	for k, v := range a.db.storage {
		b.db.storage[k] = v
	}
	a.settle(201, 203)
	b.settle(201, 203)
	require.Equal(t, a.db.storage, b.db.storage)

	c := newSBFixture(t, 3, 3, 100)
	before := map[common.Hash]common.Hash{}
	for k, v := range c.db.storage {
		before[k] = v
	}
	c.p.StageB = false
	c.settle(201, 300)
	require.Equal(t, before, c.db.storage, "stage A has its own settlement")
}

// The rate of a report is the base plus the correlation for each key reported before it in the term, at most 10000 and at most 63 keys
// counted; the sum of the rates of n reports is the same in any order.
func TestReportEquivocationBRates(t *testing.T) {
	f := newSBFixture(t, 4, 4, 0)
	var rates []uint64
	for i := 0; i < 4; i++ {
		r, _, err := f.report(i, 120)
		require.NoError(t, err)
		rates = append(rates, r)
		got, ok := GuiltyRate(f.db, f.keys[i].seal)
		require.True(t, ok)
		require.Equal(t, r, got)
		require.True(t, Guilty(f.db, f.keys[i].seal))
	}
	require.Equal(t, []uint64{1000, 1100, 1200, 1300}, rates)
	require.Equal(t, uint64(4), GuiltyInTerm(f.db, 0))

	g := newSBFixture(t, 3, 3, 0)
	g.p.SlashCorrelationBps = 6000
	var gr []uint64
	for i := 0; i < 3; i++ {
		r, _, err := g.report(i, 120)
		require.NoError(t, err)
		gr = append(gr, r)
	}
	require.Equal(t, []uint64{1000, 7000, 10000}, gr, "capped at a hundred percent")

	// at most 63 keys are counted
	h := newSBFixture(t, 66, 66, 0)
	h.p.SlashCorrelationBps = 1
	for i := 0; i < 66; i++ {
		r, _, err := h.report(i, 120)
		require.NoError(t, err)
		counted := uint64(i)
		if counted > 63 {
			counted = 63
		}
		require.Equal(t, 1000+counted, r, "key %d of the term", i)
	}
}

// A key cannot be reported twice, an unknown key is refused, a report which is refused changes nothing, and a report after the term is
// settled finds no key.
func TestReportEquivocationBRefusals(t *testing.T) {
	f := newSBFixture(t, 4, 4, 100)
	_, _, err := f.report(0, 120)
	require.NoError(t, err)
	before := map[common.Hash]common.Hash{}
	for k, v := range f.db.storage {
		before[k] = v
	}
	_, _, err = f.report(0, 121)
	requireIs(t, err, ErrAlreadyGuilty)
	k := f.keys[1]
	same := vote(t, k.sk, message.PrevoteCode, 60, 1, hashA)
	_, _, err = ReportEquivocationB(f.db, f.p, common.Address{1}, &Equivocation{Seal: k.seal, A: same, B: same}, 120)
	requireIs(t, err, ErrSameStatement)
	_, _, err = ReportEquivocationB(f.db, f.p, common.Address{1}, &Equivocation{Seal: common.Address{9}, A: same, B: same}, 120)
	requireIs(t, err, ErrUnknownSeal)
	// a signature of another key
	bad := vote(t, f.keys[2].sk, message.PrevoteCode, 60, 1, hashB)
	_, _, err = ReportEquivocationB(f.db, f.p, common.Address{1}, &Equivocation{Seal: k.seal, A: same, B: bad}, 120)
	requireIs(t, err, ErrEvidenceSig)
	// out of the window: the statement is too old (more than the unbonding period)
	old := &Equivocation{Seal: k.seal, A: vote(t, k.sk, message.PrevoteCode, 60, 1, hashA), B: vote(t, k.sk, message.PrevoteCode, 60, 1, hashB)}
	_, _, err = ReportEquivocationB(f.db, f.p, common.Address{1}, old, 60+f.p.UnbondingPeriod+1)
	requireIs(t, err, ErrEvidenceWindow)
	require.Equal(t, before, f.db.storage, "a refused report changes nothing")

	// no jail, no debt: a key of stage B has no staker
	require.Zero(t, JailedUntil(f.db, common.Address{}))
	e, r := Debts(f.db, common.Address{})
	require.Zero(t, e.Sign()+r.Sign())

	// after the settlement the key is deleted and a report finds none
	f.settle(201, 201)
	_, _, err = f.report(1, 201)
	requireIs(t, err, ErrUnknownSeal)

	// not on a stage A chain
	a := newSBFixture(t, 1, 1, 0)
	a.p.StageB = false
	_, _, err = a.report(0, 120)
	requireIs(t, err, ErrNoStageB)
}

// The reporter is paid the fixed report-reward from the pool of the term of the key: at most what the pool holds, and the counters follow.
func TestReportEquivocationBPaysFromThePool(t *testing.T) {
	f := newSBFixture(t, 4, 4, 100)
	f.p.StageBConfig.ReportReward = big.NewInt(30)
	_, paid, err := f.report(0, 120)
	require.NoError(t, err)
	require.Equal(t, int64(30), paid.Int64())
	require.Equal(t, int64(70), RewardPool(f.db, 0).Int64())
	require.Equal(t, int64(70), counter(f.db, cRewards).Int64())

	f.p.StageBConfig.ReportReward = big.NewInt(500)
	_, paid, err = f.report(1, 120)
	require.NoError(t, err)
	require.Equal(t, int64(70), paid.Int64(), "what the pool holds, no more")
	require.Equal(t, int64(0), RewardPool(f.db, 0).Int64())
	require.Equal(t, int64(0), counter(f.db, cRewards).Int64())
	_, paid, err = f.report(2, 120)
	require.NoError(t, err)
	require.Zero(t, paid.Sign(), "an empty pool pays nothing and the report still counts")
	require.True(t, Guilty(f.db, f.keys[2].seal))
}

// The rate of a leaf is at most a hundred percent whatever the parameters say (the config forbids more; the list must hold only what the
// circuits accept, so a bad parameter is a capped rate and not a settlement which cannot finish).
func TestSettleStageBCapsTheSilentRate(t *testing.T) {
	f := newSBFixture(t, 4, 4, 0, 1)
	f.p.SilentBps = 20000
	f.settle(201, 201)
	require.Equal(t, uint64(1), f.verd().JudgedCount())
	r, _ := f.verd().Record(0, 1)
	require.Equal(t, uint64(bps), r.Rate)
}

// A deposit in the thousand blocks of a settlement raises Shielded: the end of the settlement still cannot fail on a number, and what the
// keys did not take goes back from Shielded to the pool.
func TestSettleStageBDepositsDuringTheSettlementAndTheReserveGoesBack(t *testing.T) {
	f := newSBFixture(t, 130, 130, 1300)
	f.settle(201, 201)
	require.Equal(t, int64(1300), f.shielded().Int64())
	// a deposit takes Shielded to its limit while the list is open
	max := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 96), big.NewInt(1))
	require.NoError(t, stageb.NewCounters(stageb.NewStateStorage(f.db, Address)).AddShielded(new(big.Int).Sub(max, f.shielded())))
	// half of the keys went silent after the start (cannot happen with frozen counts: the test sets them): the reserve is not all taken
	for i := 65; i < 130; i++ {
		writePart(f.db, f.keys[i].seal, part{missed: 10, seated: 10})
	}
	f.settle(202, 203)
	require.Equal(t, uint64(1), f.verd().JudgedCount(), "the end does not fail on a number")
	var given int64
	for i := uint64(0); i < 130; i++ {
		r, _ := f.verd().Record(0, i)
		given += r.Reward.Int64()
	}
	require.Equal(t, int64(650), given, "65 active keys of 10")
	back := int64(1300) - given
	require.Equal(t, back, counter(f.db, cRewards).Int64(), "the rest of the reserve is back in the counter of the pools")
	require.Equal(t, RewardPool(f.db, 1).Int64(), counter(f.db, cRewards).Int64(), "and in the pool of the next term")
	require.Equal(t, new(big.Int).Sub(max, big.NewInt(back)).String(), f.shielded().String())
}

// While a settlement of more than one block is open, its reserve is in Shielded and still in the pool of the term (the pool is cleared by the
// block which ends the settlement): a sum of the notes and the pools counts it twice, and a sum which takes `SettlementReserve` out of the
// pools is the coin of the chain at every block. The counter of the pools is the sum of the pools less the reserve while it is open.
func TestSettlementReserveIsInTheNotesAndInThePoolUntilTheEnd(t *testing.T) {
	f := newSBFixture(t, 130, 130, 1300) // 130 keys: three blocks of settlement (a chunk is 64)
	pools := func() *big.Int {
		sum := new(big.Int)
		for k := uint64(0); k <= 2; k++ {
			sum.Add(sum, RewardPool(f.db, k))
		}
		return sum
	}
	coin := func() *big.Int { // the coin of the notes and the pools, counted once
		c := new(big.Int).Add(f.shielded(), pools())
		return c.Sub(c, SettlementReserve(f.db))
	}
	total := new(big.Int).Set(coin())
	require.Equal(t, int64(1300), total.Int64())
	require.Zero(t, SettlementReserve(f.db).Sign(), "no settlement is open")

	f.settle(201, 201) // the start and the first chunk of 64 keys
	require.Equal(t, int64(1300), SettlementReserve(f.db).Int64(), "the reserve of the reward of 130 keys of 10")
	naive := new(big.Int).Add(f.shielded(), pools())
	require.Equal(t, int64(2600), naive.Int64(), "the reserve is in the notes and in the pool: twice")
	require.Equal(t, total.String(), coin().String(), "taken out once, the sum is the coin of the chain")
	require.Equal(t, new(big.Int).Sub(pools(), SettlementReserve(f.db)).String(), counter(f.db, cRewards).String(), "the counter of the pools is the pools less the reserve")

	f.settle(202, 202) // the second chunk: still open
	require.Equal(t, uint64(0), f.verd().JudgedCount(), "the term is not judged yet")
	require.Equal(t, total.String(), coin().String())

	f.settle(203, 203) // the end
	require.Equal(t, uint64(1), f.verd().JudgedCount())
	require.Zero(t, SettlementReserve(f.db).Sign(), "closed")
	require.Equal(t, total.String(), coin().String())
	require.Equal(t, pools().String(), counter(f.db, cRewards).String(), "closed: the counter is the sum of the pools")
}

// The keys of a term which stays the committee after its term (stage B has no later committee yet) are measured in their own term only:
// their counts do not move while the term is settled, so the verdict does not depend on the position of the key in the list, and a
// deleted key does not come back.
func TestStageBKeysAreMeasuredInTheirTermOnly(t *testing.T) {
	f := newSBFixture(t, 4, 4, 400)
	seals := []common.Address{f.keys[0].seal, f.keys[1].seal, f.keys[2].seal, f.keys[3].seal}
	m0, s0, _ := Participation(f.db, seals[0])
	require.Equal(t, [2]uint64{0, 10}, [2]uint64{m0, s0})
	// the term 1 begins (block 101): the same committee stays, all absent
	for h := uint64(101); h <= 110; h++ {
		Measure(f.db, f.p, h, seals, func(int) bool { return false })
	}
	FoldEpoch(f.db, f.p, 110, seals)
	for i, s := range seals {
		m, st, pend := Participation(f.db, s)
		require.Equal(t, [3]uint64{0, 10, 0}, [3]uint64{m, st, pend}, "key %d of the term 0 is not measured in the term 1", i)
	}
	require.Equal(t, uint64(0), Eligible(f.db, 1), "no key serves the term 1")
	require.Equal(t, uint64(4), Eligible(f.db, 0))
	// after the settlement of the term 0 the keys are gone and no fold brings their counts back
	f.settle(201, 201)
	require.Equal(t, uint64(1), f.verd().JudgedCount())
	for h := uint64(202); h <= 210; h++ {
		Measure(f.db, f.p, h, seals, func(int) bool { return false })
	}
	FoldEpoch(f.db, f.p, 210, seals)
	for i, s := range seals {
		require.Equal(t, part{}, readPart(f.db, s), "key %d", i)
	}
	require.Equal(t, uint64(0), Eligible(f.db, 2))
	// stage A is as it was: a member is measured whatever its term
	a := newSBFixture(t, 2, 2, 0)
	a.p.StageB = false
	for h := uint64(101); h <= 104; h++ {
		Measure(a.db, a.p, h, []common.Address{a.keys[0].seal}, func(int) bool { return false })
	}
	_, _, pend := Participation(a.db, a.keys[0].seal)
	require.Equal(t, uint64(4), pend)
}

// A report is accepted up to the last block of the evidence window of the term and not in the block after it, in which the settlement
// starts (the settlement can never run over a report).
func TestReportEquivocationBWindowEndsWhereTheSettlementStarts(t *testing.T) {
	f := newSBFixture(t, 2, 2, 100)
	k := f.keys[0]
	at := func(h uint64) error {
		ev := &Equivocation{Seal: k.seal, A: vote(t, k.sk, message.PrevoteCode, 100, 0, hashA), B: vote(t, k.sk, message.PrevoteCode, 100, 0, hashB)}
		_, _, err := ReportEquivocationB(f.db, f.p, common.Address{0xee}, ev, h)
		return err
	}
	end := f.p.EvidenceEnd(0)
	require.Equal(t, uint64(200), end)
	requireIs(t, at(end+1), ErrEvidenceWindow)
	require.NoError(t, SettleStageB(f.db, f.p, end), "no settlement in the last block of the window")
	require.Equal(t, uint64(0), f.verd().Count(0))
	require.NoError(t, at(end))
	f.settle(end+1, end+1)
	r, _ := f.verd().Record(0, 0)
	require.Equal(t, uint64(1000), r.Rate, "the report of the last block is in the list")
}

// The cursor is state: a node which stops in the middle of a settlement and starts again from the committed state ends with the same list.
func TestSettleStageBResumesFromCommittedState(t *testing.T) {
	f := newSBFixture(t, 130, 130, 1300)
	whole := &sbFixture{t: t, db: newMem(), p: f.p, keys: f.keys}
	for k, v := range f.db.storage {
		whole.db.storage[k] = v
	}
	whole.settle(201, 203)
	f.settle(201, 201)
	// "restart": a new state from the stored words, nothing else
	again := &sbFixture{t: t, db: newMem(), p: f.p, keys: f.keys}
	for k, v := range f.db.storage {
		again.db.storage[k] = v
	}
	again.settle(202, 203)
	require.Equal(t, whole.db.storage, again.db.storage)
}

// A chain must not halt on a number: if the counters disagree (they cannot) the settlement ends all the same, with what it can back.
func TestSettleStageBEndsWhenTheCountersDisagree(t *testing.T) {
	// the pool counter holds less than the pool: the term pays no reward
	f := newSBFixture(t, 4, 4, 1000)
	f.db.SetState(Address, slot(kCounter, common.Hash{}, cRewards), hashOfBig(big.NewInt(10)))
	f.settle(201, 201)
	require.Equal(t, uint64(1), f.verd().JudgedCount())
	for i := uint64(0); i < 4; i++ {
		r, _ := f.verd().Record(0, i)
		require.Zero(t, r.Reward.Sign())
	}
	require.Equal(t, int64(10), counter(f.db, cRewards).Int64(), "not touched")
	require.Equal(t, int64(1000), RewardPool(f.db, 1).Int64())

	// Shielded holds less than the reserve to give back (notes took coin they should not have): what is there is returned
	g := newSBFixture(t, 130, 130, 1300)
	g.settle(201, 201)
	for i := 65; i < 130; i++ {
		writePart(g.db, g.keys[i].seal, part{missed: 10, seated: 10})
	}
	require.NoError(t, stageb.NewCounters(stageb.NewStateStorage(g.db, Address)).SubShielded(big.NewInt(1200)))
	g.settle(202, 203)
	require.Equal(t, uint64(1), g.verd().JudgedCount(), "the settlement ends")
	require.Equal(t, int64(0), g.shielded().Int64())
	require.Equal(t, int64(100), counter(g.db, cRewards).Int64(), "only the 100 which Shielded still held")
}
