package circuit

import (
	"math/big"
	"reflect"
	"strings"
	"testing"

	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/consensys/gnark/backend/groth16"
	"github.com/consensys/gnark/frontend"
)

type circuitCase struct {
	name string
	w    func() frontend.Circuit // built inside the subtest: a case may set the hint which lies (a global of the witness package)
	want bool
}

func run(t *testing.T, circuit string, cs []circuitCase) {
	for _, c := range cs {
		c := c
		t.Run(c.name, func(t *testing.T) {
			if got := accepts(t, circuit, c.w()); got != c.want {
				t.Fatalf("solved=%v, expected %v", got, c.want)
			}
		})
	}
}

func pow2(n uint) *big.Int { return new(big.Int).Lsh(big.NewInt(1), n) }
func minus(n int64) *big.Int {
	return new(big.Int).Sub(fr.Modulus(), big.NewInt(n))
}

func exitW(e exitOpts) func() frontend.Circuit {
	return func() frontend.Circuit { w := buildExit(e); return &w }
}
func depW(o depositOpts) func() frontend.Circuit {
	return func() frontend.Circuit { w := buildDeposit(o); return &w }
}
func bondW(o bondOpts) func() frontend.Circuit {
	return func() frontend.Circuit { w := buildBond(o); return &w }
}
func unsW(o unshieldOpts) func() frontend.Circuit {
	return func() frontend.Circuit { w := buildUnshield(o); return &w }
}

