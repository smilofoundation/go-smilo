package staking

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

// rewardFixture has n stakers with three seats each and a term 0 key for each (seals sealsOf(n)), a pool of the term and a measure of 10
// blocks in which the keys of the `silent` indexes are absent in `missed` of them.
type rewardFixture struct {
	db      *memState
	p       *Params
	stakers []actor
	seals   []common.Address
}

func newRewardFixture(t *testing.T, n int, pool int64, silent []int, missed int) *rewardFixture {
	f := &rewardFixture{db: newMem(), p: partParams(), seals: sealsOf(n)}
	for i := 0; i < n; i++ {
		a := newActor(t, i)
		require.NoError(t, a.bond(t, f.db, f.p, 3))
		f.stakers = append(f.stakers, a)
		bls := make([]byte, 48)
		bls[0], bls[1] = 0xb1, byte(i)
		addTermKey(f.db, a.addr, 0, f.seals[i], bls)
	}
	// the fees of the term: the coin is in the account (not modelled here), the pool and its counter say so
	AddToRewardPool(f.db, f.p, 5, big.NewInt(pool))
	isSilent := map[int]bool{}
	for _, i := range silent {
		isSilent[i] = true
	}
	for h := uint64(1); h <= 10; h++ {
		miss := int(h) <= missed
		Measure(f.db, f.p, h, f.seals, func(i int) bool { return !(miss && isSilent[i]) })
	}
	FoldEpoch(f.db, f.p, 10, f.seals)
	return f
}

// the term 0 window closes at EvidenceEnd(0) = 200: the settlement is at 201 and after
func (f *rewardFixture) settle(upTo uint64) {
	for h := uint64(201); h <= upTo; h++ {
		PruneKeys(f.db, f.p, h)
	}
}

// The reward of a term is shared equally between its active keys, the staker of a silent key owes the penalty, the rest of the pool
// goes to the pool of the next term, and the coin only moves.
func TestSettlementPaysTheActiveKeysAndFinesTheSilentOne(t *testing.T) {
	f := newRewardFixture(t, 4, 1000, []int{3}, 8)
	require.Equal(t, uint64(3), Eligible(f.db, 0))
	require.Equal(t, int64(1000), counter(f.db, cRewards).Int64())

	f.settle(201)
	for i := 0; i < 3; i++ {
		require.Equal(t, int64(333), KeyReward(f.db, f.stakers[i].addr).Int64(), "staker %d", i)
	}
	require.Equal(t, int64(0), KeyReward(f.db, f.stakers[3].addr).Int64(), "the silent key gets no reward")
	// the penalty is 5% of the coin of a seat: 50 of 1000, less than a seat, so it stays a debt
	require.Equal(t, int64(50), SilentDebt(f.db, f.stakers[3].addr).Int64())
	require.Equal(t, int64(0), SilentDebt(f.db, f.stakers[0].addr).Int64())
	// 1000 = 3 * 333 + 1: the rest is the pool of the next term
	require.Equal(t, int64(0), RewardPool(f.db, 0).Int64())
	require.Equal(t, int64(1), RewardPool(f.db, 1).Int64())
	require.Equal(t, int64(1), counter(f.db, cRewards).Int64())
	require.Equal(t, int64(999), counter(f.db, cKeyRewards).Int64())
	require.Equal(t, int64(0), counter(f.db, cPool).Int64(), "the reporters' pool is not touched")
	require.Equal(t, int64(0), counter(f.db, cCredit).Int64())
	require.Equal(t, uint64(1), KeysPruned(f.db))
	// the participation words are deleted with the keys
	m, s, p := Participation(f.db, f.seals[3])
	require.Equal(t, [3]uint64{0, 0, 0}, [3]uint64{m, s, p})
	require.Equal(t, uint64(0), Eligible(f.db, 0))

	// a claim pays the reward of the key
	paid, _, err := Claim(f.db, f.p, f.stakers[0].addr, 202)
	require.NoError(t, err)
	require.Equal(t, int64(333), paid.Int64())
	require.Equal(t, int64(666), counter(f.db, cKeyRewards).Int64())
}

// A key which is guilty gets nothing and no silent penalty: its share goes to the next term.
func TestSettlementSkipsAGuiltyKey(t *testing.T) {
	f := newRewardFixture(t, 4, 1000, []int{3}, 8)
	for _, i := range []int{1, 3} { // the key 1 was active, the key 3 is silent: both proved guilty
		f.db.SetState(Address, slot(kGuilty, addrHash(f.seals[i]), 0), hashOfU64(1))
	}
	f.settle(201)
	require.Equal(t, int64(333), KeyReward(f.db, f.stakers[0].addr).Int64())
	require.Equal(t, int64(0), KeyReward(f.db, f.stakers[1].addr).Int64(), "guilty")
	require.Equal(t, int64(333), KeyReward(f.db, f.stakers[2].addr).Int64())
	require.Equal(t, int64(0), SilentDebt(f.db, f.stakers[3].addr).Int64(), "guilty: no silent penalty")
	require.Equal(t, int64(334), RewardPool(f.db, 1).Int64(), "the share of the guilty key and the dust")
}

