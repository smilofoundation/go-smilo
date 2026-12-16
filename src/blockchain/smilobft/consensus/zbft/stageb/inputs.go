package stageb

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"sync/atomic"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
)

// RegisterInputs are the public inputs of the registration circuit (circuit/register.go, RegCircuit), in the order of its struct. The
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

// DepositInputs are the public inputs of the deposit circuit. The node fills Rho (a hash of the origin of the transaction, its nonce
// and the index of the deposit), SeatSize (from the genesis, never from the transaction) and Born (the term of the block); the
// depositor gives Commit.
type DepositInputs struct {
	Commit   fr.Element
	Rho      fr.Element
	SeatSize *big.Int // below 2^96
	Born     uint64   // below 2^16
}

func (r *DepositInputs) Vector() ([]*big.Int, error) {
	if r.Born >= MaxTerms || !below(r.SeatSize, MaxBalanceBits) {
		return nil, fmt.Errorf("%w: born %d or the seat size", ErrInputRange, r.Born)
	}
	return []*big.Int{elem(&r.Commit), elem(&r.Rho), new(big.Int).Set(r.SeatSize), new(big.Int).SetUint64(r.Born)}, nil
}

// ExitInputs are the public inputs of the exit circuit. The node fills VerdictAcc and JudgedCount (the current values of the chain,
// read together: a stale count would make a judged key look unjudged), Domain, Fee and Relayer; the holder gives Nullifier, NewCommit
// and NoteRoot.
type ExitInputs struct {
	Nullifier   fr.Element
	NewCommit   fr.Element
	NoteRoot    fr.Element
	VerdictAcc  fr.Element
	JudgedCount uint64
	Domain      fr.Element
	Fee         *big.Int // below 2^64
	Relayer     common.Address
}

func (r *ExitInputs) Vector() ([]*big.Int, error) {
	if r.JudgedCount > MaxTerms || !below(r.Fee, 64) {
		return nil, fmt.Errorf("%w: judged count %d or the fee", ErrInputRange, r.JudgedCount)
	}
	return []*big.Int{elem(&r.Nullifier), elem(&r.NewCommit), elem(&r.NoteRoot), elem(&r.VerdictAcc), new(big.Int).SetUint64(r.JudgedCount),
		elem(&r.Domain), new(big.Int).Set(r.Fee), new(big.Int).SetBytes(r.Relayer[:])}, nil
}

// BondInputs are the public inputs of the bond circuit. The node fills Domain, Fee, Relayer, Term (the term of the block) and SeatSize
// (from the genesis); the holder gives Nullifier, NewSeat, NewChange and NoteRoot.
type BondInputs struct {
	Nullifier fr.Element
	NewSeat   fr.Element
	NewChange fr.Element
	NoteRoot  fr.Element
	Domain    fr.Element
	Fee       *big.Int
	Relayer   common.Address
	Term      uint64
	SeatSize  *big.Int
}

func (r *BondInputs) Vector() ([]*big.Int, error) {
	if r.Term >= MaxTerms || !below(r.Fee, 64) || !below(r.SeatSize, MaxBalanceBits) {
		return nil, fmt.Errorf("%w: term %d, the fee or the seat size", ErrInputRange, r.Term)
	}
	return []*big.Int{elem(&r.Nullifier), elem(&r.NewSeat), elem(&r.NewChange), elem(&r.NoteRoot), elem(&r.Domain), new(big.Int).Set(r.Fee),
		new(big.Int).SetBytes(r.Relayer[:]), new(big.Int).SetUint64(r.Term), new(big.Int).Set(r.SeatSize)}, nil
}

// UnshieldInputs are the public inputs of the unshield circuit. The node fills Domain, Fee and Relayer; the holder gives the rest (the
// amount and the address are bound by the proof, so a relayer cannot change them).
type UnshieldInputs struct {
	Nullifier fr.Element
	NewChange fr.Element
	NoteRoot  fr.Element
	Domain    fr.Element
	Amount    *big.Int // below 2^96
	Address   common.Address
	Fee       *big.Int
	Relayer   common.Address
}

func (r *UnshieldInputs) Vector() ([]*big.Int, error) {
	if !below(r.Amount, MaxBalanceBits) || !below(r.Fee, 64) {
		return nil, fmt.Errorf("%w: the amount or the fee", ErrInputRange)
	}
	return []*big.Int{elem(&r.Nullifier), elem(&r.NewChange), elem(&r.NoteRoot), elem(&r.Domain), new(big.Int).Set(r.Amount),
		new(big.Int).SetBytes(r.Address[:]), new(big.Int).Set(r.Fee), new(big.Int).SetBytes(r.Relayer[:])}, nil
}

func below(x *big.Int, bits int) bool { return x != nil && x.Sign() >= 0 && x.BitLen() <= bits }
func elem(e *fr.Element) *big.Int     { return e.BigInt(new(big.Int)) }

// The number of public inputs of each circuit.
const (
	NumRegisterInputs = 11
	NumDepositInputs  = 4
	NumExitInputs     = 8
	NumBondInputs     = 9
	NumUnshieldInputs = 8
)

