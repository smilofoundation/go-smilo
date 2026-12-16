package circuit

import (
	"math/big"

	"github.com/consensys/gnark/constraint/solver"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/std/permutation/poseidon2"
)

const (
	DepthNote    = 32
	DepthAcc     = 16
	DepthVerdict = 16
)

const (
	DomNote    = 1
	DomNullif  = 2
	DomOwner   = 3
	DomVerdict = 4
	DomRho     = 7
	DomBind    = 8
)

func init() { solver.RegisterHint(divHint) }

// hintAnswers is a hook of the tests: it makes the division hint lie (the answer for the pair balance, rate), so that the tests can show
// that the circuit refuses every lie. It is empty in a prover (the hint is then the honest division); the hash of this file is in
// the fixture, so a change of it is a change of the circuit.
var hintAnswers map[string][2]*big.Int

func hintKey(bal, rate *big.Int) string { return bal.String() + "/" + rate.String() }

// divHint: inputs bal, rate(bps) -> q = floor(bal*rate/10000), r = remainder
func divHint(_ *big.Int, in []*big.Int, out []*big.Int) error {
	n := new(big.Int).Mul(in[0], in[1])
	q, r := new(big.Int).QuoRem(n, big.NewInt(10000), new(big.Int))
	if lie, ok := hintAnswers[hintKey(in[0], in[1])]; ok {
		q, r = lie[0], lie[1]
	}
	out[0].Set(q)
	out[1].Set(r)
	return nil
}

// RegCircuit: spend one seat note, apply the verdicts of its judged keys, pay the relayer, register a new term key.
type RegCircuit struct {
	// public
	Nullifier   frontend.Variable `gnark:",public"`
	NewCommit   frontend.Variable `gnark:",public"`
	NewKeyHash  frontend.Variable `gnark:",public"`
	NewTerm     frontend.Variable `gnark:",public"`
	NoteRoot    frontend.Variable `gnark:",public"`
	VerdictAcc  frontend.Variable `gnark:",public"`
	JudgedCount frontend.Variable `gnark:",public"` // the terms 0..JudgedCount-1 have a verdict list
	Domain      frontend.Variable `gnark:",public"`
	SeatFloor   frontend.Variable `gnark:",public"`
	Fee         frontend.Variable `gnark:",public"`
	Relayer     frontend.Variable `gnark:",public"` // the address which gets the fee: a copy of the transaction by another sender pays nobody

	// the note
	Nk, Rho, Bal, Born frontend.Variable
	Kh, T              [2]frontend.Variable
	NotePath           [DepthNote]frontend.Variable
	NoteIdx            [DepthNote]frontend.Variable

	// verdict per slot
	VerdictRoot [2]frontend.Variable
	AccPath     [2][DepthAcc]frontend.Variable
	Reward      [2]frontend.Variable
	Rate        [2]frontend.Variable
	VrPath      [2][DepthVerdict]frontend.Variable
	VrIdx       [2][DepthVerdict]frontend.Variable
}

type ctx struct {
	api  frontend.API
	perm *poseidon2.Permutation
}

func (c *ctx) h(in ...frontend.Variable) frontend.Variable {
	st := frontend.Variable(0)
	for _, x := range in {
		st = c.perm.Compress(st, x)
	}
	return st
}

// leqN returns 1 if a <= b, both range checked to n bits
func (c *ctx) leqN(a, b frontend.Variable, n int) frontend.Variable {
	c.api.ToBinary(a, n)
	c.api.ToBinary(b, n)
	two := new(big.Int).Lsh(big.NewInt(1), uint(n))
	bits := c.api.ToBinary(c.api.Add(c.api.Sub(b, a), two), n+1)
	return bits[n]
}
func (c *ctx) leq(a, b frontend.Variable) frontend.Variable { return c.leqN(a, b, 32) }

func (c *ctx) merkle(leaf frontend.Variable, path, idx []frontend.Variable) frontend.Variable {
	cur := leaf
	for i := range path {
		c.api.AssertIsBoolean(idx[i])
		l := c.api.Select(idx[i], path[i], cur)
		r := c.api.Select(idx[i], cur, path[i])
		cur = c.perm.Compress(l, r)
	}
	return cur
}

