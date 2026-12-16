package circuit

import (
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/std/permutation/poseidon2"
)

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

	bal, un, err := c.judgeSlots(&slotsIn{Kh: cir.Kh, T: cir.T, VerdictRoot: cir.VerdictRoot, Reward: cir.Reward, Rate: cir.Rate,
		AccPath: &cir.AccPath, VrPath: &cir.VrPath, VrIdx: &cir.VrIdx}, cir.JudgedCount, cir.VerdictAcc, cir.Bal)
	if err != nil {
		return err
	}
	un0, un1 := un[0], un[1]
	api.AssertIsEqual(api.Mul(un0, un1), 0) // two unjudged keys cannot register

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
