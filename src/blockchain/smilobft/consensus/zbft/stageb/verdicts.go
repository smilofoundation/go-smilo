package stageb

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math/big"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
)

// The verdict lists and their accumulator (docs/zbft-stage-b.md, "The objects"): when the settlement of a term completes, the chain
// holds for each key of the term (kh, reward, rate) in the order of registration, in a tree of depth 16 whose root is appended to
// the verdict accumulator, a tree of depth 16 with one leaf for each term (the index is the term). JudgedCount is the number of
// terms with a list: a slot of a note is judged when its term is below it. The accumulator does not change in the registration
// window, so a proof names its root exactly (no ring).

const (
	// VerdictDepth is the depth of the verdict tree of a term: at most MaxKeys keys in a term.
	VerdictDepth = 16
	// AccDepth is the depth of the accumulator: at most MaxTerms terms.
	AccDepth = 16
	MaxKeys  = 1 << VerdictDepth
	MaxTerms = 1 << AccDepth

	// the domain tags of the hashes (the first element of every list)
	DomNote    = 1
	DomNullif  = 2
	DomOwner   = 3
	DomVerdict = 4
	DomKey     = 5
	DomValue   = 6
	DomRho     = 7
	DomBind    = 8
	DomDeposit = 9

	// MaxRate is a hundred percent in basis points; MaxBalanceBits is the width of a balance, a reward or a fee in the circuits.
	MaxRate        = 10000
	MaxBalanceBits = 96

	kJudged  = 8  // 0 -> JudgedCount
	kVerdict = 12 // (term, 2i) -> the key hash of the i-th leaf; (term, 2i+1) -> reward (12 bytes) and rate (2 bytes)
)

var (
	ErrOutOfOrder  = errors.New("stageb: a verdict list is settled in the order of the terms")
	ErrTooManyKeys = errors.New("stageb: more keys than a verdict tree holds")
	ErrBadVerdict  = errors.New("stageb: a verdict is out of range")
	ErrTooManyTerm = errors.New("stageb: more terms than the accumulator holds")
)

func verdictNS(term uint64) common.Hash {
	var ns common.Hash
	ns[0] = 1
	binary.BigEndian.PutUint64(ns[24:], term)
	return ns
}

func accNS() common.Hash {
	var ns common.Hash
	ns[0] = 2
	return ns
}

func fromSmall(v uint64) fr.Element {
	var e fr.Element
	e.SetUint64(v)
	return e
}

func fromBytesReduced(b []byte) fr.Element {
	var e fr.Element
	e.SetBytes(b) // at most 31 bytes here: below the order, no reduction happens
	return e
}

// KeyHash is the hash of a term key: h(5, seal address, bls[0:31], bls[31:48]), four compressions. The node computes it from the
// registration and gives it to the circuit.
func KeyHash(seal common.Address, bls []byte) (fr.Element, error) {
	if len(bls) != 48 {
		return fr.Element{}, fmt.Errorf("stageb: a BLS public key has 48 bytes, not %d", len(bls))
	}
	return Hash(fromSmall(DomKey), fromBytesReduced(seal[:]), fromBytesReduced(bls[:31]), fromBytesReduced(bls[31:])), nil
}

// VerdictLeaf is the leaf of a verdict tree: h(4, kh, reward, rate). A reward is below 2^96 and a rate at most MaxRate (the circuit
// checks the same).
func VerdictLeaf(kh fr.Element, reward *big.Int, rate uint64) (fr.Element, error) {
	if reward == nil || reward.Sign() < 0 || reward.BitLen() > MaxBalanceBits || rate > MaxRate {
		return fr.Element{}, ErrBadVerdict
	}
	var r fr.Element
	r.SetBigInt(reward)
	return Hash(fromSmall(DomVerdict), kh, r, fromSmall(rate)), nil
}

// Verdicts is the set of verdict lists and the accumulator in a storage.
type Verdicts struct {
	s   Storage
	acc appendTree
}

// NewVerdicts opens the verdict lists in a storage.
func NewVerdicts(s Storage) *Verdicts {
	return &Verdicts{s: s, acc: appendTree{s: s, ns: accNS(), depth: AccDepth}}
}

// JudgedCount is the number of terms whose list is complete: 0 at the genesis.
func (v *Verdicts) JudgedCount() uint64 { return u64(v.s.Get(slot(kJudged, common.Hash{}, 0))) }

