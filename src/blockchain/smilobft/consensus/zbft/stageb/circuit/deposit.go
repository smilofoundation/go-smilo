package circuit

import (
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/std/permutation/poseidon2"
)

// DepositCircuit: a public coin becomes a seat note. The commitment is that of a seat with no key and exactly SeatSize, born in the
// term Born. The node fills Rho (a hash of the origin, the nonce and the index of the deposit), SeatSize (from the genesis, never from
// the transaction) and Born (the term of the block); the depositor gives Commit. There is no nullifier and no domain: nothing is spent.
type DepositCircuit struct {
	Commit   frontend.Variable `gnark:",public"`
	Rho      frontend.Variable `gnark:",public"`
	SeatSize frontend.Variable `gnark:",public"`
	Born     frontend.Variable `gnark:",public"`

	Nk frontend.Variable
}

func (cir *DepositCircuit) Define(api frontend.API) error {
	perm, err := poseidon2.NewPoseidon2(api)
	if err != nil {
		return err
	}
	c := &ctx{api: api, perm: perm}
	api.ToBinary(cir.SeatSize, 96)
	api.ToBinary(cir.Born, 16)
	owner := c.h(DomOwner, cir.Nk)
	api.AssertIsEqual(c.h(DomNote, owner, cir.Rho, cir.SeatSize, cir.Born, 0, 0, 0, 0), cir.Commit)
	return nil
}
