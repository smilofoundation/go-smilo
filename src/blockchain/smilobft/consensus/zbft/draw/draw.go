// Package draw is the pure maths of the ZBFT committee draw (issue 252): an unbiased, bit exact choice of distinct
// keys from a seed, the derivation of the seed of an epoch, and the exact odds of a bad committee. It has no floats in
// the consensus path and no dependency on the chain, so every node gets the same committee on every platform.
package draw

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"

	"github.com/ethereum/go-ethereum/crypto"
)

// SeedSize is the size of a seed in bytes.
const SeedSize = 32

// Seed is the randomness of one epoch.
type Seed [SeedSize]byte

var (
	// ErrDuplicateKey is returned when a key is listed twice: a key is one seat.
	ErrDuplicateKey = errors.New("zbft draw: a key is listed twice")
	// ErrEmptyKey is returned for a key with no bytes.
	ErrEmptyKey = errors.New("zbft draw: an empty key")
	// ErrSize is returned for a committee size below zero.
	ErrSize = errors.New("zbft draw: negative committee size")
)

const (
	drawTag = "zbft/draw/1"
	seedTag = "zbft/seed/1"
)

// stream is a deterministic source of integers: keccak256(tag, seed, counter) read eight bytes at a time.
type stream struct {
	seed Seed
	ctr  uint64
	buf  [32]byte
	pos  int
}

func newStream(seed Seed) *stream { return &stream{seed: seed, pos: 32} }

func (s *stream) next64() uint64 {
	if s.pos+8 > len(s.buf) {
		var c [8]byte
		binary.BigEndian.PutUint64(c[:], s.ctr)
		copy(s.buf[:], crypto.Keccak256([]byte(drawTag), s.seed[:], c[:]))
		s.ctr++
		s.pos = 0
	}
	v := binary.BigEndian.Uint64(s.buf[s.pos : s.pos+8])
	s.pos += 8
	return v
}

// below is a uniform integer in [0, n), with no modulo bias: values below the threshold are refused, so each residue
// has the same number of accepted values (the method of math/rand, on integers only).
func (s *stream) below(n uint64) uint64 {
	if n == 0 {
		panic("zbft draw: below(0)")
	}
	threshold := -n % n // (2^64 - n) mod n
	for {
		if x := s.next64(); x >= threshold {
			return x % n
		}
	}
}

// Committee draws m distinct keys out of keys with the seed, each key with the same chance (one seat, one vote). The
// keys are put in the canonical order (ascending bytes) before the draw, so the order in which they were registered
// does not matter, and the committee is returned in that order too: the index of a member is its place in it. If m is
// not below the number of keys all of them are the committee. The keys of the result are copies.
func Committee(seed Seed, keys [][]byte, m int) ([][]byte, error) {
	if m < 0 {
		return nil, ErrSize
	}
	sorted := make([][]byte, len(keys))
	copy(sorted, keys)
	sort.Slice(sorted, func(i, j int) bool { return bytes.Compare(sorted[i], sorted[j]) < 0 })
	for i, k := range sorted {
		if len(k) == 0 {
			return nil, ErrEmptyKey
		}
		if i > 0 && bytes.Equal(sorted[i-1], k) {
			return nil, ErrDuplicateKey
		}
	}
	if m >= len(sorted) {
		return copyKeys(sorted), nil
	}
	// a partial Fisher-Yates shuffle of the indexes: the first m places hold the draw
	idx := make([]int, len(sorted))
	for i := range idx {
		idx[i] = i
	}
	s := newStream(seed)
	for i := 0; i < m; i++ {
		j := i + int(s.below(uint64(len(idx)-i)))
		idx[i], idx[j] = idx[j], idx[i]
	}
	chosen := idx[:m]
	sort.Ints(chosen)
	out := make([][]byte, m)
	for i, c := range chosen {
		out[i] = append([]byte(nil), sorted[c]...)
	}
	return out, nil
}

