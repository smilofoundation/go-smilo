package circuit

import (
	"math/big"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
)

// The witnesses of the other four circuits. A cheater builds the outputs to match his lie, as the register cases do (tweak), so the
// constraint of the rule is the one which refuses it.

// exitOpts are the knobs of an exit; the note is the one of opts (default judged count 8: both slots have their verdict, born 3).
type exitOpts struct {
	note    opts
	claim   int64 // the value note claims this much more than the rules give
	tweak   func(w *ExitCircuit)
	wrongNf bool
}

func buildExit(e exitOpts) ExitCircuit {
	o := e.note
	if o.judgedCount == 0 {
		o.judgedCount = 8
	}
	o.tweak = nil
	a, f := buildFacts(o)
	w := ExitCircuit{Nullifier: a.Nullifier, NoteRoot: a.NoteRoot, VerdictAcc: a.VerdictAcc, JudgedCount: a.JudgedCount, Domain: a.Domain,
		Fee: a.Fee, Relayer: a.Relayer, Nk: a.Nk, Rho: a.Rho, Bal: a.Bal, Born: a.Born, Kh: a.Kh, T: a.T, NotePath: a.NotePath,
		NoteIdx: a.NoteIdx, VerdictRoot: a.VerdictRoot, AccPath: a.AccPath, Reward: a.Reward, Rate: a.Rate, VrPath: a.VrPath, VrIdx: a.VrIdx}
	if e.wrongNf {
		w.Nullifier = 5
	}
	value := new(big.Int).Set(f.afterVerdicts)
	value.Sub(value, new(big.Int).SetUint64(o.fee))
	if o.feeBig != nil {
		value.Sub(value, o.feeBig)
	}
	value.Add(value, big.NewInt(e.claim))
	value.Mod(value, fr.Modulus())
	rhoOut := hf(u(DomRho), f.nf, u(0))
	w.NewCommit = bi(hf(u(DomValue), f.owner, rhoOut, frFromBig(value)))
	if e.tweak != nil {
		e.tweak(&w)
	}
	return w
}

func DefaultExit() *ExitCircuit { w := buildExit(exitOpts{}); return &w }

// depositOpts: the deposit of a seat of the default size, born in the term 3.
type depositOpts struct {
	seatSize uint64   // 0 = 1,000,000
	sizeBig  *big.Int // a size above uint64
	born     uint64   // 0 = 3
	bornBig  *big.Int
	tweak    func(w *DepositCircuit)
}

func buildDeposit(o depositOpts) DepositCircuit {
	size, born := o.seatSize, o.born
	if size == 0 {
		size = 1_000_000
	}
	if born == 0 {
		born = 3
	}
	nk, rho := u(111), u(555)
	owner := hf(u(DomOwner), nk)
	sizeE, bornE := u(size), u(born)
	var sizeV, bornV *big.Int = new(big.Int).SetUint64(size), new(big.Int).SetUint64(born)
	if o.sizeBig != nil {
		sizeE, sizeV = frFromBig(o.sizeBig), new(big.Int).Set(o.sizeBig)
	}
	if o.bornBig != nil {
		bornE, bornV = frFromBig(o.bornBig), new(big.Int).Set(o.bornBig)
	}
	w := DepositCircuit{Commit: bi(hf(u(DomNote), owner, rho, sizeE, bornE, u(0), u(0), u(0), u(0))), Rho: bi(rho), SeatSize: sizeV, Born: bornV, Nk: bi(nk)}
	if o.tweak != nil {
		o.tweak(&w)
	}
	return w
}

func DefaultDeposit() *DepositCircuit { w := buildDeposit(depositOpts{}); return &w }

// valueNote is the value note of the cases: owner nk 111, rho 222, a value.
type valueNote struct {
	nk, rho, owner, nf, root fr.Element
	path                     []fr.Element
	bits                     []uint64
	domain                   fr.Element
}

func newValueNote(value *big.Int) valueNote {
	v := valueNote{nk: u(111), rho: u(222), domain: u(1337)}
	v.owner = hf(u(DomOwner), v.nk)
	commit := hf(u(DomValue), v.owner, v.rho, frFromBig(value))
	v.root, v.path, v.bits = path(commit, 12345, DepthNote)
	v.nf = hf(u(DomNullif), v.nk, v.rho, v.domain)
	return v
}

func bigOr(v uint64, b *big.Int) *big.Int {
	if b != nil {
		return new(big.Int).Set(b)
	}
	return new(big.Int).SetUint64(v)
}

func modP(x *big.Int) *big.Int { return new(big.Int).Mod(x, fr.Modulus()) }

