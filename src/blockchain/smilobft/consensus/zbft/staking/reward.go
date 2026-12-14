package staking

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
)

// The reward pool of a chain with terms: a part of the fees of each block (RewardShareBps) is set aside in the staking account, in the
// pool of the term of the block, and is shared at the end of the term between the keys which were active (reward.go, settle.go). The
// coin only moves: nothing is minted. The share is taken where the fee is credited (core/state_transition.go), because the staker which
// proposed the block can spend the fee in the same block.

const (
	kRewardPool = 29 // term -> the coin of the fees set aside for the keys of the term, not shared out yet
	kKeyReward  = 33 // staker -> the reward of its active keys which it has not claimed
)

// KeyReward is what the staker has earned with its active keys and has not claimed.
func KeyReward(db StateDB, staker common.Address) *big.Int {
	return db.GetState(Address, slot(kKeyReward, addrHash(staker), 0)).Big()
}

// RewardsOn reports whether a share of the fees is set aside for the keys: it needs terms (the keys of a term are who gets it).
func (p *Params) RewardsOn() bool { return p.TermLength > 0 && p.RewardShareBps > 0 }

// FeeShare is the part of a fee which goes to the pool (nil when rewards are off).
func (p *Params) FeeShare(fee *big.Int) *big.Int {
	if !p.RewardsOn() || fee.Sign() <= 0 {
		return new(big.Int)
	}
	share := new(big.Int).Mul(fee, new(big.Int).SetUint64(p.RewardShareBps))
	return share.Div(share, big.NewInt(bps))
}

// RewardPool is the coin set aside for the keys of the term and not shared out yet.
func RewardPool(db StateDB, term uint64) *big.Int {
	return db.GetState(Address, slot(kRewardPool, hashOfU64(term), 0)).Big()
}

// AddToRewardPool adds the share of a fee of the block at height to the pool of its term. The coin itself is credited to the
// staking account by the caller.
func AddToRewardPool(db StateDB, p *Params, height uint64, share *big.Int) {
	if share.Sign() <= 0 {
		return
	}
	setRewardPool(db, p.TermOf(height), new(big.Int).Add(RewardPool(db, p.TermOf(height)), share))
	addCounter(db, cRewards, share)
}

func setRewardPool(db StateDB, term uint64, v *big.Int) {
	db.SetState(Address, slot(kRewardPool, hashOfU64(term), 0), common.BigToHash(v))
}

// reportReward pays the reporter of an equivocation from the fees set aside for the keys, not from the penalty: its share (`reporter-share-bps`)
// of the penalty, as much as the pool of the term of the guilty key holds (the term whose keys have not been settled: a report is accepted
// only until the end of the evidence window of the term, and the settlement of a term starts after it). The coin moves from the pool of
// the term to the pool of the reporters and is credited to the reporter, so the credit is backed at once. What the pool does not hold is not
// paid: a chain which sets the fees aside and has no fees (`isGasRefunded` true) pays no reporter.
func reportReward(db StateDB, p *Params, reporter common.Address, term uint64, penalty *big.Int) {
	want := new(big.Int).Mul(penalty, new(big.Int).SetUint64(p.ReporterShareBps))
	want.Div(want, big.NewInt(bps))
	paid := new(big.Int).Set(want)
	if pool := RewardPool(db, term); pool.Cmp(paid) < 0 {
		paid.Set(pool)
	}
	if rewards := counter(db, cRewards); rewards.Cmp(paid) < 0 {
		paid.Set(rewards) // the counters never disagree; this is a guard, not a path
	}
	if paid.Sign() <= 0 {
		return
	}
	setRewardPool(db, term, new(big.Int).Sub(RewardPool(db, term), paid))
	_ = subCounter(db, cRewards, paid) // cannot fail: paid is at most the counter (above)
	addCounter(db, cPool, paid)
	db.SetState(Address, slot(kCredit, addrHash(reporter), 0), hashOfBig(new(big.Int).Add(Credit(db, reporter), paid)))
	addCounter(db, cCredit, paid)
}
