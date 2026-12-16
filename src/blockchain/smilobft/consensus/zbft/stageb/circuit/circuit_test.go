package circuit

import (
	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"math/big"
	"sync"
	"testing"

	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark/backend/groth16"
	"github.com/consensys/gnark/constraint"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/r1cs"
)

var (
	once sync.Once
	ccs  constraint.ConstraintSystem
)

func system(t testing.TB) constraint.ConstraintSystem {
	once.Do(func() {
		var cir RegCircuit
		var err error
		ccs, err = frontend.Compile(ecc.BN254.ScalarField(), r1cs.NewBuilder, &cir)
		if err != nil {
			t.Fatal(err)
		}
	})
	return ccs
}

// The rules of the register circuit (docs/zbft-stage-b.md, "Register"): what the constraint system accepts and what it refuses. A
// refused case changes one thing from an accepted one and builds the new note as the cheater would, so it is the constraint of that
// rule which refuses it and no other (the mutants of mutants.sh show it).
func cases() []struct {
	name string
	o    opts
	want bool
} {
	return []struct {
		name string
		o    opts
		want bool
	}{
		{"honest: slot 0 judged with a reward, slot 1 carried", opts{}, true},
		{"silent verdict: 1% penalty, no reward", opts{rate: [2]uint64{100}}, true},
		{"penalty 99.9% leaves exactly one seat floor (1000)", opts{rate: [2]uint64{9990}}, true},
		{"penalty with a reward at the same time (rate 5%, reward 10)", opts{rate: [2]uint64{500}, reward: [2]uint64{10}}, true},
		{"relayer fee 5,000 is taken from the balance", opts{fee: 5000}, true},
		{"balance of 2^62 works", opts{bal: 1 << 62}, true},
		{"remainder 9999 (balance 3333, rate 3)", opts{bal: 3333, rate: [2]uint64{3}, floor: 1}, true},
		{"both slots judged, the second penalty is on the balance after the first reward", opts{judgedCount: 8, reward: [2]uint64{10, 7}, rate: [2]uint64{0, 100}}, true},
		{"slot 0 empty, slot 1 active and unjudged: carried", opts{empty0: true}, true},
		{"both slots empty (a seat with no key)", opts{empty0: true, empty1: true}, true},
		{"slot 0 unjudged and slot 1 empty: carried", opts{t0: 6, empty1: true}, true},
		{"a large balance and a large fee", opts{bal: 1 << 62, fee: 1 << 40}, true},

		{"the note claims a fee which was not taken", opts{fee: 5000, claimDelta: 5000}, false},
		{"the note claims one unit more", opts{claimDelta: 1}, false},
		{"penalty 100%: the balance is under the floor", opts{rate: [2]uint64{10000}}, false},
		{"rate above 100% in the leaf, the balance stays positive", opts{rate: [2]uint64{10001}, reward: [2]uint64{2_000_000}}, false},
		{"wrong nullifier", opts{wrongNf: true}, false},
		{"a reward which is not in the verdict tree", opts{forgeReward: true}, false},
		{"a verdict root which is not in the accumulator", opts{forgeAcc: true}, false},
		{"the division is one short and the remainder is 10000", opts{rate: [2]uint64{500}, evilQ: [2]int64{-1}}, false},
		{"the remainder is p - 1 (the penalty one unit over)", opts{bal: 3333, rate: [2]uint64{3}, floor: 1, evilQ: [2]int64{1}}, false},
		{"the division does not hold as an equation", opts{rate: [2]uint64{500}, evilEq: 1}, false},
		{"both keys unjudged, the earlier one dropped (an escape from its verdict)", opts{judgedCount: 5}, false},
		{"both keys unjudged, the new note carries the sum of the key hashes and the terms, a key nobody has (an escape from both verdicts)", opts{judgedCount: 5, carry: &[2]uint64{9001 + 9002, 11}}, false},
		{"the hint answers a huge quotient and a remainder one above, the equation holds modulo p", opts{rate: [2]uint64{500}, evilBigQ: true}, false},
		{"new term equal to the term of the carried key", opts{newTerm: 6}, false},
		{"new term equal to the term of the only key (slot 1 empty)", opts{t0: 7, empty1: true, newTerm: 7}, false},
		{"new term 65536 (outside the accumulator)", opts{newTerm: 65536}, false},
		{"new key equal to the carried key", opts{newKh: 9002}, false},
		{"new key hash zero", opts{zeroKey: true}, false},
		{"balance below the floor", opts{floor: 2000000}, false},
		{"fee larger than the balance", opts{fee: 2000000}, false},
		{"negative fee (p - 5000): the note would gain", opts{negFee: true}, false},
		// The cheats below build the new note to match the lie, so the constraint of the rule is the only thing which refuses them: the
		// mutants of mutants.sh show that each of these cases flips when its rule is taken out.
		{"a fresh nullifier with the new note built for it (a double spend)", opts{tweak: func(w *RegCircuit) {
			fake := u(424242)
			w.Nullifier = bi(fake)
			w.NewCommit = commitFor(fake, 1_000_010, 9002, 6, 9003, 7)
		}}, false},
		{"a forged reward with the new note built for it", opts{tweak: func(w *RegCircuit) {
			w.Reward[0] = 999999 + 10
			nf := hf(u(DomNullif), u(111), u(222), u(1337))
			w.NewCommit = commitFor(nf, 1_000_000+999999+10, 9002, 6, 9003, 7)
		}}, false},
		{"a verdict tree of its own with a big reward (the path inside it is valid, the one in the accumulator is not)", opts{tweak: func(w *RegCircuit) {
			leaf := hf(u(DomVerdict), u(9001), u(999999+10), u(0))
			vt := newSparse(DepthVerdict, map[uint64]fr.Element{77: leaf})
			w.Reward[0] = 999999 + 10
			w.VerdictRoot[0] = bi(vt.root())
			vsib, vbits := vt.path(77)
			for i := 0; i < DepthVerdict; i++ {
				w.VrPath[0][i] = bi(vsib[i])
				w.VrIdx[0][i] = vbits[i]
			}
			nf := hf(u(DomNullif), u(111), u(222), u(1337))
			w.NewCommit = commitFor(nf, 1_000_000+999999+10, 9002, 6, 9003, 7)
		}}, false},
		{"a note root which holds no such note", opts{tweak: func(w *RegCircuit) { w.NoteRoot = 5 }}, false},
		{"both slots judged, the terms in the wrong order", opts{t0: 6, t1: 5, judgedCount: 8, reward: [2]uint64{10, 7}, newTerm: 9}, false},
		{"both slots judged, the same term twice (both leaves are in the one list of the term)", opts{t0: 5, t1: 5, judgedCount: 8, reward: [2]uint64{10, 7}, newTerm: 9}, false},
		{"both slots judged, in order (control of the two above)", opts{t0: 5, t1: 6, judgedCount: 8, reward: [2]uint64{10, 7}, newTerm: 9}, true},
		{"judged count 2^32", opts{tweak: func(w *RegCircuit) { w.JudgedCount = new(big.Int).Lsh(big.NewInt(1), 32) }}, false},
		{"judged count p-1", opts{tweak: func(w *RegCircuit) { w.JudgedCount = new(big.Int).Sub(fr.Modulus(), big.NewInt(1)) }}, false},
		{"a key term of p-1", opts{tweak: func(w *RegCircuit) { w.T[1] = new(big.Int).Sub(fr.Modulus(), big.NewInt(1)) }}, false},
		{"new term 65535 is the last one", opts{newTerm: 65535}, true},
		{"a fee of 2^64, the balance and the new note consistent", opts{bigBal: new(big.Int).Lsh(big.NewInt(1), 90), feeBig: new(big.Int).Lsh(big.NewInt(1), 64)}, false},
		{"a fee of 2^64-1 is the largest", opts{bigBal: new(big.Int).Lsh(big.NewInt(1), 90), feeBig: new(big.Int).SetUint64(^uint64(0))}, true},

		{"a balance above 2^96 which the fee brings below it", opts{bigBal: new(big.Int).Add(new(big.Int).Lsh(big.NewInt(1), 96), big.NewInt(5000)), fee: 10000}, false},
	}
}