// Acc is the root of the accumulator (the public input verdictAcc of the circuits).
func (v *Verdicts) Acc() fr.Element { return v.acc.root() }

func (v *Verdicts) tree(term uint64) *appendTree {
	return &appendTree{s: v.s, ns: verdictNS(term), depth: VerdictDepth}
}

// Add appends the verdict leaf of the next key of the term under settlement (the term JudgedCount), and returns its index. The keys
// go in the order of registration, in chunks over many blocks. It does not refuse a key hash which is already in the list: the
// settlement must give each key one leaf, because the circuit lets the holder name the leaf of its key hash (a second, lighter leaf
// of the same key would be chosen).
func (v *Verdicts) Add(term uint64, leaf fr.Element) (uint64, error) {
	if term != v.JudgedCount() {
		return 0, ErrOutOfOrder
	}
	if term >= MaxTerms {
		return 0, ErrTooManyTerm
	}
	idx, _, err := v.tree(term).append(leaf)
	if err == ErrTreeFull {
		return 0, ErrTooManyKeys
	}
	return idx, err
}

// Record is what the settlement knew of a key when it made its leaf: the wallet which applies the verdict needs it (the leaf is a hash).
type Record struct {
	KeyHash fr.Element
	Reward  *big.Int
	Rate    uint64
}

func recordSlots(term, i uint64) (common.Hash, common.Hash) {
	ns := verdictNS(term)
	return slot(kVerdict, ns, 2*i), slot(kVerdict, ns, 2*i+1)
}

// AddRecord makes the leaf of a key, appends it like Add and keeps the record of the key at its index (64 bytes a key, for ever): the
// tree keeps only its frontier, so without the record no wallet could build the path of its key. It returns the index.
func (v *Verdicts) AddRecord(term uint64, kh fr.Element, reward *big.Int, rate uint64) (uint64, error) {
	leaf, err := VerdictLeaf(kh, reward, rate)
	if err != nil {
		return 0, err
	}
	idx, err := v.Add(term, leaf)
	if err != nil {
		return 0, err
	}
	var w common.Hash
	reward.FillBytes(w[:12])
	for j := 0; j < 2; j++ {
		w[12+j] = byte(rate >> (8 * (1 - j)))
	}
	a, b := recordSlots(term, idx)
	v.s.Set(a, toHash(&kh))
	v.s.Set(b, w)
	return idx, nil
}

// Record is the record of the i-th key of the list of a term, false when the list has no such key (or the leaf was added without one).
func (v *Verdicts) Record(term, i uint64) (Record, bool) {
	if i >= v.Count(term) {
		return Record{}, false
	}
	a, b := recordSlots(term, i)
	kh, w := v.s.Get(a), v.s.Get(b)
	if kh == (common.Hash{}) && w == (common.Hash{}) {
		return Record{}, false
	}
	return Record{KeyHash: fromHash(kh), Reward: new(big.Int).SetBytes(w[:12]), Rate: uint64(w[12])<<8 | uint64(w[13])}, true
}

// Count is the number of keys in the list of a term.
func (v *Verdicts) Count(term uint64) uint64 { return v.tree(term).count() }

// Root is the root of the list of a term (the empty root when it has no key).
func (v *Verdicts) Root(term uint64) fr.Element { return v.tree(term).root() }

// Complete closes the list of the term under settlement: its root becomes the leaf of the accumulator at the index of the term, and
// JudgedCount goes up by one. It returns the new root of the accumulator.
func (v *Verdicts) Complete(term uint64) (fr.Element, error) {
	if term != v.JudgedCount() {
		return fr.Element{}, ErrOutOfOrder
	}
	if term >= MaxTerms {
		return fr.Element{}, ErrTooManyTerm
	}
	if n := v.acc.count(); n != term { // checked before the write: the state is not changed by an error
		return fr.Element{}, fmt.Errorf("stageb: the accumulator has %d leaves for the term %d", n, term)
	}
	root := v.Root(term)
	_, acc, err := v.acc.append(root)
	if err != nil {
		return fr.Element{}, err
	}
	v.s.Set(slot(kJudged, common.Hash{}, 0), hashOfU64(term+1))
	return acc, nil
}
