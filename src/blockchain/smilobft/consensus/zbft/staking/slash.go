package staking

import (
	"encoding/binary"
	"errors"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
)

// Penalties (issue 252). A penalty is a DEBT of the staker in wei, not a number of seats: a seat is a whole unit, a penalty is a
// fraction of the stake. The debt is paid by burning:
//   - the whole seats of the staker while the debt is at least a seat (bonded seats first, and when it has none, the entries of its
//     unbonding queue, the newest first), right when the debt is made;
//   - the rest, less than a seat, out of the coin it claims (a claim pays what is due minus the debt).
//
// There are two debts, each with its own weight: the one of the equivocations (a share of what is burned of it goes to the pool of the
// reporters; not on a chain which sets the fees aside, where the reporter is paid from them) and the one of the missed reveals of the beacon (all burned). Burned coin stays in the account: it is counted as burned
// and nobody can claim it. The balance of the account is at least bonded + unbonding + burned + pool + rewards (the fees set aside) + key rewards (shared out, not claimed).

const (
	kDebt        = 17 // (staker, class) -> the debt in wei
	kJail        = 18 // staker -> the term until which it is out of the committee (exclusive)
	kGuilty      = 19 // seal address -> 1 once proved guilty of an equivocation
	kGuiltyList  = 26 // (term, i) -> the staker of the i-th guilty key of the term; (term, maxCorrelated+i) -> its stake when it was reported (the first maxCorrelated keys)
	kGuiltyCount = 25 // term -> the number of keys of the term proved guilty (23 is the seed, 24 the recovery mark)
	kCredit      = 20 // reporter -> the reward it earned and has not claimed

	debtEquivocation = 0
	debtReveal       = 1
	debtSilent       = 2 // a key which was silent in a term (participation.go), burned

	bps = 10000

	// maxCorrelated is how many guilty keys of a term raise the penalty of the others (the work of a report is bounded by it).
	maxCorrelated = 64
)

var ErrNoSuchDebt = errors.New("staking: no such debt")

func debtOf(db StateDB, staker common.Address, class uint64) *big.Int {
	return db.GetState(Address, slot(kDebt, addrHash(staker), class)).Big()
}

func setDebt(db StateDB, staker common.Address, class uint64, v *big.Int) {
	db.SetState(Address, slot(kDebt, addrHash(staker), class), hashOfBig(v))
}

// Debts are the debts of a staker: of the equivocations and of the missed reveals.
func Debts(db StateDB, staker common.Address) (equivocation, reveal *big.Int) {
	return debtOf(db, staker, debtEquivocation), debtOf(db, staker, debtReveal)
}

// SilentDebt is what the staker owes for its keys which were silent.
func SilentDebt(db StateDB, staker common.Address) *big.Int { return debtOf(db, staker, debtSilent) }

// Credit is the reward of a reporter or of a key which is not claimed yet.
func Credit(db StateDB, reporter common.Address) *big.Int {
	return db.GetState(Address, slot(kCredit, addrHash(reporter), 0)).Big()
}

// Pool is the coin which is set aside for the rewards of the reporters.
func Pool(db StateDB) *big.Int { return counter(db, cPool) }

// JailedUntil is the term until which the staker is out of the committee (exclusive; 0: never jailed).
func JailedUntil(db StateDB, staker common.Address) uint64 {
	return u64(db.GetState(Address, slot(kJail, addrHash(staker), 0)))
}

// Jailed says whether the staker is out of the committee of the term.
func Jailed(db StateDB, staker common.Address, term uint64) bool {
	return term < JailedUntil(db, staker)
}

// Guilty says whether the key was proved guilty of an equivocation.
func Guilty(db StateDB, seal common.Address) bool {
	return db.GetState(Address, slot(kGuilty, addrHash(seal), 0)) != (common.Hash{})
}

// Eject jails a staker until the term (the social recovery of a chain, see params.ZBFTRecoveryFork): it is out of the committee of every
// term before it.
func Eject(db StateDB, staker common.Address, untilTerm uint64) {
	Init(db)
	jail(db, staker, untilTerm)
}

func jail(db StateDB, staker common.Address, until uint64) {
	if until > JailedUntil(db, staker) {
		db.SetState(Address, slot(kJail, addrHash(staker), 0), hashOfU64(until))
	}
}

// QueuedSeats is the number of seats in the unbonding queue of the staker.
func QueuedSeats(db StateDB, staker common.Address) uint64 {
	head, tail := u64(db.GetState(Address, slot(kQueueHead, addrHash(staker), 0))), u64(db.GetState(Address, slot(kQueueTail, addrHash(staker), 0)))
	var n uint64
	for i := head; i < tail; i++ {
		w := db.GetState(Address, slot(kQueue, addrHash(staker), i))
		n += binary.BigEndian.Uint64(w[8:16])
	}
	return n
}

// Stake is the coin of the staker which a penalty is a fraction of: its seats and its unbonding queue.
func Stake(db StateDB, p *Params, staker common.Address) *big.Int {
	seats := new(big.Int).SetUint64(Seats(db, staker) + QueuedSeats(db, staker))
	return seats.Mul(seats, p.SeatSize)
}