// A key which was measured in fewer blocks than the minimum sample has no verdict: no reward, no penalty.
func TestSettlementNeedsAMinimumSample(t *testing.T) {
	f := newRewardFixture(t, 4, 1000, []int{0, 1, 2, 3}, 0)
	f.p.MinSample = 11 // 10 blocks were measured
	// the fold already ran with the old minimum: judge again with the new one by recomputing (the verdict is a function of the counts)
	for _, s := range f.seals {
		m, st, _ := Participation(f.db, s)
		j, _ := f.p.Verdict(m, st)
		require.False(t, j)
	}
	db := newMem()
	g := &rewardFixture{db: db, p: f.p, seals: f.seals}
	for i := 0; i < 4; i++ {
		a := newActor(t, i)
		require.NoError(t, a.bond(t, db, g.p, 3))
		g.stakers = append(g.stakers, a)
		addTermKey(db, a.addr, 0, g.seals[i], append([]byte{0xb2, byte(i)}, make([]byte, 46)...))
	}
	AddToRewardPool(db, g.p, 5, big.NewInt(1000))
	for h := uint64(1); h <= 10; h++ {
		Measure(db, g.p, h, g.seals, func(i int) bool { return i != 3 })
	}
	FoldEpoch(db, g.p, 10, g.seals)
	require.Equal(t, uint64(0), Eligible(db, 0))
	g.settle(201)
	for i := 0; i < 4; i++ {
		require.Equal(t, int64(0), KeyReward(db, g.stakers[i].addr).Int64())
		require.Equal(t, int64(0), SilentDebt(db, g.stakers[i].addr).Int64())
	}
	require.Equal(t, int64(1000), RewardPool(db, 1).Int64(), "nobody was judged: the pool goes on")
}

// The keys of a term are settled in chunks, over several blocks, with the same unit for all of them, and the pool is carried once.
func TestSettlementInChunks(t *testing.T) {
	const n = SettleChunk*2 + 5
	f := newRewardFixture(t, n, int64(n)*10+7, nil, 0)
	require.Equal(t, uint64(n), Eligible(f.db, 0))
	f.settle(201)
	require.Equal(t, uint64(0), KeysPruned(f.db), "one chunk of three")
	require.Equal(t, int64(10), KeyReward(f.db, f.stakers[0].addr).Int64())
	require.Equal(t, int64(0), KeyReward(f.db, f.stakers[n-1].addr).Int64(), "not reached yet")
	// more fees arrive in the next term while the first is being settled: they are not in the unit of the first
	f.settle(203)
	require.Equal(t, uint64(1), KeysPruned(f.db))
	for _, i := range []int{0, SettleChunk, n - 1} {
		require.Equal(t, int64(10), KeyReward(f.db, f.stakers[i].addr).Int64(), "staker %d", i)
	}
	require.Equal(t, int64(7), RewardPool(f.db, 1).Int64(), "the dust")
	require.Equal(t, int64(7), counter(f.db, cRewards).Int64())
}

// A staker which unbonds everything cannot claim before its keys are settled, also in the block after the window closes: the
// penalty then finds the stake, and the claim pays what is left of it.
func TestAClaimCannotOutrunTheSettlement(t *testing.T) {
	f := newRewardFixture(t, 5, 0, []int{4}, 8) // five stakers: one may leave and four stay
	silent := f.stakers[4]
	require.NoError(t, Unbond(f.db, f.p, silent.addr, 3, 5)) // every seat; the stake is out of the bonded and in the queue
	// the release is EvidenceEnd(0)+1 = 201: at 201 the entry is due, but the keys are not settled
	_, _, err := Claim(f.db, f.p, silent.addr, 201)
	requireIs(t, err, ErrNothingToClaim)
	f.settle(201) // the key is settled at 201 (one chunk of five)
	require.Equal(t, int64(50), SilentDebt(f.db, silent.addr).Int64())
	paid, taken, err := Claim(f.db, f.p, silent.addr, 202)
	require.NoError(t, err)
	require.Equal(t, uint64(1), taken)
	require.Equal(t, int64(3000-50), paid.Int64(), "the stake less the penalty")
	require.Equal(t, int64(0), SilentDebt(f.db, silent.addr).Int64())
}

// With no rewards configured an unbond has no gate (the rule of the release before).
func TestNoGateWithoutRewards(t *testing.T) {
	db, a, _ := lockFixture(t)
	require.NoError(t, Unbond(db, slashParams, a.addr, 1, 10))
	_, taken, err := Claim(db, slashParams, a.addr, 201)
	require.NoError(t, err)
	require.Equal(t, uint64(1), taken)
}

