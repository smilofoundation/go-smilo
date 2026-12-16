// Package wallet makes the proofs of the holder of a seat or a value note of a ZBFT stage B chain (docs/runbooks/zbft-stageb-wallet.md):
// it keeps the note and its secret, rebuilds the paths from the public data of the chain (the leaves of the note tree, the records of
// the verdict lists), fills the witness of the circuit, proves, and writes the data of the transaction.
//
// It does not import the node, and it asks the node nothing which tells it which note is its own: a wallet reads the whole tree and all
// the verdict records and finds its note by its commitment itself. The keys of a term (the seal key and the BLS key) and the signature of
// a registration are made by the node's tool (cmd/smiloutils zbftstageb): they need the node's BLS code.
package wallet

import (
	"errors"
	"fmt"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"

	circuit "go-smilo-stageb-circuit"
)

// Depths of the trees: the note tree has 32 levels, a verdict list and the accumulator 16.
const (
	NoteDepth    = circuit.DepthNote
	VerdictDepth = circuit.DepthVerdict
	AccDepth     = circuit.DepthAcc
)

// Tree is an append-only Merkle tree of a depth with the whole of its leaves kept, so it can give the root and the path of a leaf as they
// were when it had fewer leaves (a proof names a root the chain sealed some blocks ago).
type Tree struct {
	depth  int
	zeros  []fr.Element
	levels [][]fr.Element // levels[0] are the leaves, levels[k] the nodes of the level k with all their descendants present
}

// NewTree makes an empty tree.
func NewTree(depth int) *Tree {
	z := make([]fr.Element, depth+1)
	for i := 0; i < depth; i++ {
		z[i+1] = circuit.Compress(z[i], z[i])
	}
	return &Tree{depth: depth, zeros: z, levels: make([][]fr.Element, depth+1)}
}

// Count is the number of leaves.
func (t *Tree) Count() uint64 { return uint64(len(t.levels[0])) }

// Append adds a leaf at the next index.
func (t *Tree) Append(leaf fr.Element) error {
	if t.Count() >= uint64(1)<<uint(t.depth) {
		return errors.New("wallet: the tree is full")
	}
	t.levels[0] = append(t.levels[0], leaf)
	idx := t.Count() - 1
	for l := 0; l < t.depth; l++ {
		p := idx >> 1
		left := t.nodeFull(l, 2*p)
		right := t.zeros[l]
		if 2*p+1 < uint64(len(t.levels[l])) {
			right = t.levels[l][2*p+1]
		}
		h := circuit.Compress(left, right)
		if p < uint64(len(t.levels[l+1])) {
			t.levels[l+1][p] = h
		} else {
			t.levels[l+1] = append(t.levels[l+1], h)
		}
		idx = p
	}
	return nil
}

// nodeFull is the node of a level as the tree is now (a position past the end is empty).
func (t *Tree) nodeFull(level int, pos uint64) fr.Element {
	if pos < uint64(len(t.levels[level])) {
		return t.levels[level][pos]
	}
	return t.zeros[level]
}

// node is the node of a level in the tree of the first `count` leaves: the nodes whose leaves are all among them are kept; one which
// is cut by `count` is made again from its two children.
func (t *Tree) node(level int, pos, count uint64) fr.Element {
	first := pos << uint(level)
	if first >= count {
		return t.zeros[level]
	}
	if (pos+1)<<uint(level) <= count {
		return t.levels[level][pos]
	}
	return circuit.Compress(t.node(level-1, 2*pos, count), t.node(level-1, 2*pos+1, count))
}

// Root is the root of the tree now.
func (t *Tree) Root() fr.Element { return t.RootAt(t.Count()) }

// RootAt is the root of the tree when it had `count` leaves.
func (t *Tree) RootAt(count uint64) fr.Element {
	if count > t.Count() {
		panic("wallet: more leaves than the tree has")
	}
	return t.node(t.depth, 0, count)
}

// PathAt gives the siblings of the leaf at idx and the bits of its index, in the tree of the first `count` leaves.
func (t *Tree) PathAt(idx, count uint64) (sib []fr.Element, bits []uint64, err error) {
	if count > t.Count() || idx >= count {
		return nil, nil, fmt.Errorf("wallet: the leaf %d is not among the first %d of %d", idx, count, t.Count())
	}
	for l := 0; l < t.depth; l++ {
		sib = append(sib, t.node(l, (idx>>uint(l))^1, count))
		bits = append(bits, (idx>>uint(l))&1)
	}
	return sib, bits, nil
}

// Find returns the index of the first leaf equal to e, among the first `count`.
func (t *Tree) Find(e fr.Element, count uint64) (uint64, bool) {
	if count > t.Count() {
		count = t.Count()
	}
	for i := uint64(0); i < count; i++ {
		if t.levels[0][i].Equal(&e) {
			return i, true
		}
	}
	return 0, false
}

// Leaf is the leaf at an index.
func (t *Tree) Leaf(i uint64) fr.Element { return t.levels[0][i] }
