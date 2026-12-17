package staking

import (
	"errors"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
)

// The report of an equivocation on a stage B chain (docs/zbft-stage-b.md, "Verdicts"). The evidence is the one of stage A and is
// checked the same way (CheckEvidence); what the chain does with it is not: a key has no staker, so there is no debt, no jail and no
// seat to burn. The key gets the rate of its guilt, which the settlement writes into the verdict list of its term, and the seat which
// holds the key pays it when it next moves. The reporter is paid `report-reward`, a fixed amount, from the pool of the term of the key
// (the chain cannot see the penalty, so it cannot pay a share of it).

var ErrNoStageB = errors.New("staking: the chain is not a stage B chain")

// ReportEquivocationB checks the evidence and marks the key guilty. It returns the rate of the key, and what the reporter is paid (the
// caller moves the coin from the account to the reporter; the counters here are already settled). The rate of a key is the base rate
// plus the correlation for each key of the term reported before it (at most maxCorrelated-1 of them), at most a hundred percent: the
// sum of the rates of n keys is the same in any order of the reports.
func ReportEquivocationB(db StateDB, p *Params, reporter common.Address, e *Equivocation, height uint64) (uint64, *big.Int, error) {
	if !p.StageB || p.StageBConfig == nil {
		return 0, nil, ErrNoStageB
	}
	key, err := CheckEvidence(db, p, e, height)
	if err != nil {
		return 0, nil, err
	}
	if Guilty(db, e.Seal) {
		return 0, nil, ErrAlreadyGuilty
	}
	rate := markGuiltyB(db, p, e.Seal, key.Term, p.SlashEquivocationBps)
	return rate, payReportRewardB(db, p, key.Term), nil
}

// markGuiltyB marks a key of a stage B chain guilty with the rate of its guilt: `base` (the rate of its kind of fault: an equivocation, a
// breach of a rule of the paper) plus the correlation for each key of the term reported before it (at most maxCorrelated-1 of them), at most
// a hundred percent. The word of the key holds the rate plus one (stage A writes 1 there, which the settlement of stage B reads as rate 0:
// punish is never called on a stage B chain). The caller has checked that the key is not guilty. The sum of the rates of n keys is the
// same in any order of the reports when they have one base; with two bases the key reported later pays the correlation of the earlier ones.
func markGuiltyB(db StateDB, p *Params, seal common.Address, term uint64, base uint64) uint64 {
	Init(db)
	before := GuiltyInTerm(db, term)
	counted := before
	if counted > maxCorrelated-1 {
		counted = maxCorrelated - 1
	}
	rate := base + counted*p.SlashCorrelationBps
	if rate > bps {
		rate = bps
	}
	db.SetState(Address, slot(kGuilty, addrHash(seal), 0), hashOfU64(rate+1))
	db.SetState(Address, slot(kGuiltyCount, common.Hash{}, term), hashOfU64(before+1))
	return rate
}

// payReportRewardB is what the reporter of a fault is paid on a stage B chain: `report-reward`, as much as the pool of the term of the guilty
// key holds. The coin leaves the pool and the counter of the pools; the caller moves it to the reporter (the counters here are settled).
func payReportRewardB(db StateDB, p *Params, term uint64) *big.Int {
	paid := new(big.Int)
	if want := p.StageBConfig.ReportReward; want != nil && want.Sign() > 0 {
		paid.Set(want)
		if pool := RewardPool(db, term); pool.Cmp(paid) < 0 {
			paid.Set(pool)
		}
		if rewards := counter(db, cRewards); rewards.Cmp(paid) < 0 {
			paid.Set(rewards) // the counters never disagree: a guard, not a path
		}
		if paid.Sign() > 0 {
			setRewardPool(db, term, new(big.Int).Sub(RewardPool(db, term), paid))
			_ = subCounter(db, cRewards, paid) // cannot fail: paid is at most the counter
		}
	}
	return paid
}