// copyKeys copies the bytes of the keys: the committee does not alias the caller's slices.
func copyKeys(keys [][]byte) [][]byte {
	out := make([][]byte, len(keys))
	for i, k := range keys {
		out[i] = append([]byte(nil), k...)
	}
	return out
}

// Contribution is what one block gives to the seed of an epoch: the VRF output of the winner of the committed round,
// or nothing if the block has no winner proof (a block of the old rules, or no winner). A nil and an empty contribution
// are the same thing (nothing): a value which comes back from storage as an empty slice on one path and as nil on
// another must not fork the seed.
type Contribution []byte

// DeriveSeed is the seed of an epoch: the hash of the chain, the epoch number, the seed of the epoch before and the
// contributions of the blocks of the window in block order, each with its place and whether it is there. A missing
// contribution is not skipped: it changes the hash, so which blocks have one is part of the seed. VERSION 1, a proposal
// which the plan review of the seed rule (which outputs, how many, the bias a withheld block gives) has to settle.
func DeriveSeed(chainID, epoch uint64, prev Seed, window []Contribution) Seed {
	h := make([]byte, 0, 64+len(window)*40)
	h = append(h, seedTag...)
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], chainID)
	h = append(h, n[:]...)
	binary.BigEndian.PutUint64(n[:], epoch)
	h = append(h, n[:]...)
	h = append(h, prev[:]...)
	binary.BigEndian.PutUint64(n[:], uint64(len(window)))
	h = append(h, n[:]...)
	for i, c := range window {
		binary.BigEndian.PutUint64(n[:], uint64(i))
		h = append(h, n[:]...)
		if len(c) == 0 {
			h = append(h, 0)
			continue
		}
		h = append(h, 1)
		binary.BigEndian.PutUint64(n[:], uint64(len(c)))
		h = append(h, n[:]...)
		h = append(h, c...)
	}
	var s Seed
	copy(s[:], crypto.Keccak256(h))
	return s
}

// String is the seed in hex.
func (s Seed) String() string { return fmt.Sprintf("%x", s[:]) }

// ---------------------------------------------------------------------------------------------------------------------
// The odds of a bad committee. These are tools for the choice of the size of the committee and for the tests, not part
// of the consensus: they use floats for the last step (an exact big rational is built first).

// MaxOddsN is the largest committee the odds functions take: the sums are exact and cost O(n^2), so a larger n is NaN.
const MaxOddsN = 5000

// BadCommitteeBinomial is the probability that at least ceil(n/3) of the n members of a committee are adversarial, when
// each member is adversarial with probability a/b independently (the seats are drawn with replacement: the model of the
// issue). The sum is exact; the result is a float64: a probability below about 5e-324 comes out as exactly 0, which
// means "below that", not "impossible". n is at most MaxOddsN (else NaN).
func BadCommitteeBinomial(n int, a, b uint64) float64 {
	if n <= 0 || n > MaxOddsN || b == 0 || a > b {
		return math.NaN()
	}
	k := (n + 2) / 3 // ceil(n/3)
	return binomialTail(n, k, a, b)
}

// BadCommitteeHypergeometric is the same probability when the n members are drawn without replacement from s seats of
// which adv are adversarial (the draw of Committee). It is the better model for a committee which is a large part of
// the seats.
func BadCommitteeHypergeometric(n int, s, adv uint64) float64 {
	if n <= 0 || n > MaxOddsN || uint64(n) > s || adv > s || s > math.MaxInt64 {
		return math.NaN()
	}
	k := (n + 2) / 3
	return hypergeometricTail(n, k, s, adv)
}

// PerYear is the number of bad committees a year for the probability q of one epoch, with epochs of the given length in
// seconds (a year of 365 days). An epoch length of zero or below is NaN.
func PerYear(q float64, epochSeconds float64) float64 {
	if epochSeconds <= 0 {
		return math.NaN()
	}
	return q * (365 * 24 * 3600 / epochSeconds)
}
