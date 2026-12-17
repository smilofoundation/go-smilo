package staking

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// On a chain which sets the fees aside the reporter is paid from the fees of the term of the guilty key, not from the penalty.

func feeParams() *Params {
	p := *slashParams
	p.RewardShareBps = 5000
	return &p
}

// every counter of the coin in the account
func coinInAccount(db StateDB) int64 {
	return sumCounters(db) + counter(db, cRewards).Int64() + counter(db, cKeyRewards).Int64()
}

func feeReport(t *testing.T, f *evFixture, p *Params, reporter common.Address, height uint64) *big.Int {
	at := uint64(5) // the height of the two votes: in the term 0 and not older than the unbonding period
	if height > 100 {
		at = 100
	}
	ev := &Equivocation{Seal: f.seal, A: vote(t, f.bk, message.PrevoteCode, at, 1, hashA), B: vote(t, f.bk, message.PrevoteCode, at, 1, hashB)}
	penalty, err := ReportEquivocation(f.db, p, reporter, ev, height)
	require.NoError(t, err)
	return penalty
}

func TestTheReporterIsPaidFromTheFees(t *testing.T) {
	p := feeParams()
	f := newEvFixture(t)
	reporter := common.Address{0xee}
	AddToRewardPool(f.db, p, 5, big.NewInt(1000)) // the fees of term 0 (the coin is in the account: not modelled here)
	before := coinInAccount(f.db)
	require.Equal(t, int64(300), feeReport(t, f, p, reporter, 10).Int64())
	require.Equal(t, int64(30), Credit(f.db, reporter).Int64(), "10% of the penalty")
	require.Equal(t, int64(970), RewardPool(f.db, 0).Int64(), "taken from the fees of the term")
	require.Equal(t, int64(970), counter(f.db, cRewards).Int64())
	require.Equal(t, int64(30), Pool(f.db).Int64(), "backed at once")
	require.Equal(t, before, coinInAccount(f.db), "the coin only moved")
	// the reporter is paid in full at once, before any penalty is burned
	paid, _, err := Claim(f.db, p, reporter, 20)
	require.NoError(t, err)
	require.Equal(t, int64(30), paid.Int64())
	require.Zero(t, Pool(f.db).Sign())
	require.Zero(t, Credit(f.db, reporter).Sign())
}

func TestTheReporterGetsWhatThePoolHolds(t *testing.T) {
	p := feeParams()
	f := newEvFixture(t)
	reporter := common.Address{0xee}
	AddToRewardPool(f.db, p, 5, big.NewInt(20))
	feeReport(t, f, p, reporter, 10)
	require.Equal(t, int64(20), Credit(f.db, reporter).Int64(), "the share is 30, the pool had 20")
	require.Zero(t, RewardPool(f.db, 0).Sign())
	require.Zero(t, counter(f.db, cRewards).Sign())
	require.Equal(t, int64(20), Pool(f.db).Int64())
}

func TestNoFeesNoReward(t *testing.T) {
	p := feeParams()
	f := newEvFixture(t)
	reporter := common.Address{0xee}
	feeReport(t, f, p, reporter, 10)
	require.Zero(t, Credit(f.db, reporter).Sign(), "a chain which sets the fees aside and has none pays no reporter")
	require.Zero(t, Pool(f.db).Sign())
	require.Zero(t, counter(f.db, cCredit).Sign())
}

// A report after the end of the term is paid from the fees of the term of the key: that pool has not been shared (the settlement of a term
// starts after its evidence window), and the pool of the term of the block is not touched.
func TestTheReporterIsPaidFromThePoolOfTheTermOfTheKey(t *testing.T) {
	p := feeParams()
	f := newEvFixture(t)
	reporter := common.Address{0xee}
	AddToRewardPool(f.db, p, 5, big.NewInt(1000))   // term 0
	AddToRewardPool(f.db, p, 105, big.NewInt(1000)) // term 1
	require.Less(t, uint64(150), p.EvidenceEnd(0))
	feeReport(t, f, p, reporter, 150) // the block is in term 1, the key is of term 0
	require.Equal(t, int64(970), RewardPool(f.db, 0).Int64())
	require.Equal(t, int64(1000), RewardPool(f.db, 1).Int64())
}

// The penalty is all burned, nothing of it goes to the reporters when they are paid from the fees.
func TestThePenaltyIsAllBurnedWhenTheFeesPayTheReporter(t *testing.T) {
	p := feeParams()
	f := newEvFixture(t)
	reporter := common.Address{0xee}
	AddToRewardPool(f.db, p, 5, big.NewInt(1000))
	feeReport(t, f, p, reporter, 10)
	require.NoError(t, Unbond(f.db, p, f.staker.addr, 3, 12))
	f.db.SetState(Address, slot(kPrune, common.Hash{}, 0), hashOfU64(1)) // the keys of the term 0 are settled (a chain which sets the fees aside holds the claim until then)
	_, _, err := Claim(f.db, p, f.staker.addr, p.EvidenceEnd(0)+1)
	require.NoError(t, err)
	require.Equal(t, int64(300), counter(f.db, cBurned).Int64(), "all of the debt")
	require.Equal(t, int64(30), Pool(f.db).Int64(), "only what the reporter was paid and has not claimed")
}

