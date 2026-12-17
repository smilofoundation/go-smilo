package ledger

import (
	"fmt"
	"math/big"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
)

// The public inputs of the four anonymous operations. The node fills every one but what the holder names: the ops and Prepare build them
// here, so that a block which is checked in a pre-pass and then executed asks the verifier the same question (and the cache of the verifier
// answers the second time).

func (l *Ledger) registerInputs(nf, newCommit, keyHash, root fr.Element, term uint64, relayer common.Address) *stageb.RegisterInputs {
	return &stageb.RegisterInputs{Nullifier: nf, NewCommit: newCommit, NewKeyHash: keyHash, NewTerm: term, NoteRoot: root, VerdictAcc: l.verd.Acc(),
		JudgedCount: l.verd.JudgedCount(), Domain: l.domain, SeatFloor: l.SeatFloor(), Fee: new(big.Int).Set(l.cfg.RelayFee), Relayer: relayer}
}

func (l *Ledger) exitInputs(nf, newCommit, root fr.Element, relayer common.Address) *stageb.ExitInputs {
	return &stageb.ExitInputs{Nullifier: nf, NewCommit: newCommit, NoteRoot: root, VerdictAcc: l.verd.Acc(), JudgedCount: l.verd.JudgedCount(),
		Domain: l.domain, Fee: new(big.Int).Set(l.cfg.RelayFee), Relayer: relayer}
}

func (l *Ledger) bondInputs(nf, newSeat, newChange, root fr.Element, relayer common.Address, height uint64) *stageb.BondInputs {
	return &stageb.BondInputs{Nullifier: nf, NewSeat: newSeat, NewChange: newChange, NoteRoot: root, Domain: l.domain, Fee: new(big.Int).Set(l.cfg.RelayFee),
		Relayer: relayer, Term: l.p.TermOf(height), SeatSize: new(big.Int).Set(l.p.SeatSize)}
}

func (l *Ledger) unshieldInputs(nf, newChange, root fr.Element, amount *big.Int, address, relayer common.Address) *stageb.UnshieldInputs {
	return &stageb.UnshieldInputs{Nullifier: nf, NewChange: newChange, NoteRoot: root, Domain: l.domain, Amount: new(big.Int).Set(amount), Address: address,
		Fee: new(big.Int).Set(l.cfg.RelayFee), Relayer: relayer}
}

// Prepare reads what an anonymous operation (the op byte and its calldata, as in the EVM) asks of the verifier, from the state as it is now,
// and returns the check of the proof alone, to be run later or on another goroutine (it reads no state): the pre-pass of a block verifies
// every proof of the block in parallel, and the execution of each transaction then finds the answer in the cache of the verifier. The public
// inputs do not change inside a block (the verdict accumulator and the judged count move at the end of a block, the seat floor, the fee, the
// domain and the term come from the config and the height), so the pre-pass reads them once from the state of the start of the block. It is
// a speed-up and nothing else: an error here only means the operation is not pre-verified, the execution reports what is wrong.
func (l *Ledger) Prepare(op byte, body []byte, relayer common.Address, height uint64) (func() error, error) {
	v, err := l.verifier()
	if err != nil {
		return nil, err
	}
	switch op {
	case OpRegister:
		a, err := DecodeRegister(body)
		if err != nil {
			return nil, err
		}
		nf, newCommit, root, err := l.three(a.Nullifier, a.NewCommit, a.NoteRoot)
		if err != nil {
			return nil, err
		}
		kh, err := stageb.KeyHash(a.Key.Seal, a.Key.BLS)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInput, err)
		}
		in := l.registerInputs(nf, newCommit, kh, root, a.Term, relayer)
		return func() error { return v.VerifyRegister(a.Proof, in) }, nil
	case OpExit:
		a, err := DecodeExit(body)
		if err != nil {
			return nil, err
		}
		nf, newCommit, root, err := l.three(a.Nullifier, a.NewCommit, a.NoteRoot)
		if err != nil {
			return nil, err
		}
		in := l.exitInputs(nf, newCommit, root, relayer)
		return func() error { return v.VerifyExit(a.Proof, in) }, nil
	case OpBond:
		a, err := DecodeBond(body)
		if err != nil {
			return nil, err
		}
		nf, newSeat, root, err := l.three(a.Nullifier, a.NewSeat, a.NoteRoot)
		if err != nil {
			return nil, err
		}
		newChange, err := l.element(a.NewChange[:])
		if err != nil {
			return nil, err
		}
		in := l.bondInputs(nf, newSeat, newChange, root, relayer, height)
		return func() error { return v.VerifyBond(a.Proof, in) }, nil
	case OpUnshield:
		a, err := DecodeUnshield(body)
		if err != nil {
			return nil, err
		}
		nf, newChange, root, err := l.three(a.Nullifier, a.NewChange, a.NoteRoot)
		if err != nil {
			return nil, err
		}
		in := l.unshieldInputs(nf, newChange, root, a.Amount, a.Address, relayer)
		return func() error { return v.VerifyUnshield(a.Proof, in) }, nil
	}
	return nil, fmt.Errorf("%w: operation %#x has no proof to prepare", ErrInput, op)
}

// Screen is the part of the check of an anonymous operation which costs a state read and no pairing: the nullifier is not spent and the root
// is one the tree knows. Each operation makes these two checks before its proof (ops.go), so Screen refuses nothing the operation would
// accept; the pool runs it before it pays for the proof. The errors are ErrNullifier and ErrRoot; a calldata which does not decode is
// left to the operation (nil here).
func (l *Ledger) Screen(op byte, body []byte) error {
	var nullifier, root common.Hash
	switch op {
	case OpRegister:
		a, err := DecodeRegister(body)
		if err != nil {
			return nil
		}
		nullifier, root = a.Nullifier, a.NoteRoot
	case OpExit:
		a, err := DecodeExit(body)
		if err != nil {
			return nil
		}
		nullifier, root = a.Nullifier, a.NoteRoot
	case OpBond:
		a, err := DecodeBond(body)
		if err != nil {
			return nil
		}
		nullifier, root = a.Nullifier, a.NoteRoot
	case OpUnshield:
		a, err := DecodeUnshield(body)
		if err != nil {
			return nil
		}
		nullifier, root = a.Nullifier, a.NoteRoot
	default:
		return nil
	}
	nf, err := l.element(nullifier[:])
	if err != nil {
		return nil
	}
	rt, err := l.element(root[:])
	if err != nil {
		return nil
	}
	if l.tree.Spent(nf) {
		return ErrNullifier
	}
	if !l.tree.IsKnownRoot(rt) {
		return ErrRoot
	}
	return nil
}

// three reads three field elements.
func (l *Ledger) three(a, b, c common.Hash) (x, y, z fr.Element, err error) {
	if x, err = l.element(a[:]); err != nil {
		return
	}
	if y, err = l.element(b[:]); err != nil {
		return
	}
	z, err = l.element(c[:])
	return
}

// The operation bytes of the anonymous operations (the vm uses the same numbers: StageBOp*).
const (
	OpDeposit  = 0x10
	OpRegister = 0x11
	OpExit     = 0x12
	OpBond     = 0x13
	OpUnshield = 0x14
)

// NullifierOf is the nullifier an anonymous operation spends: the first word of the calldata of every one of the four. ok is false for any
// other operation or a calldata which is too short.
func NullifierOf(op byte, body []byte) (nf common.Hash, ok bool) {
	switch op {
	case OpRegister, OpExit, OpBond, OpUnshield:
		if len(body) < 32 {
			return nf, false
		}
		copy(nf[:], body[:32])
		return nf, true
	}
	return nf, false
}