func (cir *RegCircuit) Define(api frontend.API) error {
	perm, err := poseidon2.NewPoseidon2(api)
	if err != nil {
		return err
	}
	c := &ctx{api: api, perm: perm}

	owner := c.h(DomOwner, cir.Nk)
	oldCommit := c.h(DomNote, owner, cir.Rho, cir.Bal, cir.Born, cir.Kh[0], cir.T[0], cir.Kh[1], cir.T[1])
	api.AssertIsEqual(c.merkle(oldCommit, cir.NotePath[:], cir.NoteIdx[:]), cir.NoteRoot)
	api.AssertIsEqual(c.h(DomNullif, cir.Nk, cir.Rho, cir.Domain), cir.Nullifier)

	bal := cir.Bal
	api.ToBinary(bal, 96)
	var active, judged [2]frontend.Variable
	for i := 0; i < 2; i++ {
		active[i] = api.Sub(1, api.IsZero(cir.Kh[i]))
		judged[i] = api.Mul(active[i], c.leq(api.Add(cir.T[i], 1), cir.JudgedCount))
		tb := api.ToBinary(cir.T[i], DepthAcc)
		accRoot := c.merkle(cir.VerdictRoot[i], cir.AccPath[i][:], tb)
		api.AssertIsEqual(api.Mul(judged[i], api.Sub(accRoot, cir.VerdictAcc)), 0)
		leaf := c.h(DomVerdict, cir.Kh[i], cir.Reward[i], cir.Rate[i])
		vr := c.merkle(leaf, cir.VrPath[i][:], cir.VrIdx[i][:])
		api.AssertIsEqual(api.Mul(judged[i], api.Sub(vr, cir.VerdictRoot[i])), 0)

		// apply: penalty = floor(bal * rate / 10000), rate <= 10000
		api.AssertIsEqual(c.leq(cir.Rate[i], 10000), 1)
		qr, err := api.Compiler().NewHint(divHint, 2, bal, cir.Rate[i])
		if err != nil {
			return err
		}
		q, r := qr[0], qr[1]
		api.AssertIsEqual(api.Mul(bal, cir.Rate[i]), api.Add(api.Mul(q, 10000), r))
		api.ToBinary(r, 14)
		api.AssertIsEqual(c.leq(api.Add(r, 1), 10000), 1)
		api.ToBinary(q, 96)
		bal = api.Select(judged[i], api.Sub(api.Add(bal, cir.Reward[i]), q), bal)
		api.ToBinary(bal, 97) // no wrap, the balance stays below 2^96 (see the final check)
	}
	un0 := api.Mul(active[0], api.Sub(1, judged[0]))
	un1 := api.Mul(active[1], api.Sub(1, judged[1]))
	api.AssertIsEqual(api.Mul(un0, un1), 0) // two unjudged keys cannot register
	both := api.Mul(active[0], active[1])
	api.AssertIsEqual(api.Mul(both, api.Sub(1, c.leq(api.Add(cir.T[0], 1), cir.T[1]))), 0)

	carryKh := api.Add(api.Mul(un0, cir.Kh[0]), api.Mul(un1, cir.Kh[1]))
	carryT := api.Add(api.Mul(un0, cir.T[0]), api.Mul(un1, cir.T[1]))

	// the relayer is paid from the note
	api.ToBinary(cir.Fee, 64)
	bal = api.Sub(bal, cir.Fee)
	api.ToBinary(bal, 96)
	api.AssertIsEqual(c.leqN(cir.SeatFloor, bal, 96), 1)

	api.AssertIsEqual(api.IsZero(cir.NewKeyHash), 0)
	api.AssertIsEqual(api.IsZero(api.Sub(cir.NewKeyHash, carryKh)), 0)
	api.ToBinary(cir.NewTerm, 16)
	api.AssertIsEqual(c.leq(api.Add(cir.T[0], 1), cir.NewTerm), 1)
	api.AssertIsEqual(c.leq(api.Add(cir.T[1], 1), cir.NewTerm), 1)

	// the rho of the output is derived from the nullifier and the index of the output (a second output would have index 1)
	rhoOut := c.h(DomRho, cir.Nullifier, 0)
	api.AssertIsEqual(c.h(DomNote, owner, rhoOut, bal, cir.Born, carryKh, carryT, cir.NewKeyHash, cir.NewTerm), cir.NewCommit)
	// a public input which no constraint uses is not bound by Groth16 (its key element is zero): use it in a hash
	bind := c.h(DomBind, cir.Relayer, cir.Nullifier)
	api.AssertIsEqual(api.IsZero(bind), 0)
	return nil
}