// A reporter's claim does not take the reward of the keys.
func TestTheReportersClaimLeavesTheKeyRewards(t *testing.T) {
	p := feeParams()
	f := newEvFixture(t)
	reporter := common.Address{0xee}
	AddToRewardPool(f.db, p, 5, big.NewInt(1000))
	feeReport(t, f, p, reporter, 10)
	addCounter(f.db, cKeyRewards, big.NewInt(500)) // earned by keys, not claimed
	_, _, err := Claim(f.db, p, reporter, 20)
	require.NoError(t, err)
	require.Equal(t, int64(500), counter(f.db, cKeyRewards).Int64())
}

// The credit is backed and counted: on a chain which pays from the fees the pool of the reporters and the credits are the same sum.
func TestTheCreditsAreTheReportersPool(t *testing.T) {
	p := feeParams()
	f := newEvFixture(t)
	AddToRewardPool(f.db, p, 5, big.NewInt(1000))
	feeReport(t, f, p, common.Address{0xee}, 10)
	require.Equal(t, int64(30), counter(f.db, cCredit).Int64())
	require.Equal(t, counter(f.db, cCredit).Int64(), counter(f.db, cPool).Int64())
}

// A staker which reports itself can not keep both the reward and the debt: the claim pays the debt first and burns what it takes.
func TestAStakerWhichReportsItselfPaysItsDebtOutOfTheReward(t *testing.T) {
	p := feeParams()
	f := newEvFixture(t)
	AddToRewardPool(f.db, p, 5, big.NewInt(1000))
	feeReport(t, f, p, f.staker.addr, 10) // penalty 300, a debt under a seat; the reward is 30
	paid, taken, err := Claim(f.db, p, f.staker.addr, 20)
	require.NoError(t, err, "the claim consumed the credit: it is not 'nothing to claim'")
	require.Zero(t, paid.Sign(), "all of the reward went to the debt")
	require.Zero(t, taken)
	e, _ := Debts(f.db, f.staker.addr)
	require.Equal(t, int64(270), e.Int64())
	require.Equal(t, int64(30), counter(f.db, cBurned).Int64())
	require.Zero(t, Credit(f.db, f.staker.addr).Sign())
	require.Zero(t, Pool(f.db).Sign())
	_, _, err = Claim(f.db, p, f.staker.addr, 21)
	require.True(t, err == ErrNothingToClaim)
}

// A key of a term after the first is paid from the pool of its own term, and a report in the last block of its window is accepted.
func TestTheReportOfAKeyOfALaterTermAtTheEdgeOfTheWindow(t *testing.T) {
	p := feeParams()
	f := newEvFixture(t)
	bk, err := blst.RandKey()
	require.NoError(t, err)
	seal := common.Address{0x77}
	addTermKey(f.db, f.staker.addr, 1, seal, bk.PublicKey().Marshal())
	AddToRewardPool(f.db, p, 5, big.NewInt(1000))   // term 0
	AddToRewardPool(f.db, p, 105, big.NewInt(1000)) // term 1
	AddToRewardPool(f.db, p, 205, big.NewInt(1000)) // term 2
	ev := &Equivocation{Seal: seal, A: vote(t, bk, message.PrevoteCode, 200, 0, hashA), B: vote(t, bk, message.PrevoteCode, 200, 0, hashB)}
	_, err = ReportEquivocation(f.db, p, common.Address{0xee}, ev, p.EvidenceEnd(1)) // the last block in which it is accepted: in the term 3
	require.NoError(t, err)
	require.Equal(t, int64(1000), RewardPool(f.db, 0).Int64())
	require.Equal(t, int64(970), RewardPool(f.db, 1).Int64(), "the pool of the term of the key")
	require.Equal(t, int64(1000), RewardPool(f.db, 2).Int64())
}

