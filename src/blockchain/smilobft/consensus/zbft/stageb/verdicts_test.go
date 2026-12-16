package stageb

import (
	"math/big"
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

// naiveDepth builds a tree of a depth by hand and returns its root and the path of a leaf.
func naiveDepth(leaves []fr.Element, index, depth int) (fr.Element, []fr.Element) {
	zerosOnce.Do(initZeros)
	level := append([]fr.Element{}, leaves...)
	var path []fr.Element
	idx := index
	for d := 0; d < depth; d++ {
		if len(level) == 0 {
			level = []fr.Element{zeros[d]}
		}
		if len(level)%2 == 1 {
			level = append(level, zeros[d])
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

func seal(i int) common.Address { return common.BigToAddress(big.NewInt(int64(i) + 1000)) }

func TestKeyHash(t *testing.T) {
	bls := make([]byte, 48)
	for i := range bls {
		bls[i] = byte(i + 1)
	}
	a, err := KeyHash(seal(1), bls)
	require.NoError(t, err)
	b, _ := KeyHash(seal(1), bls)
	require.True(t, a.Equal(&b))
	c, _ := KeyHash(seal(2), bls)
	require.False(t, a.Equal(&c), "the seal address is in the hash")
	for _, i := range []int{0, 30, 31, 47} {
		bls2 := append([]byte{}, bls...)
		bls2[i] ^= 1
		d, _ := KeyHash(seal(1), bls2)
		require.False(t, a.Equal(&d), "byte %d of the BLS key is in the hash", i)
	}
	_, err = KeyHash(seal(1), bls[:47])
	require.Error(t, err)
	// it is the list of the document: h(5, seal, bls[0:31], bls[31:48])
	var s, x, y fr.Element
	s.SetBytes(seal(1).Bytes())
	x.SetBytes(bls[:31])
	y.SetBytes(bls[31:])
	want := Hash(fromSmall(5), s, x, y)
	require.True(t, a.Equal(&want))
}

func TestVerdictLeafRange(t *testing.T) {
	kh := fromSmall(77)
	l, err := VerdictLeaf(kh, big.NewInt(100), 5)
	require.NoError(t, err)
	want := Hash(fromSmall(4), kh, fromSmall(100), fromSmall(5))
	require.True(t, l.Equal(&want))
	_, err = VerdictLeaf(kh, big.NewInt(0), MaxRate)
	require.NoError(t, err, "a rate of a hundred percent is allowed")
	_, err = VerdictLeaf(kh, big.NewInt(0), MaxRate+1)
	require.Equal(t, ErrBadVerdict, err)
	_, err = VerdictLeaf(kh, new(big.Int).Lsh(big.NewInt(1), 96), 0)
	require.Equal(t, ErrBadVerdict, err, "a reward needs 96 bits at most")
	_, err = VerdictLeaf(kh, new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 96), big.NewInt(1)), 0)
	require.NoError(t, err)
	_, err = VerdictLeaf(kh, big.NewInt(-1), 0)
	require.Equal(t, ErrBadVerdict, err)
}

// The lists of three terms: the roots of the lists and of the accumulator equal trees built by hand, in chunks, and the paths of
// the circuit (a leaf in its verdict tree, the verdict root in the accumulator) lead to the accumulator root.
func TestVerdictListsAndAccumulator(t *testing.T) {
	st := memStore{}
	v := NewVerdicts(st)
	require.Equal(t, uint64(0), v.JudgedCount())
	acc0 := v.Acc()
	empty := EmptyRootOf(AccDepth)
	require.True(t, acc0.Equal(&empty))

	sizes := []int{5, 0, 9} // the second term had no key at all
	var lists [][]fr.Element
	var roots []fr.Element
	for term, n := range sizes {
		var leaves []fr.Element
		for i := 0; i < n; i++ {
			l, err := VerdictLeaf(fromSmall(uint64(term*100+i+1)), big.NewInt(int64(i*3)), uint64(i%4)*100)
			require.NoError(t, err)
			idx, err := v.Add(uint64(term), l)
			require.NoError(t, err)
			require.Equal(t, uint64(i), idx)
			leaves = append(leaves, l)
		}
		require.Equal(t, uint64(n), v.Count(uint64(term)))
		want, _ := naiveDepth(leaves, -1, VerdictDepth)
		got := v.Root(uint64(term))
		require.True(t, got.Equal(&want), "list of term %d", term)
		acc, err := v.Complete(uint64(term))
		require.NoError(t, err)
		lists = append(lists, leaves)
		roots = append(roots, want)
		wantAcc, _ := naiveDepth(roots, -1, AccDepth)
		require.True(t, acc.Equal(&wantAcc), "accumulator after term %d", term)
		now := v.Acc()
		require.True(t, now.Equal(&wantAcc))
		require.Equal(t, uint64(term+1), v.JudgedCount())
	}
	// the path of the circuit: leaf 4 of term 2 -> verdict root of term 2 -> accumulator
	accRoot := v.Acc()
	vr, vpath := naiveDepth(lists[2], 4, VerdictDepth)
	r2root := v.Root(2)
	require.True(t, r2root.Equal(&vr))
	r1 := RootFromPath(lists[2][4], 4, vpath)
	require.True(t, r1.Equal(&vr))
	_, apath := naiveDepth(roots, 2, AccDepth)
	r2 := RootFromPath(r1, 2, apath)
	require.True(t, r2.Equal(&accRoot))
}

func TestVerdictOrderAndLimits(t *testing.T) {
	st := memStore{}
	v := NewVerdicts(st)
	l := fromSmall(5)
	_, err := v.Add(1, l)
	require.Equal(t, ErrOutOfOrder, err, "the term under settlement is the one after the last judged")
	_, err = v.Complete(1)
	require.Equal(t, ErrOutOfOrder, err)
	_, err = v.Add(0, l)
	require.NoError(t, err)
	_, err = v.Complete(0)
	require.NoError(t, err)
	_, err = v.Add(0, l)
	require.Equal(t, ErrOutOfOrder, err, "a closed list takes no more keys")
	_, err = v.Complete(0)
	require.Equal(t, ErrOutOfOrder, err, "a list is completed once")

	// a full verdict tree
	st.Set(slot(kCount, verdictNS(1), 0), hashOfU64(MaxKeys))
	_, err = v.Add(1, l)
	require.Equal(t, ErrTooManyKeys, err)

	// the trees of different terms and the note tree do not share slots
	nt := NewTree(st)
	_, _, err = nt.Append(l)
	require.NoError(t, err)
	require.Equal(t, uint64(1), nt.Count())
	require.Equal(t, uint64(1), v.Count(0))
	require.Equal(t, uint64(MaxKeys), v.Count(1))
	require.Equal(t, uint64(1), v.tree(0).count())
	require.NotEqual(t, verdictNS(0), common.Hash{}, "the list of term 0 is not in the namespace of the note tree")
	require.NotEqual(t, accNS(), verdictNS(0))
}

// The last term is 65535: a list of a term above it is refused, and a refused Complete does not change the state.
func TestVerdictTermBoundAndAtomicComplete(t *testing.T) {
	st := memStore{}
	v := NewVerdicts(st)
	l := fromSmall(5)

	// JudgedCount at the last allowed term and past it, set by hand
	st.Set(slot(kJudged, common.Hash{}, 0), hashOfU64(MaxTerms))
	_, err := v.Add(MaxTerms, l)
	require.Equal(t, ErrTooManyTerm, err, "no list for a term above the last")
	_, err = v.Complete(MaxTerms)
	require.Equal(t, ErrTooManyTerm, err)

	// the accumulator out of step with the term (an invariant which a caller broke): an error and no write
	st = memStore{}
	v = NewVerdicts(st)
	_, _, err = v.acc.append(fromSmall(9)) // a leaf at index 0 which Complete(0) did not put
	require.NoError(t, err)
	before := len(st)
	rootBefore := v.Acc()
	_, err = v.Complete(0)
	require.Error(t, err)
	require.Equal(t, before, len(st), "a refused Complete writes nothing")
	require.True(t, rootBefore.Equal(ptrEl(v.Acc())))
	require.Equal(t, uint64(0), v.JudgedCount())
}

func ptrEl(e fr.Element) *fr.Element { return &e }