// Exit: every key of the note has its verdict, the birth term has its list, the value is what the rules give, and there is no floor.
// The cheats build the value note to match the lie, so the constraint of the rule is what refuses them.
func TestExitCases(t *testing.T) {
	tweakValue := func(value uint64, f func(w *ExitCircuit)) exitOpts {
		return exitOpts{tweak: func(w *ExitCircuit) {
			f(w)
			nf := frFromBig(w.Nullifier.(*big.Int))
			w.NewCommit = bi(hf(u(DomValue), hf(u(DomOwner), u(111)), hf(u(DomRho), nf, u(0)), u(value)))
		}}
	}
	run(t, "exit", []circuitCase{
		{"honest: both keys judged, a reward on the first", exitW(exitOpts{}), true},
		{"a fee of 5,000", exitW(exitOpts{note: opts{fee: 5000}}), true},
		{"a penalty of 90%: under the floor of a registration, the exit has no floor", exitW(exitOpts{note: opts{rate: [2]uint64{9000}}}), true},
		{"a penalty of 100% and no fee: a value note of 0", exitW(exitOpts{note: opts{rate: [2]uint64{10000}}}), true},
		{"a seat which never registered (no key) and whose birth term has its list: born 5, judged count 6", exitW(exitOpts{note: opts{empty0: true, empty1: true, judgedCount: 6, born: 5}}), true},
		{"only slot 1 holds a key and it is judged", exitW(exitOpts{note: opts{empty0: true, judgedCount: 8}}), true},
		{"the last key is judged but the verdict of slot 1 is the second of its list (both keys of one term in one list refused by the order, see below)", exitW(exitOpts{note: opts{t0: 4, t1: 7, judgedCount: 8, reward: [2]uint64{10, 3}}}), true},

		{"slot 1 unjudged (its term is not below the judged count)", exitW(exitOpts{note: opts{judgedCount: 6, t1: 8}}), false},
		{"a single key which is unjudged, slot 1 empty", exitW(exitOpts{note: opts{empty1: true, t0: 8, judgedCount: 6}}), false},
		{"a single key which is unjudged, slot 0 empty", exitW(exitOpts{note: opts{empty0: true, t1: 8, judgedCount: 6}}), false},
		{"both keys unjudged", exitW(exitOpts{note: opts{judgedCount: 4}}), false},
		{"no key, born equal to the judged count: the verdict list of the birth term is not out", exitW(exitOpts{note: opts{empty0: true, empty1: true, judgedCount: 6, born: 6}}), false},
		{"no key, born above the judged count", exitW(exitOpts{note: opts{empty0: true, empty1: true, judgedCount: 6, born: 9}}), false},
		{"no key, judged count 0 (the note is not older than any list)", exitW(exitOpts{note: opts{empty0: true, empty1: true, born: 1}, tweak: func(w *ExitCircuit) { w.JudgedCount = 0 }}), false},
		{"no key, a birth term of p-1 (born + 1 wraps to 0)", exitW(exitOpts{note: opts{empty0: true, empty1: true, judgedCount: 6, bornBig: minus(1)}}), false},
		{"no key, a birth term of 65536", exitW(exitOpts{note: opts{empty0: true, empty1: true, judgedCount: 70000, born: 65536}}), false},
		{"both keys judged, the terms in the wrong order", exitW(exitOpts{note: opts{t0: 6, t1: 5, judgedCount: 8, reward: [2]uint64{10, 7}}}), false},
		{"both keys judged, the same term twice (both leaves in one list)", exitW(exitOpts{note: opts{t0: 5, t1: 5, judgedCount: 8, reward: [2]uint64{10, 7}}}), false},
		{"the value note claims one unit more", exitW(exitOpts{claim: 1}), false},
		{"the fee is not taken from the value", exitW(exitOpts{note: opts{fee: 5000}, claim: 5000}), false},
		{"a fee above the balance (the value would be negative, built mod p)", exitW(exitOpts{note: opts{fee: 2_000_000}}), false},
		{"a fee of 2^64-1 on a small balance", exitW(exitOpts{note: opts{feeBig: new(big.Int).SetUint64(^uint64(0))}}), false},
		{"a fee of 2^64 on a big balance", exitW(exitOpts{note: opts{bigBal: pow2(90), feeBig: pow2(64)}}), false},
		{"the hint answers a huge quotient and a remainder one above", exitW(exitOpts{note: opts{rate: [2]uint64{500}, evilBigQ: true}}), false},
		{"the remainder of the division is 10000", exitW(exitOpts{note: opts{rate: [2]uint64{500}, evilQ: [2]int64{-1}}}), false},
		{"two rewards in the leaves which sum to a small number modulo p (p-1,000,001 and 5,000,000,001) on a balance of 1,000,000: a coin minted by a wrap", exitW(exitOpts{note: opts{judgedCount: 8, rewardBig: [2]*big.Int{new(big.Int).Sub(fr.Modulus(), big.NewInt(1_000_001)), big.NewInt(5_000_000_001)}}}), false},
		{"a reward of 2^96 in a leaf", exitW(exitOpts{note: opts{rewardBig: [2]*big.Int{pow2(96)}}}), false},
		{"a rate above 100% in the leaf", exitW(exitOpts{note: opts{rate: [2]uint64{10001}, reward: [2]uint64{2_000_000}}}), false},
		{"the division does not hold as an equation", exitW(exitOpts{note: opts{rate: [2]uint64{500}, evilEq: 1}}), false},
		{"the remainder is p-1 (the penalty one unit over)", exitW(exitOpts{note: opts{bal: 3333, rate: [2]uint64{3}, evilQ: [2]int64{1}}}), false},
		{"a note balance of 2^96 + 5,000 which the fee brings below it", exitW(exitOpts{note: opts{bigBal: new(big.Int).Add(pow2(96), big.NewInt(5000)), fee: 10000}}), false},
		{"a judged count of 2^32 + 3 (a number, not a count) with born 5 and no key", exitW(exitOpts{note: opts{empty0: true, empty1: true, judgedCount: 6, born: 5}, tweak: func(w *ExitCircuit) { w.JudgedCount = new(big.Int).Add(pow2(32), big.NewInt(3)) }}), false},
		{"a wrong nullifier", exitW(exitOpts{wrongNf: true}), false},
		{"a fresh nullifier with the value note built for it (a double spend)", exitW(tweakValue(1_000_010, func(w *ExitCircuit) { w.Nullifier = bi(u(424242)) })), false},
		{"a forged reward with the value note built for it", exitW(tweakValue(1_000_000+999999+10, func(w *ExitCircuit) { w.Reward[0] = 999999 + 10 })), false},
		{"a note root which holds no such note", exitW(exitOpts{tweak: func(w *ExitCircuit) { w.NoteRoot = 5 }}), false},
		{"a verdict accumulator which is not the chain's", exitW(exitOpts{tweak: func(w *ExitCircuit) { w.VerdictAcc = 5 }}), false},
		{"the value note built with the tag of a seat note", exitW(exitOpts{tweak: func(w *ExitCircuit) {
			nf := hf(u(DomNullif), u(111), u(222), u(1337))
			w.NewCommit = bi(hf(u(DomNote), hf(u(DomOwner), u(111)), hf(u(DomRho), nf, u(0)), u(1_000_010), u(3), u(0), u(0), u(0), u(0)))
		}}), false},
	})
}

