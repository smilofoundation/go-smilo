package staking

import (
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
)

// The settlement of a term of a stage B chain (docs/zbft-stage-b.md, "Verdicts" and "Terms, windows and the one constraint"). When the
// evidence window of the term whose list is next (the term JudgedCount of the verdict lists) is closed, the chain walks the keys of the
// term in the order of their registration, SettleChunk of them in a block, and for each key writes its verdict into the verdict list
// of the term and deletes its record:
//
//	guilty key   reward 0, rate = the rate it was reported with (ReportEquivocationB)
//	silent key   reward 0, rate = silent-bps (judged by the majority rule of stage A, from the activity proofs of the headers)
//	active key   reward = unit, rate 0, with unit = pool of the term / the keys counted active at the last fold of the term
//	any other    reward 0, rate 0 (a key which was not measured enough: a key which never served is one)
//
// When the last key is done the list is closed (the accumulator and JudgedCount move, so the registration of the term after the next
// opens). The coin of the rewards, which is in the account since the fees were set aside, goes from the pool counter to the Shielded
// counter: it is now coin the notes may take out. What the pool did not pay (the share of the keys without a reward, the dust of the
// division) goes to the pool of the next term, so no coin is lost and none is made.
//
// The settlement keeps its cursor in the slots of kPrune (stage A uses them to prune keys: stage B has no stage A settlement):
//
//	slot 1  the index of the next key of the term       slot 3  unit        slot 4  what was given as reward so far
//	slot 2  the last block in which the settlement ran (once for a block)    slot 5  reserve (what was moved to Shielded at the start)
//
// The coin of the rewards moves to Shielded when the settlement STARTS (the reserve: unit times the keys counted active), and what the
// keys did not take comes back to the pool when it ends. The settlement lasts up to a thousand blocks in which deposits raise Shielded:
// a check at the start would not hold at the end, and a settlement which ends cannot fail on a number. The reserve is coin the notes
// cannot take out in the meantime (they hold no more than Shielded held before it), so the turnstile is no looser than before.

// guiltyRate is the rate a key was reported with on a stage B chain (kGuilty holds the rate plus one there: the zero word is "not guilty").
func guiltyRate(db StateDB, seal common.Address) (uint64, bool) {
	v := u64(db.GetState(Address, slot(kGuilty, addrHash(seal), 0)))
	if v == 0 {
		return 0, false
	}
	return v - 1, true
}

// GuiltyRate is the rate of a key proved guilty on a stage B chain; false if it was not.
func GuiltyRate(db StateDB, seal common.Address) (uint64, bool) { return guiltyRate(db, seal) }

// SettleStageB runs the settlement of a block (nothing to do on a block outside the window of the term, or on a chain which is not
// stage B). An error is a state which the rules forbid (a counter below zero, a list which holds no more keys): the block which meets it
// is not valid.
func SettleStageB(db StateDB, p *Params, height uint64) error {
	if !p.StageB || p.TermLength == 0 {
		return nil
	}
	st := stageb.NewStateStorage(db, Address)
	verd := stageb.NewVerdicts(st)
	term := verd.JudgedCount()
	if height <= p.EvidenceEnd(term) {
		return nil // the window of the term whose list is next is open: a statement of one of its keys can still be proved
	}
	if last := u64(db.GetState(Address, slot(kPrune, common.Hash{}, 2))); last >= height {
		return nil // once for a block: a second call would settle another chunk
	}
	db.SetState(Address, slot(kPrune, common.Hash{}, 2), hashOfU64(height))
	idx := u64(db.GetState(Address, slot(kPrune, common.Hash{}, 1)))
	if idx == 0 {
		if err := startSettlementB(db, p, term); err != nil {
			return err
		}
	}
	unit := db.GetState(Address, slot(kPrune, common.Hash{}, slotUnit)).Big()
	reserve := db.GetState(Address, slot(kPrune, common.Hash{}, slotReserve)).Big()
	done := db.GetState(Address, slot(kPrune, common.Hash{}, slotDistributed)).Big()
	pool := RewardPool(db, term)
	n := termCount(db, term)
	named := NamedCount(db, term)
	list := hashOfU64(term)
	for i := 0; i < SettleChunk && idx < n; i, idx = i+1, idx+1 {
		seal := common.BytesToAddress(db.GetState(Address, slot(kTermList, list, idx)).Bytes())
		s := addrHash(seal)
		var bls [48]byte
		a, b := db.GetState(Address, slot(kSealInfo, s, 2)), db.GetState(Address, slot(kSealInfo, s, 3))
		copy(bls[:32], a[:])
		copy(bls[32:], b[:16])
		kh, err := stageb.KeyHash(seal, bls[:])
		if err != nil {
			return err
		}
		reward, rate := new(big.Int), uint64(0)
		v := readPart(db, seal)
		if r, guilty := guiltyRate(db, seal); guilty {
			rate = r
		} else if named > 0 && !IsNamed(db, seal, term) {
			// a recovery fork named the keys of the term and this one is not among them: neutral (no reward, no silent rate), whatever it
			// was measured to be before the fork. A fact (guilt, a missed reveal) still counts, a judgement of liveness does not.
		} else if judged, silent := p.Verdict(v.missed, v.seated); silent {
			rate = p.SilentBps
		} else if judged && unit.Sign() > 0 && new(big.Int).Add(done, unit).Cmp(reserve) <= 0 {
			// the sum given is never more than the reserve, which is never more than the pool, whatever the counts say (stage A trusts the count
			// of the last fold)
			reward.Set(unit)
			done.Add(done, unit)
		}
		// the reveals the key missed in its term are added to its rate (stage A fines the staker for them: here nobody else can be fined, and
		// the one bit of bias of the seed would be free)
		if miss := MissedInTerm(db, seal); miss > 0 {
			rate = addRate(rate, miss, p.SlashRevealBps)
			db.SetState(Address, slot(kMissTotal, s, 0), common.Hash{})
		}
		if rate > bps {
			rate = bps
		}
		if _, err := verd.AddRecord(term, kh, reward, rate); err != nil {
			return fmt.Errorf("the verdict of the key %s of the term %d: %w", seal.Hex(), term, err)
		}
		if v != (part{}) {
			writePart(db, seal, part{})
		}
		for j := uint64(0); j < 4; j++ {
			db.SetState(Address, slot(kSealInfo, s, j), common.Hash{})
		}
		db.SetState(Address, slot(kSealUsed, s, 0), hashOfU64(2))
		db.SetState(Address, slot(kTermList, list, idx), common.Hash{})
	}
	if idx < n {
		db.SetState(Address, slot(kPrune, common.Hash{}, slotDistributed), hashOfBig(done))
		db.SetState(Address, slot(kPrune, common.Hash{}, 1), hashOfU64(idx))
		return nil
	}
	return endSettlementB(db, verd, st, term, pool, reserve, done)
}

