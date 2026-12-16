package ledger

import (
	"encoding/binary"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
)

// The calldata of the operations (after the operation byte). Every field has a fixed size and the length of the input is exact: a
// decoder reads nothing it did not measure. A field element is 32 bytes, checked canonical by the operation; a proof is the 256 bytes
// of stageb.NewProof (A 64, B 128, C 64).
//
//	deposit:  commit (32), proof (256)
//	register: nullifier (32), new commit (32), term (8), note root (32), seal (20), bls (48), pop (96), seal signature (65), proof (256)
//	exit:     nullifier (32), new value note (32), note root (32), proof (256)
//	bond:     nullifier (32), new seat (32), new change (32), note root (32), proof (256)
//	unshield: nullifier (32), new change (32), note root (32), amount (32), address (20), proof (256)
const (
	ProofSize = 256

	DepositSize  = 32 + ProofSize
	RegisterSize = 32 + 32 + 8 + 32 + 20 + 48 + 96 + 65 + ProofSize
	ExitSize     = 32 + 32 + 32 + ProofSize
	BondSize     = 32 + 32 + 32 + 32 + ProofSize
	UnshieldSize = 32 + 32 + 32 + 32 + 20 + ProofSize
)

type reader struct{ b []byte }

func (r *reader) take(n int) []byte {
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}

func (r *reader) hash() common.Hash { return common.BytesToHash(r.take(32)) }

func (r *reader) proof() (*stageb.Proof, error) {
	p, err := stageb.NewProof(r.take(ProofSize))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInput, err)
	}
	return p, nil
}

func exact(in []byte, n int, what string) error {
	if len(in) != n {
		return fmt.Errorf("%w: a %s is %d bytes, not %d", ErrInput, what, n, len(in))
	}
	return nil
}

// DecodeDeposit reads the calldata of a deposit.
func DecodeDeposit(in []byte) (*DepositArgs, error) {
	if err := exact(in, DepositSize, "deposit"); err != nil {
		return nil, err
	}
	r := &reader{in}
	a := &DepositArgs{Commit: r.hash()}
	var err error
	a.Proof, err = r.proof()
	return a, err
}

// DecodeRegister reads the calldata of a registration.
func DecodeRegister(in []byte) (*RegisterArgs, error) {
	if err := exact(in, RegisterSize, "registration"); err != nil {
		return nil, err
	}
	r := &reader{in}
	a := &RegisterArgs{Nullifier: r.hash(), NewCommit: r.hash()}
	a.Term = binary.BigEndian.Uint64(r.take(8))
	a.NoteRoot = r.hash()
	a.Key = staking.AnonKey{Seal: common.BytesToAddress(r.take(20)), BLS: append([]byte(nil), r.take(48)...), POP: append([]byte(nil), r.take(96)...),
		SealSig: append([]byte(nil), r.take(65)...)}
	var err error
	a.Proof, err = r.proof()
	return a, err
}

// DecodeExit reads the calldata of an exit.
func DecodeExit(in []byte) (*ExitArgs, error) {
	if err := exact(in, ExitSize, "exit"); err != nil {
		return nil, err
	}
	r := &reader{in}
	a := &ExitArgs{Nullifier: r.hash(), NewCommit: r.hash(), NoteRoot: r.hash()}
	var err error
	a.Proof, err = r.proof()
	return a, err
}

// DecodeBond reads the calldata of a bond.
func DecodeBond(in []byte) (*BondArgs, error) {
	if err := exact(in, BondSize, "bond"); err != nil {
		return nil, err
	}
	r := &reader{in}
	a := &BondArgs{Nullifier: r.hash(), NewSeat: r.hash(), NewChange: r.hash(), NoteRoot: r.hash()}
	var err error
	a.Proof, err = r.proof()
	return a, err
}

// DecodeUnshield reads the calldata of an unshield.
func DecodeUnshield(in []byte) (*UnshieldArgs, error) {
	if err := exact(in, UnshieldSize, "unshield"); err != nil {
		return nil, err
	}
	r := &reader{in}
	a := &UnshieldArgs{Nullifier: r.hash(), NewChange: r.hash(), NoteRoot: r.hash()}
	a.Amount = new(big.Int).SetBytes(r.take(32))
	a.Address = common.BytesToAddress(r.take(20))
	var err error
	a.Proof, err = r.proof()
	return a, err
}