// A reporter is paid at most what the pool of the term of the key holds, even when the pools of the other terms hold more: the total of the
// pools (`cRewards`) is not the limit. Without the cap the pool of the term goes below zero (the state keeps its absolute value).
func TestTheReporterIsPaidNoMoreThanThePoolOfTheTermOfTheKey(t *testing.T) {
	p := feeParams()
	f := newEvFixture(t)
	reporter := common.Address{0xee}
	AddToRewardPool(f.db, p, 5, big.NewInt(20))     // term 0: less than the share (30)
	AddToRewardPool(f.db, p, 105, big.NewInt(1000)) // term 1: more than enough
	before := coinInAccount(f.db)
	feeReport(t, f, p, reporter, 10) // a key of the term 0
	require.Equal(t, int64(20), Credit(f.db, reporter).Int64(), "what the pool of the term 0 held")
	require.Zero(t, RewardPool(f.db, 0).Sign())
	require.Equal(t, int64(1000), RewardPool(f.db, 1).Int64(), "the pool of the other term is not touched")
	require.Equal(t, int64(1000), counter(f.db, cRewards).Int64(), "the sum of the pools")
	require.Equal(t, int64(20), counter(f.db, cPool).Int64())
	require.Equal(t, int64(20), counter(f.db, cCredit).Int64())
	require.Equal(t, before, coinInAccount(f.db), "the coin only moved")
}

// A chain which does not set the fees aside pays the reporter from the penalty and never touches the pools of the terms.
func TestAChainWithoutRewardsLeavesThePoolsToTheKeys(t *testing.T) {
	p := *slashParams
	require.False(t, p.RewardsOn())
	f := newEvFixture(t)
	AddToRewardPool(f.db, &p, 5, big.NewInt(1000)) // the pool exists in the state; the report must not take from it
	feeReport(t, f, &p, common.Address{0xee}, 10)
	require.Equal(t, int64(1000), RewardPool(f.db, 0).Int64())
	require.Equal(t, int64(1000), counter(f.db, cRewards).Int64())
}

// A window longer than a term (unbonding period 250, terms of 100 blocks) is not a fault of the config: the keys of a term are kept until the
// end of their own window, one term after another, and evidence against each is accepted until then and not after. (Stage A does not tie the
// window to the length of a term; stage B does, in `params`.)
func TestAnEvidenceWindowLongerThanATermKeepsTheKeysOfEachTermUntilItsOwnEnd(t *testing.T) {
	p := feeParams()
	p.UnbondingPeriod = 250
	require.Equal(t, uint64(350), p.EvidenceEnd(0))
	require.Equal(t, uint64(450), p.EvidenceEnd(1))
	reporter := common.Address{0xee}

	// the last block of the window of the term 0 takes a statement of its last block, the next one does not
	for _, c := range []struct {
		height uint64
		ok     bool
	}{{350, true}, {351, false}} {
		f := newEvFixture(t)
		AddToRewardPool(f.db, p, 5, big.NewInt(1000))
		ev := &Equivocation{Seal: f.seal, A: vote(t, f.bk, message.PrevoteCode, 100, 1, hashA), B: vote(t, f.bk, message.PrevoteCode, 100, 1, hashB)}
		_, err := ReportEquivocation(f.db, p, reporter, ev, c.height)
		if c.ok {
			require.NoError(t, err, "block %d", c.height)
		} else {
			requireIs(t, err, ErrEvidenceWindow)
			require.False(t, Guilty(f.db, f.seal))
		}
	}

	// the keys of the term 0 are deleted when their window closes, the keys of the term 1 stay and can be reported and paid
	f := newEvFixture(t)
	bk1, err := blst.RandKey()
	require.NoError(t, err)
	seal1 := common.Address{0x78}
	addTermKey(f.db, f.staker.addr, 1, seal1, bk1.PublicKey().Marshal())
	AddToRewardPool(f.db, p, 5, big.NewInt(1000))   // term 0
	AddToRewardPool(f.db, p, 105, big.NewInt(1000)) // term 1
	PruneKeys(f.db, p, 350)
	require.Equal(t, uint64(0), KeysPruned(f.db), "the window of the term 0 is open at 350")
	PruneKeys(f.db, p, 351)
	require.Equal(t, uint64(1), KeysPruned(f.db))
	_, ok := SealOwner(f.db, f.seal)
	require.False(t, ok, "the key of the term 0 is deleted")
	_, ok = SealOwner(f.db, seal1)
	require.True(t, ok, "the key of the term 1 stays: its window ends at 450")
	ev := &Equivocation{Seal: seal1, A: vote(t, bk1, message.PrevoteCode, 150, 1, hashA), B: vote(t, bk1, message.PrevoteCode, 150, 1, hashB)}
	_, err = ReportEquivocation(f.db, p, reporter, ev, 400)
	require.NoError(t, err)
	require.Equal(t, int64(30), Credit(f.db, reporter).Int64())
	// the settlement of the term 0 (started by the block 351) had no key to pay: its pool is carried to the term 1, where the report is paid from
	require.Zero(t, RewardPool(f.db, 0).Sign(), "carried to the term 1")
	require.Equal(t, int64(1970), RewardPool(f.db, 1).Int64(), "1000 + 1000 carried, minus the 30 of the reporter, paid from the pool of the term of the key")
	require.Equal(t, int64(1970), counter(f.db, cRewards).Int64())
}