// Deposit: a seat of exactly the size the node names, no key, born in the term the node names.
func TestDepositCases(t *testing.T) {
	run(t, "deposit", []circuitCase{
		{"honest", depW(depositOpts{}), true},
		{"the largest seat, 2^96 - 1", depW(depositOpts{sizeBig: new(big.Int).Sub(pow2(96), big.NewInt(1))}), true},
		{"the last term, 65535", depW(depositOpts{born: 65535}), true},
		{"a size of 2^96 (a note the circuits cannot spend)", depW(depositOpts{sizeBig: pow2(96)}), false},
		{"a size of p-1", depW(depositOpts{sizeBig: minus(1)}), false},
		{"a birth term of 65536", depW(depositOpts{born: 65536}), false},
		{"a birth term of p-1", depW(depositOpts{bornBig: minus(1)}), false},
		{"the commitment is of another size than the one the node names", depW(depositOpts{tweak: func(w *DepositCircuit) { w.SeatSize = big.NewInt(1_000_001) }}), false},
		{"the commitment is of another birth term", depW(depositOpts{tweak: func(w *DepositCircuit) { w.Born = big.NewInt(4) }}), false},
		{"the commitment is for another rho than the one the node names", depW(depositOpts{tweak: func(w *DepositCircuit) { w.Rho = big.NewInt(556) }}), false},
		{"the commitment holds a key (not the commitment of an empty seat)", depW(depositOpts{tweak: func(w *DepositCircuit) {
			owner := hf(u(DomOwner), u(111))
			w.Commit = bi(hf(u(DomNote), owner, u(555), u(1_000_000), u(3), u(9001), u(1), u(0), u(0)))
		}}), false},
		{"the commitment is not of the secret of its owner", depW(depositOpts{tweak: func(w *DepositCircuit) { w.Nk = 112 }}), false},
	})
}

// Bond: a value note becomes a seat of exactly SeatSize and a change note: value = SeatSize + change + fee.
func TestBondCases(t *testing.T) {
	fresh := func(f func(w *BondCircuit)) bondOpts {
		return bondOpts{tweak: func(w *BondCircuit) {
			fake := u(424242)
			w.Nullifier = bi(fake)
			r0, r1 := hf(u(DomRho), fake, u(0)), hf(u(DomRho), fake, u(1))
			owner := hf(u(DomOwner), u(111))
			w.NewSeat = bi(hf(u(DomNote), owner, r0, u(1_000_000), u(7), u(0), u(0), u(0), u(0)))
			w.NewChange = bi(hf(u(DomValue), owner, r1, u(499_000)))
			if f != nil {
				f(w)
			}
		}}
	}
	run(t, "bond", []circuitCase{
		{"honest: 1,500,000 into a seat of 1,000,000, a fee of 1,000 and a change of 499,000", bondW(bondOpts{}), true},
		{"no change: the value is exactly the seat and the fee", bondW(bondOpts{value: 1_001_000}), true},
		{"the last term, 65535", bondW(bondOpts{term: 65535}), true},
		{"the largest value, 2^96 - 1, a big change", bondW(bondOpts{valueBig: new(big.Int).Sub(pow2(96), big.NewInt(1))}), true},

		{"the value is one below the seat and the fee (no top up: a note under the seat cannot bond)", bondW(bondOpts{value: 1_000_999}), false},
		{"a seat which exited at exactly the seat size, with a fee (999,000 after the fee of 1,000)", bondW(bondOpts{value: 999_000}), false},
		{"the change note claims one unit more", bondW(bondOpts{changeDelta: 1}), false},
		{"the seat note claims one unit more", bondW(bondOpts{seatDelta: 1}), false},
		{"a change of p-1 and a seat of one: the sum wraps in the field", bondW(bondOpts{valueBig: big.NewInt(1_000_000), seatBig: big.NewInt(1_000_000 + 1000 + 10), changeBig: minus(10)}), false},
		{"a seat size above 2^96 whose sum with the change and the fee wraps to the value", bondW(bondOpts{valueBig: new(big.Int).Sub(pow2(95), big.NewInt(50)), seatBig: minus(100), changeBig: pow2(95), fee: 50}), false},
		{"the change is one more than the value allows (the equation of the sum, the outputs built for it)", bondW(bondOpts{changeBig: big.NewInt(499_001)}), false},
		{"a value of 2^97 - 2 + fee, the seat and the change of 2^96 - 1 each: only the range of the value refuses it", bondW(bondOpts{valueBig: new(big.Int).Add(pow2(97), big.NewInt(998)), seatBig: new(big.Int).Sub(pow2(96), big.NewInt(1)), changeBig: new(big.Int).Sub(pow2(96), big.NewInt(1))}), false},
		{"a fee of 2^64, the sum holding", bondW(bondOpts{valueBig: new(big.Int).Add(pow2(64), big.NewInt(1_000_000)), feeBig: pow2(64), seatSize: 1_000_000, changeBig: big.NewInt(0)}), false},
		{"a term of 65536", bondW(bondOpts{term: 65536}), false},
		{"a wrong nullifier", bondW(bondOpts{tweak: func(w *BondCircuit) { w.Nullifier = 5 }}), false},
		{"a fresh nullifier with both outputs built for it (a double spend)", bondW(fresh(nil)), false},
		{"a note root which holds no such note", bondW(bondOpts{tweak: func(w *BondCircuit) { w.NoteRoot = 5 }}), false},
		{"another seat size than the one the node names", bondW(bondOpts{tweak: func(w *BondCircuit) { w.SeatSize = big.NewInt(999_999) }}), false},
		{"another term than the one the node names", bondW(bondOpts{tweak: func(w *BondCircuit) { w.Term = 8 }}), false},
		{"the seat note with a key in it", bondW(bondOpts{tweak: func(w *BondCircuit) {
			nf := hf(u(DomNullif), u(111), u(222), u(1337))
			w.NewSeat = bi(hf(u(DomNote), hf(u(DomOwner), u(111)), hf(u(DomRho), nf, u(0)), u(1_000_000), u(7), u(9001), u(1), u(0), u(0)))
		}}), false},
		{"the seat note with the tag of a value note", bondW(bondOpts{tweak: func(w *BondCircuit) {
			nf := hf(u(DomNullif), u(111), u(222), u(1337))
			w.NewSeat = bi(hf(u(DomValue), hf(u(DomOwner), u(111)), hf(u(DomRho), nf, u(0)), u(1_000_000)))
		}}), false},
		{"both outputs with the rho of index 0 (the seat and the change would share a nullifier)", bondW(bondOpts{tweak: func(w *BondCircuit) {
			nf := hf(u(DomNullif), u(111), u(222), u(1337))
			w.NewChange = bi(hf(u(DomValue), hf(u(DomOwner), u(111)), hf(u(DomRho), nf, u(0)), u(499_000)))
		}}), false},
	})
}