// bondOpts: a value note v bonds into a seat of seatSize, the fee and the change.
type bondOpts struct {
	value, seatSize, fee uint64 // 0 = 1,500,000, 1,000,000, 1,000
	feeBig               *big.Int
	term                 uint64 // 0 = 7
	valueBig, seatBig    *big.Int
	changeBig            *big.Int // the change the cheater names (default: value - seat - fee, mod p)
	changeDelta          int64    // the change note claims this much more than the rules give
	seatDelta            int64    // the seat note claims this much more
	tweak                func(w *BondCircuit)
}

func buildBond(o bondOpts) BondCircuit {
	if o.value == 0 && o.valueBig == nil {
		o.value = 1_500_000
	}
	if o.seatSize == 0 && o.seatBig == nil {
		o.seatSize = 1_000_000
	}
	if o.fee == 0 {
		o.fee = 1_000
	}
	if o.term == 0 {
		o.term = 7
	}
	v, size := bigOr(o.value, o.valueBig), bigOr(o.seatSize, o.seatBig)
	vn := newValueNote(v)
	fee := bigOr(o.fee, o.feeBig)
	change := modP(new(big.Int).Sub(new(big.Int).Sub(v, size), fee))
	if o.changeBig != nil {
		change = new(big.Int).Set(o.changeBig)
	}
	rho0, rho1 := hf(u(DomRho), vn.nf, u(0)), hf(u(DomRho), vn.nf, u(1))
	seat := modP(new(big.Int).Add(size, big.NewInt(o.seatDelta)))
	chg := modP(new(big.Int).Add(change, big.NewInt(o.changeDelta)))
	w := BondCircuit{Nullifier: bi(vn.nf), NoteRoot: bi(vn.root), Domain: bi(vn.domain), Fee: fee, Relayer: 0xabc, Term: o.term, SeatSize: size,
		Nk: bi(vn.nk), Rho: bi(vn.rho), Value: v, Change: change}
	w.NewSeat = bi(hf(u(DomNote), vn.owner, rho0, frFromBig(seat), u(o.term), u(0), u(0), u(0), u(0)))
	w.NewChange = bi(hf(u(DomValue), vn.owner, rho1, frFromBig(chg)))
	for i := 0; i < DepthNote; i++ {
		w.NotePath[i], w.NoteIdx[i] = bi(vn.path[i]), vn.bits[i]
	}
	if o.tweak != nil {
		o.tweak(&w)
	}
	return w
}

func DefaultBond() *BondCircuit { w := buildBond(bondOpts{}); return &w }

// unshieldOpts: a value note pays amount to an address and keeps the change.
type unshieldOpts struct {
	feeBig              *big.Int
	value, amount, fee  uint64 // 0 = 1,500,000, 400,000, 1,000
	valueBig, amountBig *big.Int
	changeBig           *big.Int
	addressBig          *big.Int // default 0xdeadbeef...
	changeDelta         int64
	tweak               func(w *UnshieldCircuit)
}

func buildUnshield(o unshieldOpts) UnshieldCircuit {
	if o.value == 0 && o.valueBig == nil {
		o.value = 1_500_000
	}
	if o.amount == 0 && o.amountBig == nil {
		o.amount = 400_000
	}
	if o.fee == 0 {
		o.fee = 1_000
	}
	v, amount := bigOr(o.value, o.valueBig), bigOr(o.amount, o.amountBig)
	vn := newValueNote(v)
	fee := bigOr(o.fee, o.feeBig)
	change := modP(new(big.Int).Sub(new(big.Int).Sub(v, amount), fee))
	if o.changeBig != nil {
		change = new(big.Int).Set(o.changeBig)
	}
	chg := modP(new(big.Int).Add(change, big.NewInt(o.changeDelta)))
	addr := o.addressBig
	if addr == nil {
		addr = new(big.Int).SetBytes([]byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08, 0x09, 0x0a, 0x0b, 0x0c, 0x0d, 0x0e, 0x0f, 0x10})
	}
	rho0 := hf(u(DomRho), vn.nf, u(0))
	w := UnshieldCircuit{Nullifier: bi(vn.nf), NoteRoot: bi(vn.root), Domain: bi(vn.domain), Amount: amount, Address: addr, Fee: fee, Relayer: 0xabc,
		Nk: bi(vn.nk), Rho: bi(vn.rho), Value: v, Change: change}
	w.NewChange = bi(hf(u(DomValue), vn.owner, rho0, frFromBig(chg)))
	for i := 0; i < DepthNote; i++ {
		w.NotePath[i], w.NoteIdx[i] = bi(vn.path[i]), vn.bits[i]
	}
	if o.tweak != nil {
		o.tweak(&w)
	}
	return w
}

func DefaultUnshield() *UnshieldCircuit { w := buildUnshield(unshieldOpts{}); return &w }
