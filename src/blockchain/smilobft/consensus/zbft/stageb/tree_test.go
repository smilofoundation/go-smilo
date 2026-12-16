package stageb

import (
	"math/rand"
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

type memStore map[common.Hash]common.Hash

func (m memStore) Get(k common.Hash) common.Hash { return m[k] }
func (m memStore) Set(k, v common.Hash) {
	if v == (common.Hash{}) {
		delete(m, k)
		return
	}
	m[k] = v
}

func leafOf(i int) fr.Element {
	var e fr.Element
	e.SetUint64(uint64(i) + 1)
	return Hash(e) // a leaf which is not a small number
}

// naive builds the levels of a tree of n leaves by hand: padded with the empty subtrees, to the depth of the tree. It returns the
// root and the path of the leaf at index.
func naive(leaves []fr.Element, index int) (fr.Element, []fr.Element) {
	zerosOnce.Do(initZeros)
	level := append([]fr.Element{}, leaves...)
	var path []fr.Element
	idx := index
	for d := 0; d < TreeDepth; d++ {
		if len(level)%2 == 1 {
			level = append(level, zeros[d])
		}
		if len(level) == 0 {
			level = []fr.Element{zeros[d], zeros[d]}
		}
		if index >= 0 {
			path = append(path, level[idx^1])
			idx >>= 1
		}
		var next []fr.Element
		for i := 0; i < len(level); i += 2 {
			next = append(next, Compress(&level[i], &level[i+1]))
		}
		level = next
	}
	return level[0], path
}

func TestEmptyRoot(t *testing.T) {
	tr := NewTree(memStore{})
	want, _ := naive(nil, -1)
	got := tr.Root()
	require.True(t, got.Equal(&want))
	e := EmptyRoot()
	require.True(t, e.Equal(&want))
}

// The root after every append, up to 70 leaves, equals the root of the tree built by hand, and the path of every leaf leads to it.
func TestAppendMatchesNaive(t *testing.T) {
	tr := NewTree(memStore{})
	var leaves []fr.Element
	for i := 0; i < 70; i++ {
		l := leafOf(i)
		idx, root, err := tr.Append(l)
		require.NoError(t, err)
		require.Equal(t, uint64(i), idx)
		leaves = append(leaves, l)
		want, _ := naive(leaves, -1)
		require.True(t, root.Equal(&want), "append %d", i)
		now := tr.Root()
		require.True(t, now.Equal(&want), "Root after append %d", i)
		require.Equal(t, uint64(i+1), tr.Count())
		if i%9 == 0 || i == 69 {
			for j := range leaves {
				_, path := naive(leaves, j)
				got := RootFromPath(leaves[j], uint64(j), path)
				require.True(t, got.Equal(&want), "path of leaf %d in a tree of %d", j, i+1)
			}
		}
	}
}

func TestRingKeepsTheLastRoots(t *testing.T) {
	st := memStore{}
	tr := NewTree(st)
	tr.Seal() // the empty root is the first one
	empty := EmptyRoot()
	require.True(t, tr.IsKnownRoot(empty))
	tr.Seal() // nothing changed: no new entry
	require.Equal(t, uint64(1), u64(st.Get(slot(kMeta, common.Hash{}, 0))))

	var roots []fr.Element
	for i := 0; i < RingSize+10; i++ {
		_, r, err := tr.Append(leafOf(i))
		require.NoError(t, err)
		// a second append in the same block does not take a second slot
		if i%7 == 0 {
			_, r, err = tr.Append(leafOf(100000 + i))
			require.NoError(t, err)
		}
		tr.Seal()
		roots = append(roots, r)
		require.True(t, tr.IsKnownRoot(r))
	}
	// 1 + RingSize + 10 roots were sealed: the last RingSize (ages 1 to RingSize) are known, the 11 before are not
	sealed := 1 + RingSize + 10
	require.Equal(t, uint64(sealed), u64(st.Get(slot(kMeta, common.Hash{}, 0))))
	require.False(t, tr.IsKnownRoot(empty), "the empty root is the oldest")
	for i, r := range roots {
		sealedIdx := i + 1 // the empty root is index 0
		age := sealed - sealedIdx
		require.Equal(t, age <= RingSize, tr.IsKnownRoot(r), "root %d age %d", i, age)
	}
	// the slots of the forgotten roots were cleared: the state holds the ring, the map of the roots and little else
	ringSlots, rootSlots := 0, 0
	for i := uint64(0); i < RingSize; i++ {
		if st.Get(slot(kRing, common.Hash{}, i)) != (common.Hash{}) {
			ringSlots++
		}
	}
	for _, r := range roots {
		if st.Get(slot(kRootIdx, toHash(&r), 0)) != (common.Hash{}) {
			rootSlots++
		}
	}
	require.Equal(t, RingSize, ringSlots)
	require.Equal(t, common.Hash{}, st.Get(slot(kRootIdx, toHash(&empty), 0)), "the entry of the forgotten oldest root is cleared")
	require.Equal(t, RingSize, rootSlots)
}

func TestUnknownRoot(t *testing.T) {
	tr := NewTree(memStore{})
	tr.Seal()
	var x fr.Element
	x.SetUint64(12345)
	require.False(t, tr.IsKnownRoot(x))
	var zero fr.Element
	require.False(t, tr.IsKnownRoot(zero))
}

func TestFullTree(t *testing.T) {
	st := memStore{}
	tr := NewTree(st)
	st.Set(slot(kCount, common.Hash{}, 0), hashOfU64(1<<TreeDepth))
	_, _, err := tr.Append(leafOf(1))
	require.Equal(t, ErrTreeFull, err)
}

func TestNullifiers(t *testing.T) {
	tr := NewTree(memStore{})
	var a, b fr.Element
	a.SetUint64(7)
	b.SetUint64(8)
	require.False(t, tr.Spent(a))
	require.NoError(t, tr.Spend(a))
	require.True(t, tr.Spent(a))
	require.False(t, tr.Spent(b))
	require.Equal(t, ErrNullifierSpent, tr.Spend(a))
	require.NoError(t, tr.Spend(b))
}

// The slots of the tree and of the stakers cannot meet: another tag, another kind.
func TestSlotsAreSeparated(t *testing.T) {
	seen := map[common.Hash]bool{}
	for kind := byte(1); kind <= kJudged; kind++ {
		for i := uint64(0); i < 40; i++ {
			s := slot(kind, common.Hash{}, i)
			require.False(t, seen[s])
			seen[s] = true
		}
	}
}

func BenchmarkAppend(b *testing.B) {
	tr := NewTree(memStore{})
	r := rand.New(rand.NewSource(1))
	for i := 0; i < b.N; i++ {
		var e fr.Element
		e.SetUint64(r.Uint64())
		if _, _, err := tr.Append(e); err != nil {
			b.Fatal(err)
		}
	}
}