// Unshield: a value note pays a public amount to a public address and keeps a change: value = amount + change + fee.
func TestUnshieldCases(t *testing.T) {
	run(t, "unshield", []circuitCase{
		{"honest: 400,000 out of 1,500,000, a fee of 1,000", unsW(unshieldOpts{}), true},
		{"the whole value but the fee: no change", unsW(unshieldOpts{amount: 1_499_000}), true},
		{"an address of 160 bits, all ones", unsW(unshieldOpts{addressBig: new(big.Int).Sub(pow2(160), big.NewInt(1))}), true},
		{"the address zero", unsW(unshieldOpts{addressBig: big.NewInt(0)}), true},

		{"an amount which leaves the change negative (built mod p)", unsW(unshieldOpts{amount: 1_500_000}), false},
		{"the change claims one unit more", unsW(unshieldOpts{changeDelta: 1}), false},
		{"the change is one more than the value allows (the equation of the sum, the note built for it)", unsW(unshieldOpts{changeBig: big.NewInt(1_098_999 - 400_000 + 1)}), false},
		{"a value of 2^97 - 2 + fee, the amount and the change of 2^96 - 1 each: only the range of the value refuses it", unsW(unshieldOpts{valueBig: new(big.Int).Add(pow2(97), big.NewInt(998)), amountBig: new(big.Int).Sub(pow2(96), big.NewInt(1)), changeBig: new(big.Int).Sub(pow2(96), big.NewInt(1))}), false},
		{"a fee of 2^64, the sum holding", unsW(unshieldOpts{valueBig: new(big.Int).Add(pow2(64), big.NewInt(400_000)), feeBig: pow2(64), amount: 400_000, changeBig: big.NewInt(0)}), false},
		{"an address of 2^160", unsW(unshieldOpts{addressBig: pow2(160)}), false},
		{"an address of p-1", unsW(unshieldOpts{addressBig: minus(1)}), false},
		{"an amount of p-100 whose sum with the change and the fee wraps to the value", unsW(unshieldOpts{valueBig: new(big.Int).Sub(pow2(95), big.NewInt(50)), amountBig: minus(100), changeBig: pow2(95), fee: 50}), false},
		{"a wrong nullifier", unsW(unshieldOpts{tweak: func(w *UnshieldCircuit) { w.Nullifier = 5 }}), false},
		{"a fresh nullifier with the change note built for it (a double spend)", unsW(unshieldOpts{tweak: func(w *UnshieldCircuit) {
			fake := u(424242)
			w.Nullifier = bi(fake)
			w.NewChange = bi(hf(u(DomValue), hf(u(DomOwner), u(111)), hf(u(DomRho), fake, u(0)), u(1_099_000)))
		}}), false},
		{"a note root which holds no such note", unsW(unshieldOpts{tweak: func(w *UnshieldCircuit) { w.NoteRoot = 5 }}), false},
		{"another amount than the one the proof was made for", unsW(unshieldOpts{tweak: func(w *UnshieldCircuit) { w.Amount = big.NewInt(400_001) }}), false},
		{"the change note with the tag of a seat note", unsW(unshieldOpts{tweak: func(w *UnshieldCircuit) {
			nf := hf(u(DomNullif), u(111), u(222), u(1337))
			w.NewChange = bi(hf(u(DomNote), hf(u(DomOwner), u(111)), hf(u(DomRho), nf, u(0)), u(1_099_000), u(0), u(0), u(0), u(0), u(0)))
		}}), false},
	})
}