// AddDebt makes a debt of the staker and pays what can be paid by burning whole seats. The caller decides the class and the amount.
func AddDebt(db StateDB, p *Params, staker common.Address, class uint64, amount *big.Int) {
	if amount.Sign() <= 0 {
		return
	}
	Init(db)
	setDebt(db, staker, class, new(big.Int).Add(debtOf(db, staker, class), amount))
	settle(db, p, staker)
}

// poolPart is the part of a burned amount of the equivocation debt which goes to the pool of the reporters. On a chain which sets the
// fees aside (reward-share-bps) the reporter is paid from the fees when it reports (reportReward), so the whole penalty is burned.
func poolPart(p *Params, class uint64, amount *big.Int) *big.Int {
	if class != debtEquivocation || p.RewardsOn() {
		return new(big.Int)
	}
	part := new(big.Int).Mul(amount, new(big.Int).SetUint64(p.ReporterShareBps))
	return part.Div(part, big.NewInt(bps))
}

// burn takes `amount` of coin, which is already out of the bonded or unbonding counter, and counts it burned (the part of the
// reporters in the pool).
func burn(db StateDB, p *Params, class uint64, amount *big.Int) {
	pool := poolPart(p, class, amount)
	addCounter(db, cPool, pool)
	addCounter(db, cBurned, new(big.Int).Sub(amount, pool))
}

// burnSeat burns one seat of the staker: a bonded one, or one of the newest entry of its queue. It reports whether there was one.
func burnSeat(db StateDB, p *Params, staker common.Address, class uint64) bool {
	if have := Seats(db, staker); have > 0 {
		if err := subCounter(db, cBonded, p.SeatSize); err != nil {
			return false
		}
		setSeats(db, staker, have-1)
		if have == 1 {
			_ = subCounter(db, cActive, big.NewInt(1))
		}
		burn(db, p, class, p.SeatSize)
		return true
	}
	head, tail := u64(db.GetState(Address, slot(kQueueHead, addrHash(staker), 0))), u64(db.GetState(Address, slot(kQueueTail, addrHash(staker), 0)))
	for i := tail; i > head; i-- {
		w := db.GetState(Address, slot(kQueue, addrHash(staker), i-1))
		seats := binary.BigEndian.Uint64(w[8:16])
		if seats == 0 {
			continue
		}
		if err := subCounter(db, cUnbonding, p.SeatSize); err != nil {
			return false
		}
		binary.BigEndian.PutUint64(w[8:16], seats-1)
		db.SetState(Address, slot(kQueue, addrHash(staker), i-1), w)
		burn(db, p, class, p.SeatSize)
		return true
	}
	return false
}

// settle pays the debts of the staker as far as whole seats go.
func settle(db StateDB, p *Params, staker common.Address) {
	for _, class := range []uint64{debtEquivocation, debtReveal, debtSilent} {
		debt := debtOf(db, staker, class)
		for debt.Cmp(p.SeatSize) >= 0 && burnSeat(db, p, staker, class) {
			debt.Sub(debt, p.SeatSize)
		}
		setDebt(db, staker, class, debt)
	}
}

// deductDebt takes the debts of the staker out of an amount which is about to be paid to it (a claim) and returns what is left.
// What is taken is burned (the unbonding counter was reduced by the whole amount by the caller).
func deductDebt(db StateDB, p *Params, staker common.Address, amount *big.Int) *big.Int {
	left := new(big.Int).Set(amount)
	for _, class := range []uint64{debtEquivocation, debtReveal, debtSilent} {
		debt := debtOf(db, staker, class)
		if debt.Sign() == 0 || left.Sign() == 0 {
			continue
		}
		d := new(big.Int)
		if debt.Cmp(left) < 0 {
			d.Set(debt)
		} else {
			d.Set(left)
		}
		left.Sub(left, d)
		setDebt(db, staker, class, debt.Sub(debt, d))
		burn(db, p, class, d)
	}
	return left
}

// payReward is what a reporter claims of its credit: as much as the pool holds.
func payReward(db StateDB, reporter common.Address) *big.Int {
	credit := Credit(db, reporter)
	if credit.Sign() == 0 {
		return new(big.Int)
	}
	pool := Pool(db)
	pay := new(big.Int).Set(credit)
	if pool.Cmp(pay) < 0 {
		pay.Set(pool)
	}
	if pay.Sign() == 0 {
		return pay
	}
	_ = subCounter(db, cPool, pay)
	db.SetState(Address, slot(kCredit, addrHash(reporter), 0), hashOfBig(credit.Sub(credit, pay)))
	_ = subCounter(db, cCredit, pay)
	return pay
}

// penaltyOf is the fraction of the stake in basis points.
func penaltyOf(stake *big.Int, bpsOf uint64) *big.Int {
	v := new(big.Int).Mul(stake, new(big.Int).SetUint64(bpsOf))
	return v.Div(v, big.NewInt(bps))
}
