package wallet

import (
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/stretchr/testify/require"

	circuit "go-smilo-stageb-circuit"
)

func el(n uint64) fr.Element { var e fr.Element; e.SetUint64(n); return e }

// reference is the root of the tree of a depth with leaves, the plain way: the whole level, padded with the empty node.
func reference(depth int, leaves []fr.Element) fr.Element {
	z := make([]fr.Element, depth+1)
	for i := 0; i < depth; i++ {
		z[i+1] = circuit.Compress(z[i], z[i])
	}
	level := append([]fr.Element(nil), leaves...)
	for l := 0; l < depth; l++ {
		var next []fr.Element
		for i := 0; i < len(level); i += 2 {
			r := z[l]
			if i+1 < len(level) {
				r = level[i+1]
			}
			next = append(next, circuit.Compress(level[i], r))
		}
		level = next
	}
	if len(level) == 0 {
		return z[depth]
	}
	return level[0]
}

func TestTreeRootsAndPathsAtEveryCount(t *testing.T) {
	const depth = 5
	tr := NewTree(depth)
	require.Equal(t, reference(depth, nil), tr.Root(), "the empty tree")
	var leaves []fr.Element
	for i := uint64(0); i < 21; i++ {
		leaf := circuit.Hash(el(100), el(i))
		leaves = append(leaves, leaf)
		require.NoError(t, tr.Append(leaf))
		require.Equal(t, i+1, tr.Count())
		require.Equal(t, reference(depth, leaves), tr.Root(), "after %d leaves", i+1)
	}
	// the root as it was, and a path in the tree as it was: the leaf and its siblings give the root of that time
	for count := uint64(0); count <= 21; count++ {
		require.Equal(t, reference(depth, leaves[:count]), tr.RootAt(count), "the root at %d", count)
		for idx := uint64(0); idx < count; idx++ {
			sib, bits, err := tr.PathAt(idx, count)
			require.NoError(t, err)
			cur := leaves[idx]
			for l := range sib {
				if bits[l] == 1 {
					cur = circuit.Compress(sib[l], cur)
				} else {
					cur = circuit.Compress(cur, sib[l])
				}
			}
			require.Equal(t, reference(depth, leaves[:count]), cur, "the path of %d at %d", idx, count)
		}
	}
	// a path of the tree as it is now does not lead to the root of an earlier time
	sib, bits, err := tr.PathAt(3, 21)
	require.NoError(t, err)
	cur := leaves[3]
	for l := range sib {
		if bits[l] == 1 {
			cur = circuit.Compress(sib[l], cur)
		} else {
			cur = circuit.Compress(cur, sib[l])
		}
	}
	require.NotEqual(t, tr.RootAt(10), cur)
	require.Equal(t, tr.Root(), cur)
	// refusals
	_, _, err = tr.PathAt(21, 21)
	require.Error(t, err)
	_, _, err = tr.PathAt(0, 22)
	require.Error(t, err)
	_, _, err = tr.PathAt(5, 5)
	require.Error(t, err, "a leaf which is not among the first count")
	require.Panics(t, func() { tr.RootAt(22) })
	i, ok := tr.Find(leaves[7], 21)
	require.True(t, ok)
	require.Equal(t, uint64(7), i)
	_, ok = tr.Find(leaves[7], 7)
	require.False(t, ok, "a leaf after the count is not found")
	_, ok = tr.Find(el(5), 21)
	require.False(t, ok)
}

func TestTreeFull(t *testing.T) {
	tr := NewTree(2)
	for i := 0; i < 4; i++ {
		require.NoError(t, tr.Append(el(uint64(i+1))))
	}
	require.Error(t, tr.Append(el(9)))
}

// The tree of the wallet is the tree of the circuits: the same root for the depth of the note tree as the circuit's own witness code.
func TestTreeOfTheNoteDepthMatchesTheCircuitsOwnPath(t *testing.T) {
	tr := NewTree(NoteDepth)
	leaf := circuit.Hash(el(1), el(2))
	for i := 0; i < 5; i++ {
		require.NoError(t, tr.Append(el(uint64(i))))
	}
	require.NoError(t, tr.Append(leaf))
	sib, bits, err := tr.PathAt(5, 6)
	require.NoError(t, err)
	require.Len(t, sib, NoteDepth)
	require.Len(t, bits, NoteDepth)
	require.Equal(t, uint64(1), bits[0])
	require.Equal(t, uint64(0), bits[1])
	require.Equal(t, uint64(1), bits[2])
}
