package stageb

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
)

// RegisterInputs are the public inputs of the registration circuit (circuit/circuit.go, RegCircuit), in the order of its struct. The
// node fills every one of them from the state and the genesis, except the three the registrant names (the nullifier, the new note and
// the new key hash with its term): the relayer is the sender of the transaction.
type RegisterInputs struct {
	Nullifier   fr.Element
	NewCommit   fr.Element
	NewKeyHash  fr.Element
	NewTerm     uint64     // below 2^16, above the terms of the keys of the note (the circuit checks the latter)
	NoteRoot    fr.Element // a root of the ring of the note tree
	VerdictAcc  fr.Element // the root of the accumulator now
	JudgedCount uint64     // the terms with a verdict list
	Domain      fr.Element // the one constant of the chain
	SeatFloor   *big.Int   // below 2^96
	Fee         *big.Int   // the fee of the relayer, below 2^64
	Relayer     common.Address
}

// NumRegisterInputs is the number of public inputs of the registration circuit.
const NumRegisterInputs = 11

var ErrInputRange = errors.New("stageb: a public input is out of its range")

// Vector gives the public inputs in the order of the circuit, as numbers below the order of the field.
func (r *RegisterInputs) Vector() ([]*big.Int, error) {
	if r.NewTerm >= MaxTerms || r.JudgedCount > MaxTerms {
		return nil, fmt.Errorf("%w: term %d, judged count %d", ErrInputRange, r.NewTerm, r.JudgedCount)
	}
	if r.SeatFloor == nil || r.SeatFloor.Sign() < 0 || r.SeatFloor.BitLen() > MaxBalanceBits {
		return nil, fmt.Errorf("%w: the seat floor", ErrInputRange)
	}
	if r.Fee == nil || r.Fee.Sign() < 0 || r.Fee.BitLen() > 64 {
		return nil, fmt.Errorf("%w: the fee", ErrInputRange)
	}
	be := func(e *fr.Element) *big.Int { return e.BigInt(new(big.Int)) }
	return []*big.Int{
		be(&r.Nullifier), be(&r.NewCommit), be(&r.NewKeyHash), new(big.Int).SetUint64(r.NewTerm), be(&r.NoteRoot), be(&r.VerdictAcc),
		new(big.Int).SetUint64(r.JudgedCount), be(&r.Domain), new(big.Int).Set(r.SeatFloor), new(big.Int).Set(r.Fee),
		new(big.Int).SetBytes(r.Relayer[:]),
	}, nil
}

// VerifyRegister checks a registration proof against its public inputs.
func (v *VerifyingKey) VerifyRegister(p *Proof, in *RegisterInputs) error {
	if v.nPublicInputs != NumRegisterInputs {
		return fmt.Errorf("stageb: the key has %d public inputs, a registration has %d", v.nPublicInputs, NumRegisterInputs)
	}
	vec, err := in.Vector()
	if err != nil {
		return err
	}
	return v.Verify(p, vec)
}