// Keys are the five verifying keys of stage B, one for each circuit. Exit and unshield have the same number of inputs, so the count
// alone does not tell a wrong key from the right one: the keys are named, checked for the count and for being distinct, and every
// proof is verified under the key of its operation only (tests refuse each proof under each other key).
type Keys struct {
	register, deposit, exit, bond, unshield *VerifyingKey

	// The statements which verified, by the hash of (the key, the proof, the public inputs): a node meets the same proof in the pool, in the
	// pre-pass of a block and in the block, and a check is a pairing product (3 ms). Only successes are kept (a failure is checked again), and
	// the answer for a statement never changes, so the cache saves time and nothing else.
	mu       sync.Mutex
	verified map[[32]byte]struct{}
	checks   atomic.Uint64 // the pairing checks done (for the tests)
}

// VerifiedCacheSize is how many verified statements a key set keeps (a block holds at most 32 operations; a pool a few blocks of them).
const VerifiedCacheSize = 16384

// Checks is the number of pairing checks the keys made (a cache hit makes none).
func (k *Keys) Checks() uint64 { return k.checks.Load() }

// NewKeys checks and holds the keys.
func NewKeys(register, deposit, exit, bond, unshield *VerifyingKey) (*Keys, error) {
	all := []struct {
		name string
		k    *VerifyingKey
		n    int
	}{{"register", register, NumRegisterInputs}, {"deposit", deposit, NumDepositInputs}, {"exit", exit, NumExitInputs},
		{"bond", bond, NumBondInputs}, {"unshield", unshield, NumUnshieldInputs}}
	for _, a := range all {
		if a.k == nil || a.k.nPublicInputs != a.n {
			return nil, fmt.Errorf("stageb: the %s key must have %d public inputs", a.name, a.n)
		}
	}
	for i := range all {
		for j := i + 1; j < len(all); j++ {
			if all[i].k.same(all[j].k) {
				return nil, fmt.Errorf("stageb: the %s key and the %s key are the same", all[i].name, all[j].name)
			}
		}
	}
	return &Keys{register: register, deposit: deposit, exit: exit, bond: bond, unshield: unshield, verified: map[[32]byte]struct{}{}}, nil
}

// ErrNilArgument is returned for a nil key set, proof or inputs: a node which validates a block must not panic.
var ErrNilArgument = errors.New("stageb: a nil key set, proof or inputs")

func (k *Keys) verify(circuit byte, v *VerifyingKey, p *Proof, in interface{ Vector() ([]*big.Int, error) }) error {
	if k == nil || v == nil {
		return ErrNilArgument
	}
	vec, err := in.Vector()
	if err != nil {
		return err
	}
	id, ok := statementID(circuit, p, vec)
	if ok {
		k.mu.Lock()
		_, hit := k.verified[id]
		k.mu.Unlock()
		if hit {
			return nil
		}
	}
	k.checks.Add(1)
	if err := v.Verify(p, vec); err != nil {
		return err
	}
	if ok {
		k.remember(id)
	}
	return nil
}

// remember keeps a verified statement; when the cache is full an entry goes (a cache: any entry may).
func (k *Keys) remember(id [32]byte) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.verified == nil {
		k.verified = map[[32]byte]struct{}{}
	}
	if len(k.verified) >= VerifiedCacheSize {
		for old := range k.verified {
			delete(k.verified, old)
			break
		}
	}
	k.verified[id] = struct{}{}
}

// statementID is the identity of a statement for the cache: the circuit (the five keys of a set are distinct, checked by NewKeys, and a set
// has its own cache), the three points of the proof in their canonical encoding and the inputs. ok is false for a proof or inputs which are not well formed (such a
// statement is verified, and refused, without the cache).
func statementID(circuit byte, p *Proof, vec []*big.Int) (id [32]byte, ok bool) {
	if p == nil || p.A == nil || p.B == nil || p.C == nil {
		return id, false
	}
	h := sha256.New()
	h.Write([]byte{circuit})
	h.Write(p.A.Marshal())
	h.Write(p.B.Marshal())
	h.Write(p.C.Marshal())
	for _, x := range vec {
		if x == nil || x.Sign() < 0 || x.BitLen() > 256 {
			return id, false
		}
		var b [32]byte
		x.FillBytes(b[:])
		h.Write(b[:])
	}
	copy(id[:], h.Sum(nil))
	return id, true
}

func (k *Keys) VerifyRegister(p *Proof, in *RegisterInputs) error {
	if k == nil || in == nil {
		return ErrNilArgument
	}
	return k.verify(0, k.register, p, in)
}
func (k *Keys) VerifyDeposit(p *Proof, in *DepositInputs) error {
	if k == nil || in == nil {
		return ErrNilArgument
	}
	return k.verify(1, k.deposit, p, in)
}
func (k *Keys) VerifyExit(p *Proof, in *ExitInputs) error {
	if k == nil || in == nil {
		return ErrNilArgument
	}
	return k.verify(2, k.exit, p, in)
}
func (k *Keys) VerifyBond(p *Proof, in *BondInputs) error {
	if k == nil || in == nil {
		return ErrNilArgument
	}
	return k.verify(3, k.bond, p, in)
}
func (k *Keys) VerifyUnshield(p *Proof, in *UnshieldInputs) error {
	if k == nil || in == nil {
		return ErrNilArgument
	}
	return k.verify(4, k.unshield, p, in)
}
