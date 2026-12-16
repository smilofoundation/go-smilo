package circuit

import (
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/std/permutation/poseidon2"
)

// BondCircuit: spend a value note into a seat note of exactly SeatSize, born in the term Term, and a change value note:
// v = SeatSize + change + fee. A value note below SeatSize + fee cannot bond (there is no top up and no join: docs/zbft-stage-b.md).
// The node fills Term, SeatSize (from the genesis), Domain, Fee and Relayer; the holder gives Nullifier, NewSeat, NewChange, NoteRoot.
type BondCircuit struct {
	Nullifier frontend.Variable `gnark:",public"`
	NewSeat   frontend.Variable `gnark:",public"` // h(1, owner, h(7, nf, 0), SeatSize, Term, 0, 0, 0, 0)
	NewChange frontend.Variable `gnark:",public"` // h(6, owner, h(7, nf, 1), change)
	NoteRoot  frontend.Variable `gnark:",public"`
	Domain    frontend.Variable `gnark:",public"`
	Fee       frontend.Variable `gnark:",public"`
	Relayer   frontend.Variable `gnark:",public"`
	Term      frontend.Variable `gnark:",public"`
	SeatSize  frontend.Variable `gnark:",public"`

	Nk, Rho, Value, Change frontend.Variable
	NotePath               [DepthNote]frontend.Variable
	NoteIdx                [DepthNote]frontend.Variable
}

func (cir *BondCircuit) Define(api frontend.API) error {
	perm, err := poseidon2.NewPoseidon2(api)
	if err != nil {
		return err
	}
	c := &ctx{api: api, perm: perm}

	owner := c.h(DomOwner, cir.Nk)
	api.AssertIsEqual(c.merkle(c.h(DomValue, owner, cir.Rho, cir.Value), cir.NotePath[:], cir.NoteIdx[:]), cir.NoteRoot)
	api.AssertIsEqual(c.h(DomNullif, cir.Nk, cir.Rho, cir.Domain), cir.Nullifier)

	// each term of the sum is range checked, so the sum cannot wrap in the field
	api.ToBinary(cir.Value, 96)
	api.ToBinary(cir.SeatSize, 96)
	api.ToBinary(cir.Change, 96)
	api.ToBinary(cir.Fee, 64)
	api.AssertIsEqual(cir.Value, api.Add(cir.SeatSize, cir.Change, cir.Fee))
	api.ToBinary(cir.Term, 16)

	rho0 := c.h(DomRho, cir.Nullifier, 0)
	rho1 := c.h(DomRho, cir.Nullifier, 1)
	api.AssertIsEqual(c.h(DomNote, owner, rho0, cir.SeatSize, cir.Term, 0, 0, 0, 0), cir.NewSeat)
	api.AssertIsEqual(c.h(DomValue, owner, rho1, cir.Change), cir.NewChange)
	c.h(DomBind, cir.Relayer, cir.Nullifier)
	return nil
}
