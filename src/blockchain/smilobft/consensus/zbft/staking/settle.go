package staking

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
)

// The settlement of a term, when its evidence window is closed (it runs inside PruneKeys, in the same chunk and before the record of the key
// is deleted, because the staker of the key is read from it): each key which was active gets a reward, the same for every one, and each
// key which was silent costs its staker a penalty. A key which was proved guilty gets nothing and no silent penalty (it has its own).
//
//	unit     = pool of the term / the keys which were active at the last fold of the term   (fixed when the term starts to settle)
//	active   the staker gets unit (credit, claimed with the claim operation, paid from the pool of the staking account)
//	silent   the staker owes SilentBps of the coin of a seat (burned), at most what is left of its stake
//	the rest of the pool (the shares of the guilty keys, the dust of the division, a term in which nobody was active) goes to the pool of the
//	next term, so no coin is lost and none is created.

// SettleChunk is how many keys of a term are settled in a block (a key costs reads of its participation, its stake and its debts).
const SettleChunk = 64

const (
	slotUnit        = 3 // kPrune slot: the reward of each active key of the term being settled
	slotDistributed = 4 // kPrune slot: what was paid of the pool of the term being settled
)

func startSettlement(db StateDB, term uint64) {
	pool, eligible := RewardPool(db, term), Eligible(db, term)
	unit := new(big.Int)
	if eligible > 0 {
		unit.Div(pool, new(big.Int).SetUint64(eligible))
	}
	db.SetState(Address, slot(kPrune, common.Hash{}, slotUnit), hashOfBig(unit))
	db.SetState(Address, slot(kPrune, common.Hash{}, slotDistributed), common.Hash{})
}

// settleKey judges one key of the term and pays or fines its staker. The seal is the address of the key and staker its staker.
func settleKey(db StateDB, p *Params, seal, staker common.Address) {
	v := readPart(db, seal)
	if !Guilty(db, seal) {
		judged, silent := p.Verdict(v.missed, v.seated)
		switch {
		case silent && p.SilentBps > 0:
			amount := penaltyOf(p.SeatSize, p.SilentBps)
			owed := new(big.Int).Add(debtOf(db, staker, debtEquivocation), debtOf(db, staker, debtReveal))
			owed.Add(owed, debtOf(db, staker, debtSilent))
			AddDebt(db, p, staker, debtSilent, capToRoom(amount, Stake(db, p, staker), owed))
		case judged && !silent:
			unit := db.GetState(Address, slot(kPrune, common.Hash{}, slotUnit)).Big()
			if unit.Sign() > 0 {
				// the reward has its own counter, backed now: a reporter's claim (which draws on the pool of the burned penalties) can not use it
				reward := KeyReward(db, staker)
				db.SetState(Address, slot(kKeyReward, addrHash(staker), 0), hashOfBig(reward.Add(reward, unit)))
				addCounter(db, cKeyRewards, unit)
				_ = subCounter(db, cRewards, unit)
				done := db.GetState(Address, slot(kPrune, common.Hash{}, slotDistributed)).Big()
				db.SetState(Address, slot(kPrune, common.Hash{}, slotDistributed), hashOfBig(done.Add(done, unit)))
			}
		}
	}
	if v != (part{}) {
		writePart(db, seal, part{})
	}
}

func endSettlement(db StateDB, term uint64) {
	pool := RewardPool(db, term)
	done := db.GetState(Address, slot(kPrune, common.Hash{}, slotDistributed)).Big()
	rest := new(big.Int).Sub(pool, done)
	if rest.Sign() < 0 {
		rest.SetInt64(0)
	}
	setRewardPool(db, term, new(big.Int))
	if rest.Sign() > 0 {
		setRewardPool(db, term+1, new(big.Int).Add(RewardPool(db, term+1), rest))
	}
	db.SetState(Address, slot(kEligible, hashOfU64(term), 0), common.Hash{})
	db.SetState(Address, slot(kPrune, common.Hash{}, slotUnit), common.Hash{})
	db.SetState(Address, slot(kPrune, common.Hash{}, slotDistributed), common.Hash{})
}
