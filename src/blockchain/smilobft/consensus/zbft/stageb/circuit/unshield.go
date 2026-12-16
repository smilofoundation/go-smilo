package circuit

import (
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/std/permutation/poseidon2"
)

// UnshieldCircuit: spend a value note, pay a public Amount to a public Address and keep a change value note:
// v = Amount + change + fee. The node credits the coin to Address directly (no call). It fills Domain, Fee and Relayer; the holder
// gives Nullifier, NewChange, NoteRoot, Amount and Address (both bound by the proof, so a relayer cannot change them: the address by its
// range check of 160 bits, which is a constraint on the input, the amount by the sum).
type UnshieldCircuit struct {
	Nullifier frontend.Variable `gnark:",public"`
	NewChange frontend.Variable `gnark:",public"` // h(6, owner, h(7, nf, 0), change)
	NoteRoot  frontend.Variable `gnark:",public"`
	Domain    frontend.Variable `gnark:",public"`
	Amount    frontend.Variable `gnark:",public"`
	Address   frontend.Variable `gnark:",public"` // below 2^160
	Fee       frontend.Variable `gnark:",public"`
	Relayer   frontend.Variable `gnark:",public"`

	Nk, Rho, Value, Change frontend.Variable
	NotePath               [DepthNote]frontend.Variable
	NoteIdx                [DepthNote]frontend.Variable
}

func (cir *UnshieldCircuit) Define(api frontend.API) error {
	perm, err := poseidon2.NewPoseidon2(api)
	if err != nil {
		return err
	}
	c := &ctx{api: api, perm: perm}

	owner := c.h(DomOwner, cir.Nk)
	api.AssertIsEqual(c.merkle(c.h(DomValue, owner, cir.Rho, cir.Value), cir.NotePath[:], cir.NoteIdx[:]), cir.NoteRoot)
	api.AssertIsEqual(c.h(DomNullif, cir.Nk, cir.Rho, cir.Domain), cir.Nullifier)

	api.ToBinary(cir.Value, 96)
	api.ToBinary(cir.Amount, 96)
	api.ToBinary(cir.Change, 96)
	api.ToBinary(cir.Fee, 64)
	api.AssertIsEqual(cir.Value, api.Add(cir.Amount, cir.Change, cir.Fee))
	api.ToBinary(cir.Address, 160)

	rho0 := c.h(DomRho, cir.Nullifier, 0)
	api.AssertIsEqual(c.h(DomValue, owner, rho0, cir.Change), cir.NewChange)
	c.h(DomBind, cir.Relayer, cir.Nullifier)
	return nil
}
