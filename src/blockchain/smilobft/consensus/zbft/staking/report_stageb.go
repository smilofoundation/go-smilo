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
	Init(db)
	before := GuiltyInTerm(db, key.Term)
	counted := before
	if counted > maxCorrelated-1 {
		counted = maxCorrelated - 1
	}
	rate := p.SlashEquivocationBps + counted*p.SlashCorrelationBps
	if rate > bps {
		rate = bps
	}
	db.SetState(Address, slot(kGuilty, addrHash(e.Seal), 0), hashOfU64(rate+1))
	db.SetState(Address, slot(kGuiltyCount, common.Hash{}, key.Term), hashOfU64(before+1))
	paid := new(big.Int)
	if want := p.StageBConfig.ReportReward; want != nil && want.Sign() > 0 {
		paid.Set(want)
		if pool := RewardPool(db, key.Term); pool.Cmp(paid) < 0 {
			paid.Set(pool)
		}
		if rewards := counter(db, cRewards); rewards.Cmp(paid) < 0 {
			paid.Set(rewards) // the counters never disagree: a guard, not a path
		}
		if paid.Sign() > 0 {
			setRewardPool(db, key.Term, new(big.Int).Sub(RewardPool(db, key.Term), paid))
			_ = subCounter(db, cRewards, paid) // cannot fail: paid is at most the counter
		}
	}
	return rate, paid, nil
}