// A penalty is at most what is left of the stake, and counts the other debts of the staker.
func TestSilentPenaltyIsCappedToTheStake(t *testing.T) {
	f := newRewardFixture(t, 4, 0, []int{3}, 8)
	f.p.SilentBps = 10000 // a whole seat for a silent key
	a := f.stakers[3]
	// two more silent keys of the same staker are not in the fixture; the stake is 3 seats: debts of 2.5 seats already
	f.db.SetState(Address, slot(kDebt, addrHash(a.addr), debtReveal), hashOfBig(big.NewInt(2500)))
	f.settle(201)
	// the room is 3000 - 2500 = 500: the penalty is 500, not 1000
	require.Equal(t, int64(500), SilentDebt(f.db, a.addr).Int64()+int64(0)*1)
}

// With a reward and no penalty (silent-bps 0) a silent key is not paid and not fined.
func TestSilentKeyIsNotPaidWithoutAPenalty(t *testing.T) {
	f := newRewardFixture(t, 4, 900, []int{3}, 8)
	f.p.SilentBps = 0
	f.settle(201)
	require.Equal(t, int64(0), KeyReward(f.db, f.stakers[3].addr).Int64())
	require.Equal(t, int64(0), SilentDebt(f.db, f.stakers[3].addr).Int64())
	require.Equal(t, int64(300), KeyReward(f.db, f.stakers[0].addr).Int64())
}

// A reporter's claim draws on the pool of the burned penalties, never on the rewards of the keys: the reporter has a credit of 900 which
// nothing backs yet, and the three active keys are paid all the same.
func TestAReportersClaimDoesNotTakeTheRewardsOfTheKeys(t *testing.T) {
	f := newRewardFixture(t, 4, 1000, []int{3}, 8)
	f.settle(201)
	reporter := f.stakers[3].addr
	f.db.SetState(Address, slot(kCredit, addrHash(reporter), 0), hashOfBig(big.NewInt(900)))
	addCounter(f.db, cCredit, big.NewInt(900))
	_, _, err := Claim(f.db, f.p, reporter, 202)
	require.True(t, err == ErrNothingToClaim, "the pool of the penalties is empty: nothing is paid, the keys' coin is not touched")
	require.Equal(t, int64(999), counter(f.db, cKeyRewards).Int64())
	for i := 0; i < 3; i++ {
		paid, _, err := Claim(f.db, f.p, f.stakers[i].addr, 203)
		require.NoError(t, err)
		require.Equal(t, int64(333), paid.Int64(), "staker %d", i)
	}
	require.Equal(t, int64(0), counter(f.db, cKeyRewards).Int64())
}

// A staker which stays bonded can not collect rewards and keep a debt of less than a seat: the claim of its reward pays the debt first,
// and what is taken is burned.
func TestTheRewardOfAKeyIsNettedAgainstTheDebts(t *testing.T) {
	f := newRewardFixture(t, 4, 1000, []int{3}, 8)
	f.settle(201)
	s := f.stakers[0].addr
	AddDebt(f.db, f.p, s, debtEquivocation, big.NewInt(100))
	burnedBefore := counter(f.db, cBurned).Int64() + counter(f.db, cPool).Int64()
	paid, _, err := Claim(f.db, f.p, s, 202)
	require.NoError(t, err)
	require.Equal(t, int64(233), paid.Int64(), "333 less the debt of 100")
	require.Equal(t, int64(0), SilentDebt(f.db, s).Int64())
	require.Equal(t, int64(0), debtOf(f.db, s, debtEquivocation).Int64())
	// a part of a burned equivocation penalty is set aside for the reporters (the pool), the rest is burned
	require.Equal(t, int64(100), counter(f.db, cBurned).Int64()+counter(f.db, cPool).Int64()-burnedBefore, "the debt leaves the staker")
	require.Equal(t, int64(666), counter(f.db, cKeyRewards).Int64())
}

// A reward is paid once: the second claim finds nothing, and the counter of the rewards of the keys is the sum of what is not claimed.
func TestARewardIsClaimedOnce(t *testing.T) {
	f := newRewardFixture(t, 4, 1000, []int{3}, 8)
	f.settle(201)
	s := f.stakers[0].addr
	paid, _, err := Claim(f.db, f.p, s, 202)
	require.NoError(t, err)
	require.Equal(t, int64(333), paid.Int64())
	require.Equal(t, int64(0), KeyReward(f.db, s).Int64())
	_, _, err = Claim(f.db, f.p, s, 203)
	require.True(t, err == ErrNothingToClaim, "the second claim finds nothing: %v", err)
	require.Equal(t, int64(666), counter(f.db, cKeyRewards).Int64())
}