func TestCases(t *testing.T) {
	cs := system(t)
	for _, c := range cases() {
		c := c
		t.Run(c.name, func(t *testing.T) {
			w := build(c.o)
			fw, err := frontend.NewWitness(&w, ecc.BN254.ScalarField())
			if err != nil {
				t.Fatal(err)
			}
			got := cs.IsSolved(fw) == nil
			hintAnswers = nil
			if got != c.want {
				t.Fatalf("solved=%v, expected %v", got, c.want)
			}
		})
	}
}

// A proof verifies, and it does not verify when any one of the public inputs is changed: no public input is left unbound.
func TestProofBindsEveryPublicInput(t *testing.T) {
	cs := system(t)
	pk, vk, err := groth16.Setup(cs)
	if err != nil {
		t.Fatal(err)
	}
	a := build(opts{})
	full, err := frontend.NewWitness(&a, ecc.BN254.ScalarField())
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
	one := big.NewInt(1)
	change := map[string]func(a *RegCircuit){
		"Nullifier":   func(a *RegCircuit) { a.Nullifier = add(a.Nullifier, one) },
		"NewCommit":   func(a *RegCircuit) { a.NewCommit = add(a.NewCommit, one) },
		"NewKeyHash":  func(a *RegCircuit) { a.NewKeyHash = add(a.NewKeyHash, one) },
		"NewTerm":     func(a *RegCircuit) { a.NewTerm = add(a.NewTerm, one) },
		"NoteRoot":    func(a *RegCircuit) { a.NoteRoot = add(a.NoteRoot, one) },
		"VerdictAcc":  func(a *RegCircuit) { a.VerdictAcc = add(a.VerdictAcc, one) },
		"JudgedCount": func(a *RegCircuit) { a.JudgedCount = add(a.JudgedCount, one) },
		"Domain":      func(a *RegCircuit) { a.Domain = add(a.Domain, one) },
		"SeatFloor":   func(a *RegCircuit) { a.SeatFloor = add(a.SeatFloor, one) },
		"Fee":         func(a *RegCircuit) { a.Fee = add(a.Fee, one) },
		"Relayer":     func(a *RegCircuit) { a.Relayer = add(a.Relayer, one) },
	}
	if len(change) != 11 {
		t.Fatalf("the circuit has 11 public inputs, the test changes %d", len(change))
	}
	for name, f := range change {
		b := build(opts{})
		f(&b)
		fb, err := frontend.NewWitness(&b, ecc.BN254.ScalarField())
		if err != nil {
			t.Fatal(err)
		}
		pb, _ := fb.Public()
		if groth16.Verify(proof, vk, pb) == nil {
			t.Fatalf("the proof verifies with another %s", name)
		}
	}
}

func add(x frontend.Variable, d *big.Int) frontend.Variable {
	var b *big.Int
	switch v := x.(type) {
	case *big.Int:
		b = v
	case uint64:
		b = new(big.Int).SetUint64(v)
	case int:
		b = big.NewInt(int64(v))
	default:
		panic("the public input has an unexpected type")
	}
	return new(big.Int).Add(b, d)
}
