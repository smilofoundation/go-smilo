package circuit

import (
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/std/permutation/poseidon2"
)

// ExitCircuit: spend a seat note into a value note. Every key of the note has its verdict applied (none may be unjudged) and the
// seat must be older than the verdict list of its birth term (born < JudgedCount): see docs/zbft-stage-b.md, "Exit".
// There is no floor: a seat under it exits too. The node fills VerdictAcc and JudgedCount (the current values of the chain, read
// together), Domain, Fee and Relayer; the holder gives Nullifier, NewCommit and NoteRoot.
type ExitCircuit struct {
	Nullifier   frontend.Variable `gnark:",public"`
	NewCommit   frontend.Variable `gnark:",public"` // the value note: h(6, owner, h(7, nf, 0), value)
	NoteRoot    frontend.Variable `gnark:",public"`
	VerdictAcc  frontend.Variable `gnark:",public"`
	JudgedCount frontend.Variable `gnark:",public"`
	Domain      frontend.Variable `gnark:",public"`
	Fee         frontend.Variable `gnark:",public"`
	Relayer     frontend.Variable `gnark:",public"`

	Nk, Rho, Bal, Born frontend.Variable
	Kh, T              [2]frontend.Variable
	NotePath           [DepthNote]frontend.Variable
	NoteIdx            [DepthNote]frontend.Variable

	VerdictRoot [2]frontend.Variable
	AccPath     [2][DepthAcc]frontend.Variable
	Reward      [2]frontend.Variable
	Rate        [2]frontend.Variable
	VrPath      [2][DepthVerdict]frontend.Variable
	VrIdx       [2][DepthVerdict]frontend.Variable
}

func (cir *ExitCircuit) Define(api frontend.API) error {
	perm, err := poseidon2.NewPoseidon2(api)
	if err != nil {
		return err
	}
	c := &ctx{api: api, perm: perm}

	owner := c.h(DomOwner, cir.Nk)
	oldCommit := c.h(DomNote, owner, cir.Rho, cir.Bal, cir.Born, cir.Kh[0], cir.T[0], cir.Kh[1], cir.T[1])
	api.AssertIsEqual(c.merkle(oldCommit, cir.NotePath[:], cir.NoteIdx[:]), cir.NoteRoot)
	api.AssertIsEqual(c.h(DomNullif, cir.Nk, cir.Rho, cir.Domain), cir.Nullifier)

	bal, un, err := c.judgeSlots(&slotsIn{Kh: cir.Kh, T: cir.T, VerdictRoot: cir.VerdictRoot, Reward: cir.Reward, Rate: cir.Rate,
		AccPath: &cir.AccPath, VrPath: &cir.VrPath, VrIdx: &cir.VrIdx}, cir.JudgedCount, cir.VerdictAcc, cir.Bal)
	if err != nil {
		return err
	}
	// no key whose verdict is not out, in either slot (each alone: the product of the two would let one through)
	api.AssertIsEqual(un[0], 0)
	api.AssertIsEqual(un[1], 0)
	// the verdict list of the birth term is out: a seat which never registered has no key, and without this it could leave at once
	api.ToBinary(cir.Born, 16) // a term (no wrap of born + 1)
	api.AssertIsEqual(c.leq(api.Add(cir.Born, 1), cir.JudgedCount), 1)

	api.ToBinary(cir.Fee, 64)
	bal = api.Sub(bal, cir.Fee)
	api.ToBinary(bal, 96) // the value is not negative and below 2^96 (a note which cannot pay the fee does not exit)

	rhoOut := c.h(DomRho, cir.Nullifier, 0)
	api.AssertIsEqual(c.h(DomValue, owner, rhoOut, bal), cir.NewCommit)
	c.h(DomBind, cir.Relayer, cir.Nullifier) // a public input which no constraint uses is not bound: the hash uses it
	return nil
}
