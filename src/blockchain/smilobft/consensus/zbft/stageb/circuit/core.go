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
	DomValue   = 6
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

// slotsIn is the witness of the two key slots of a seat note, as register and exit take it.
type slotsIn struct {
	Kh, T, VerdictRoot, Reward, Rate [2]frontend.Variable
	AccPath                          *[2][DepthAcc]frontend.Variable
	VrPath, VrIdx                    *[2][DepthVerdict]frontend.Variable
}

// judgeSlots applies the verdicts of the judged slots of a seat note in the order of the slots, and returns the balance after them and,
// for each slot, 1 if the slot holds a key whose verdict is not out (the key which a register carries and an exit refuses). A slot is
// judged if its key is not empty and its term is below judgedCount; jc and acc must be the current values of the chain (the caller
// is the node: a stale count makes a judged slot look unjudged). A judged slot is proved to be in the accumulator and its leaf in the
// verdict tree. Both slots active need the terms in order (t0 < t1).
func (c *ctx) judgeSlots(s *slotsIn, jc, acc, bal0 frontend.Variable) (bal frontend.Variable, un [2]frontend.Variable, err error) {
	api := c.api
	bal = bal0
	api.ToBinary(bal, 96)
	var active, judged [2]frontend.Variable
	for i := 0; i < 2; i++ {
		active[i] = api.Sub(1, api.IsZero(s.Kh[i]))
		judged[i] = api.Mul(active[i], c.leq(api.Add(s.T[i], 1), jc))
		tb := api.ToBinary(s.T[i], DepthAcc)
		accRoot := c.merkle(s.VerdictRoot[i], s.AccPath[i][:], tb)
		api.AssertIsEqual(api.Mul(judged[i], api.Sub(accRoot, acc)), 0)
		leaf := c.h(DomVerdict, s.Kh[i], s.Reward[i], s.Rate[i])
		vr := c.merkle(leaf, s.VrPath[i][:], s.VrIdx[i][:])
		api.AssertIsEqual(api.Mul(judged[i], api.Sub(vr, s.VerdictRoot[i])), 0)

		api.ToBinary(s.Reward[i], 96) // a reward is a number of coins: without this the node alone keeps a leaf of the tree below 2^96
		// apply: penalty = floor(bal * rate / 10000), rate <= 10000
		api.AssertIsEqual(c.leq(s.Rate[i], 10000), 1)
		qr, herr := api.Compiler().NewHint(divHint, 2, bal, s.Rate[i])
		if herr != nil {
			return nil, un, herr
		}
		q, r := qr[0], qr[1]
		api.AssertIsEqual(api.Mul(bal, s.Rate[i]), api.Add(api.Mul(q, 10000), r))
		api.ToBinary(r, 14)
		api.AssertIsEqual(c.leq(api.Add(r, 1), 10000), 1)
		api.ToBinary(q, 96)
		bal = api.Select(judged[i], api.Sub(api.Add(bal, s.Reward[i]), q), bal)
		// no range check of bal here: it is below 2^96 (checked at the start), the reward below 2^96 and q <= bal (rate <= 10000, the equation
		// of the division holds as integers: q < 2^96, r < 2^14), so bal + reward - q is in [0, 2^97) and the next division stays below p;
		// the caller's final range check bounds the end
	}
	un[0] = api.Mul(active[0], api.Sub(1, judged[0]))
	un[1] = api.Mul(active[1], api.Sub(1, judged[1]))
	both := api.Mul(active[0], active[1])
	api.AssertIsEqual(api.Mul(both, api.Sub(1, c.leq(api.Add(s.T[0], 1), s.T[1]))), 0)
	return bal, un, nil
}
