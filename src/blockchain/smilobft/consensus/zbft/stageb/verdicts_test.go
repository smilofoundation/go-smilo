package stageb

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"os"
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

func TestAddRecordKeepsWhatTheWalletNeeds(t *testing.T) {
	s := memStorage{}
	v := NewVerdicts(s)
	var khs []fr.Element
	var leaves []fr.Element
	for i := 0; i < 5; i++ {
		kh := fromSmall(uint64(100 + i))
		reward := big.NewInt(int64(i) * 12345)
		rate := uint64(i * 1000)
		idx, err := v.AddRecord(0, kh, reward, rate)
		require.NoError(t, err)
		require.Equal(t, uint64(i), idx)
		khs = append(khs, kh)
		leaf, _ := VerdictLeaf(kh, reward, rate)
		leaves = append(leaves, leaf)
	}
	root, _ := naiveDepth(leaves, -1, VerdictDepth)
	got := v.Root(0)
	require.True(t, root.Equal(&got), "the records build the tree a naive builder builds from their leaves")
	for i := uint64(0); i < 5; i++ {
		r, ok := v.Record(0, i)
		require.True(t, ok)
		require.True(t, r.KeyHash.Equal(&khs[i]))
		require.Equal(t, int64(i)*12345, r.Reward.Int64())
		require.Equal(t, i*1000, r.Rate)
		// the record hashes to the leaf of the tree: the wallet can check it against the root it proves against
		l, err := VerdictLeaf(r.KeyHash, r.Reward, r.Rate)
		require.NoError(t, err)
		require.True(t, l.Equal(&leaves[i]))
	}
	_, ok := v.Record(0, 5)
	require.False(t, ok, "no record past the count")
	_, ok = v.Record(1, 0)
	require.False(t, ok, "no record in a term with no list")
}

func TestAddRecordLimits(t *testing.T) {
	s := memStorage{}
	v := NewVerdicts(s)
	big96 := new(big.Int).Lsh(big.NewInt(1), 96)
	_, err := v.AddRecord(0, fromSmall(1), big96, 0)
	require.True(t, errors.Is(err, ErrBadVerdict), "a reward of 97 bits is refused")
	_, err = v.AddRecord(0, fromSmall(1), big.NewInt(1), MaxRate+1)
	require.True(t, errors.Is(err, ErrBadVerdict))
	_, err = v.AddRecord(0, fromSmall(1), nil, 0)
	require.True(t, errors.Is(err, ErrBadVerdict))
	require.Equal(t, uint64(0), v.Count(0), "a refused record leaves no leaf")
	_, err = v.AddRecord(1, fromSmall(1), big.NewInt(1), 1)
	require.True(t, errors.Is(err, ErrOutOfOrder), "the lists are settled in the order of the terms")
	max := new(big.Int).Sub(big96, big.NewInt(1))
	_, err = v.AddRecord(0, fromSmall(2), max, MaxRate)
	require.NoError(t, err)
	r, _ := v.Record(0, 0)
	require.Zero(t, r.Reward.Cmp(max))
	require.Equal(t, uint64(MaxRate), r.Rate)
}

// The lists the chain writes are the lists the circuits read: a golden made by the circuit module (its own tree builder and leaf hash,
// `make zbft-stageb-fixtures` or circuit/lists.go) is built here with the verdict lists of the settlement, record by record, and the
// roots of the three lists and of the accumulator are the same.
func TestVerdictListsAreTheOnesTheCircuitsRead(t *testing.T) {
	raw, err := os.ReadFile("testdata/verdict_lists.json")
	require.NoError(t, err)
	var g struct {
		Terms []struct {
			Records []struct {
				KeyHash string
				Reward  string
				Rate    uint64
			}
			Root string
		}
		Acc string
	}
	require.NoError(t, json.Unmarshal(raw, &g))
	require.Len(t, g.Terms, 3)
	v := NewVerdicts(memStorage{})
	for term, l := range g.Terms {
		for _, r := range l.Records {
			b, err := hex.DecodeString(r.KeyHash)
			require.NoError(t, err)
			kh, err := ElementFromBytes(b)
			require.NoError(t, err)
			reward, ok := new(big.Int).SetString(r.Reward, 10)
			require.True(t, ok)
			_, err = v.AddRecord(uint64(term), kh, reward, r.Rate)
			require.NoError(t, err)
		}
		want, _ := hex.DecodeString(l.Root)
		got := v.Root(uint64(term))
		require.Equal(t, want, got.Marshal(), "the root of the list of the term %d", term)
		_, err := v.Complete(uint64(term))
		require.NoError(t, err)
	}
	want, _ := hex.DecodeString(g.Acc)
	acc := v.Acc()
	require.Equal(t, want, acc.Marshal(), "the accumulator")
	require.Equal(t, uint64(3), v.JudgedCount())
}

// The slots of the kinds of the library never meet: a kind is one byte of the preimage of every slot, so two kinds with one number would
// write one word twice.
func TestSlotKindsAreDistinct(t *testing.T) {
	kinds := map[string]int{"count": kCount, "frontier": kFrontier, "ring": kRing, "rootidx": kRootIdx, "meta": kMeta, "null": kNull,
		"root": kRoot, "judged": kJudged, "live": kLive, "shielded": kShielded, "verdict": kVerdict}
	seen := map[int]string{}
	for name, k := range kinds {
		if other, dup := seen[k]; dup {
			t.Fatalf("the kinds %s and %s are both %d", name, other, k)
		}
		seen[k] = name
	}
}
