package wallet

import (
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"

	circuit "go-smilo-stageb-circuit"
)

// The tags of the hashes which the node has and the circuits do not (they are not in a circuit: the node computes them). The tests check
// them against the node's vectors.
const (
	DomDeposit = 9 // h(9, origin, nonce, index): the rho of a deposit
)

// MaxBalanceBits is the size of a balance: below 2^96.
const MaxBalanceBits = 96

var errNotElement = errors.New("wallet: not a canonical field element")

// Hex writes a field element as 0x and 64 hex digits (32 bytes big endian).
func Hex(e fr.Element) string {
	b := e.Bytes()
	return "0x" + hex.EncodeToString(b[:])
}

// ParseElem reads a field element written by Hex. A value which is not below the order of the field is refused (it would be a second
// writing of a smaller one).
func ParseElem(s string) (fr.Element, error) {
	var e fr.Element
	b, err := hex.DecodeString(strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X"))
	if err != nil || len(b) != fr.Bytes {
		return e, fmt.Errorf("%w: %q", errNotElement, s)
	}
	if err := e.SetBytesCanonical(b); err != nil {
		return e, fmt.Errorf("%w: %q", errNotElement, s)
	}
	return e, nil
}

func elemOf(n uint64) fr.Element { var e fr.Element; e.SetUint64(n); return e }

func elemOfBig(b *big.Int) fr.Element { var e fr.Element; e.SetBigInt(b); return e }

func bigOf(e fr.Element) *big.Int { return e.BigInt(new(big.Int)) }

// parseBal reads a balance in decimal: below 2^96.
func parseBal(s string) (*big.Int, error) {
	b, ok := new(big.Int).SetString(s, 10)
	if !ok || b.Sign() < 0 || b.BitLen() > MaxBalanceBits {
		return nil, fmt.Errorf("wallet: %q is not a balance (a decimal number below 2^%d)", s, MaxBalanceBits)
	}
	return b, nil
}

// Seat is a seat note: its secret, its balance, its birth term and the two key slots (the key hash and the term of each; an empty slot is
// zero and zero). The owner is h(3, nk). The secret nk is what spends it: keep the file private.
type Seat struct {
	Nk   string    `json:"nk"`
	Rho  string    `json:"rho"`
	Bal  string    `json:"bal"` // decimal
	Born uint64    `json:"born"`
	Kh   [2]string `json:"kh"`
	T    [2]uint64 `json:"t"`
}

// Value is a value note (coin which is not a seat): the owner is h(3, nk).
type Value struct {
	Nk    string `json:"nk"`
	Rho   string `json:"rho"`
	Value string `json:"value"` // decimal
}

func owner(nk fr.Element) fr.Element { return circuit.Hash(elemOf(circuit.DomOwner), nk) }

type seatParts struct {
	nk, rho, owner fr.Element
	bal            *big.Int
	kh             [2]fr.Element
}

func (s *Seat) parts() (*seatParts, error) {
	var p seatParts
	var err error
	if p.nk, err = ParseElem(s.Nk); err != nil {
		return nil, err
	}
	if p.rho, err = ParseElem(s.Rho); err != nil {
		return nil, err
	}
	if p.bal, err = parseBal(s.Bal); err != nil {
		return nil, err
	}
	for i := range s.Kh {
		if s.Kh[i] == "" {
			continue
		}
		if p.kh[i], err = ParseElem(s.Kh[i]); err != nil {
			return nil, err
		}
	}
	p.owner = owner(p.nk)
	return &p, nil
}

func seatCommit(owner, rho fr.Element, bal *big.Int, born uint64, kh [2]fr.Element, t [2]uint64) fr.Element {
	return circuit.Hash(elemOf(circuit.DomNote), owner, rho, elemOfBig(bal), elemOf(born), kh[0], elemOf(t[0]), kh[1], elemOf(t[1]))
}

// Commit is the commitment of the seat: the leaf which the chain holds.
func (s *Seat) Commit() (fr.Element, error) {
	p, err := s.parts()
	if err != nil {
		return fr.Element{}, err
	}
	return seatCommit(p.owner, p.rho, p.bal, s.Born, p.kh, s.T), nil
}

// Nullifier is what spending the seat shows: h(2, nk, rho, domain). The same note has one nullifier on a chain, so it can be spent once.
func (s *Seat) Nullifier(domain fr.Element) (fr.Element, error) {
	p, err := s.parts()
	if err != nil {
		return fr.Element{}, err
	}
	return circuit.Hash(elemOf(circuit.DomNullif), p.nk, p.rho, domain), nil
}

func valueCommit(owner, rho fr.Element, value *big.Int) fr.Element {
	return circuit.Hash(elemOf(circuit.DomValue), owner, rho, elemOfBig(value))
}

type valueParts struct {
	nk, rho, owner fr.Element
	value          *big.Int
}

func (v *Value) parts() (*valueParts, error) {
	var p valueParts
	var err error
	if p.nk, err = ParseElem(v.Nk); err != nil {
		return nil, err
	}
	if p.rho, err = ParseElem(v.Rho); err != nil {
		return nil, err
	}
	if p.value, err = parseBal(v.Value); err != nil {
		return nil, err
	}
	p.owner = owner(p.nk)
	return &p, nil
}

// Commit is the commitment of the value note.
func (v *Value) Commit() (fr.Element, error) {
	p, err := v.parts()
	if err != nil {
		return fr.Element{}, err
	}
	return valueCommit(p.owner, p.rho, p.value), nil
}

// Nullifier is what spending the value note shows.
func (v *Value) Nullifier(domain fr.Element) (fr.Element, error) {
	p, err := v.parts()
	if err != nil {
		return fr.Element{}, err
	}
	return circuit.Hash(elemOf(circuit.DomNullif), p.nk, p.rho, domain), nil
}

// DepositRho is the rho of the note of a deposit: h(9, origin, nonce of the transaction, index of the deposit in it). The origin is the
// address which signs the transaction, the nonce is the nonce in the transaction (not the one of the state), the index counts the
// deposits of the transaction from 0: a deposit which fails inside the operation still takes its index, so only a transaction from an
// account with one deposit in it can know it.
func DepositRho(origin [20]byte, nonce, index uint64) fr.Element {
	var o fr.Element
	o.SetBytes(origin[:])
	return circuit.Hash(elemOf(DomDeposit), o, elemOf(nonce), elemOf(index))
}