// A seat which exits at the size of a seat cannot bond again when there is a fee: the doc says so, the circuits agree.
func TestExitThenBondNeedsMoreThanASeat(t *testing.T) {
	const seat, fee = 1_000_000, 1_000
	value := uint64(seat - fee) // what the value note of an exit of exactly one seat holds: the balance after the fee
	if accepts(t, "bond", bondW(bondOpts{value: value, seatSize: seat, fee: fee})()) {
		t.Fatal("a value note under the seat and the fee bonded")
	}
	// a seat which earned: 1,000,000 + 10 reward - fee is still below 1,000,000 + fee; one which earned 2*fee bonds
	if !accepts(t, "bond", bondW(bondOpts{value: seat + fee, seatSize: seat, fee: fee})()) {
		t.Fatal("a value note of a seat and a fee did not bond")
	}
}

// Every public input of every circuit is bound by the proof: a proof verifies, and it does not verify when one input changes. The
// order of the inputs is the order of the fields of the struct (the fixture lists it too).
func TestBindsEveryPublicInput(t *testing.T) {
	for _, spec := range Specs {
		spec := spec
		t.Run(spec.Name, func(t *testing.T) {
			cs := systemOf(t, spec.Name)
			pk, vk, err := groth16.Setup(cs)
			if err != nil {
				t.Fatal(err)
			}
			a := spec.Default()
			full, err := frontend.NewWitness(a, ecc.BN254.ScalarField())
			if err != nil {
				t.Fatal(err)
			}
			pub, _ := full.Public()
			proof, err := groth16.Prove(cs, pk, full)
			if err != nil {
				t.Fatal(err)
			}
			if err := groth16.Verify(proof, vk, pub); err != nil {
				t.Fatal(err)
			}
			rt := reflect.TypeOf(a).Elem()
			n := 0
			for i := 0; i < rt.NumField(); i++ {
				if !strings.Contains(rt.Field(i).Tag.Get("gnark"), "public") {
					continue
				}
				n++
				b := spec.Default()
				fv := reflect.ValueOf(b).Elem().Field(i)
				fv.Set(reflect.ValueOf(add(fv.Interface(), big.NewInt(1))))
				fb, err := frontend.NewWitness(b, ecc.BN254.ScalarField())
				if err != nil {
					t.Fatal(err)
				}
				pb, _ := fb.Public()
				if groth16.Verify(proof, vk, pb) == nil {
					t.Fatalf("the proof verifies with another %s", rt.Field(i).Name)
				}
			}
			if want := len(pub.Vector().(fr.Vector)); n != want {
				t.Fatalf("%d public fields, %d public inputs", n, want)
			}
		})
	}
}

// The size of the register circuit is pinned (docs/zbft-stage-b.md and the README quote it): a change of core.go moves it, and the text moves with it.
func TestRegisterConstraintCount(t *testing.T) {
	if n := systemOf(t, "register").GetNbConstraints(); n != 25532 {
		t.Fatalf("the register circuit has %d constraints, 25532 in the docs", n)
	}
	for _, s := range Specs {
		t.Logf("%s: %d constraints", s.Name, systemOf(t, s.Name).GetNbConstraints())
	}
}