// SettlementReserve is the coin which the open settlement of a term moved from the counter of the pools to Shielded in its first block (the
// reward of the active keys): it is in Shielded and, until the settlement ends, still in the pool of the term, which is cleared by the block which
// ends it. Zero when no settlement is open or the term pays no reward. A caller which adds the notes and the pools counts it once.
func SettlementReserve(db StateDB) *big.Int {
	return db.GetState(Address, slot(kPrune, common.Hash{}, slotReserve)).Big()
}

// startSettlementB fixes the reward of each active key of the term and moves the coin it may take to Shielded. The reward is given only
// if Shielded can take the reserve (it fits 96 bits): a term which would not fit pays no reward and its pool goes on to the next term.
func startSettlementB(db StateDB, p *Params, term uint64) error {
	pool, eligible := RewardPool(db, term), Eligible(db, term)
	unit, reserve := new(big.Int), new(big.Int)
	if eligible > 0 {
		unit.Quo(pool, new(big.Int).SetUint64(eligible))
		reserve.Mul(unit, new(big.Int).SetUint64(eligible))
		cnt := stageb.NewCounters(stageb.NewStateStorage(db, Address))
		if new(big.Int).Add(reserve, cnt.Shielded()).BitLen() > stageb.MaxBalanceBits {
			unit.SetInt64(0)
			reserve.SetInt64(0)
		} else if reserve.Sign() > 0 {
			if counter(db, cRewards).Cmp(reserve) < 0 {
				// the counters never disagree (the pool counter is the sum of the pools): a guard, not a path. A term which cannot be
				// backed pays no reward; the settlement still ends, a chain must not halt on a number
				unit.SetInt64(0)
				reserve.SetInt64(0)
			} else {
				_ = subCounter(db, cRewards, reserve) // cannot fail: checked above
				_ = cnt.AddShielded(reserve)          // cannot fail: the sum fits 96 bits (above)
			}
		}
	}
	db.SetState(Address, slot(kPrune, common.Hash{}, slotUnit), hashOfBig(unit))
	db.SetState(Address, slot(kPrune, common.Hash{}, slotReserve), hashOfBig(reserve))
	db.SetState(Address, slot(kPrune, common.Hash{}, slotDistributed), common.Hash{})
	return nil
}

// addRate adds misses * each to a rate, at most the whole balance (10000 basis points; no overflow: each is below 2^14 in a valid config and
// the product is checked against the cap first).
func addRate(rate, misses, each uint64) uint64 {
	if rate >= bps {
		return bps
	}
	if each == 0 {
		return rate
	}
	if misses > (bps-rate)/each+1 {
		return bps
	}
	if r := rate + misses*each; r < bps {
		return r
	}
	return bps
}

func endSettlementB(db StateDB, verd *stageb.Verdicts, st stageb.Storage, term uint64, pool, reserve, done *big.Int) error {
	clearNames(db, term)
	if _, err := verd.Complete(term); err != nil {
		return fmt.Errorf("the verdict list of the term %d: %w", term, err)
	}
	// what the keys did not take of the reserve goes back to the pool: Shielded holds it (the notes cannot have taken it out, see above)
	// (the notes hold at most Shielded less the reserve, so Shielded holds it; if a broken proof system ever let them take it, only what is
	// left is returned: the loss is the one the turnstile caps, and the chain goes on)
	if back := new(big.Int).Sub(reserve, done); back.Sign() > 0 {
		cnt := stageb.NewCounters(st)
		if have := cnt.Shielded(); have.Cmp(back) < 0 {
			back.Set(have)
		}
		_ = cnt.SubShielded(back) // cannot fail: back is at most Shielded
		addCounter(db, cRewards, back)
	}
	rest := new(big.Int).Sub(pool, done)
	setRewardPool(db, term, new(big.Int))
	if rest.Sign() > 0 {
		setRewardPool(db, term+1, new(big.Int).Add(RewardPool(db, term+1), rest))
	}
	db.SetState(Address, slot(kEligible, hashOfU64(term), 0), common.Hash{})
	db.SetState(Address, slot(kPrune, common.Hash{}, 1), common.Hash{})
	db.SetState(Address, slot(kPrune, common.Hash{}, slotUnit), common.Hash{})
	db.SetState(Address, slot(kPrune, common.Hash{}, slotReserve), common.Hash{})
	db.SetState(Address, slot(kPrune, common.Hash{}, slotDistributed), common.Hash{})
	return nil
}
