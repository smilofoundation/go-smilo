package stageb

import (
	"encoding/binary"
	"errors"
	"sync"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// The note tree of stage B (docs/zbft-stage-b.md, "The objects"): an append-only Merkle tree of depth 32 over Poseidon2, with the
// frontier (the left node of each level which waits for its right sibling), the count of the leaves and a ring of the roots of the
// blocks in which the tree changed, so a proof made some minutes ago still holds. The nullifier set is in the same place.
//
// The tree sits in the storage of the reserved account behind the Storage interface; every slot is derived with a tag of its own
// (tagKey) so no slot of the stakers can be the slot of the tree.

const (
	// TreeDepth is the depth of the note tree: 2^32 leaves.
	TreeDepth = 32
	// RingSize is the number of block roots which a proof may name.
	RingSize = 4096

	tagKey = "ZBFT-STAGEB-v1"

	kCount    = 1 // 0 -> the number of leaves
	kFrontier = 2 // level -> the pending left node
	kRing     = 3 // sealed index mod RingSize -> the root
	kRootIdx  = 4 // root -> the sealed index + 1 (0: not in the ring)
	kMeta     = 5 // 0 -> the number of roots sealed, 1 -> 1 when the note tree changed after the last seal
	kNull     = 6 // nullifier -> 1 once spent
	kRoot     = 7 // namespace -> the root now of an append-only tree
)

var (
	ErrTreeFull       = errors.New("stageb: the note tree is full")
	ErrNullifierSpent = errors.New("stageb: the nullifier is spent")
	ErrNotCanonical   = errors.New("stageb: not a canonical field element")
)

// Storage is the part of the state the tree needs: the 32 byte slots of the reserved account.
type Storage interface {
	Get(key common.Hash) common.Hash
	Set(key, value common.Hash)
}

func slot(kind byte, a common.Hash, i uint64) common.Hash {
	var n [8]byte
	binary.BigEndian.PutUint64(n[:], i)
	return crypto.Keccak256Hash([]byte(tagKey), []byte{kind}, a[:], n[:])
}

func u64(h common.Hash) uint64 { return binary.BigEndian.Uint64(h[24:]) }

func hashOfU64(v uint64) common.Hash {
	var h common.Hash
	binary.BigEndian.PutUint64(h[24:], v)
	return h
}

func toHash(e *fr.Element) common.Hash { return common.Hash(e.Bytes()) }

func fromHash(h common.Hash) fr.Element {
	var e fr.Element
	e.SetBytes(h[:])
	return e
}

var (
	zerosOnce sync.Once
	zeros     [TreeDepth + 1]fr.Element // zeros[i] is the root of an empty subtree of height i
)

func initZeros() {
	for i := 0; i < TreeDepth; i++ {
		zeros[i+1] = Compress(&zeros[i], &zeros[i])
	}
}

// EmptyRoot is the root of the note tree with no leaf.
func EmptyRoot() fr.Element {
	zerosOnce.Do(initZeros)
	return zeros[TreeDepth]
}

// EmptyRootOf is the root of an empty tree of a depth (0 to TreeDepth).
func EmptyRootOf(depth int) fr.Element {
	if depth < 0 || depth > TreeDepth {
		panic("stageb: depth out of range")
	}
	zerosOnce.Do(initZeros)
	return zeros[depth]
}

// appendTree is an append-only Merkle tree in a storage, in the namespace ns (a tree of its own for each namespace).
type appendTree struct {
	s     Storage
	ns    common.Hash
	depth int
}

func (t *appendTree) count() uint64 { return u64(t.s.Get(slot(kCount, t.ns, 0))) }

// root is the root now. The frontier alone cannot give it back (it holds left nodes only), so append stores it.
func (t *appendTree) root() fr.Element {
	if t.count() == 0 {
		return EmptyRootOf(t.depth)
	}
	return fromHash(t.s.Get(slot(kRoot, t.ns, 0)))
}

func (t *appendTree) append(leaf fr.Element) (uint64, fr.Element, error) {
	zerosOnce.Do(initZeros)
	n := t.count()
	if n >= 1<<uint(t.depth) {
		return 0, fr.Element{}, ErrTreeFull
	}
	cur, idx := leaf, n
	for i := 0; i < t.depth; i++ {
		fs := slot(kFrontier, t.ns, uint64(i))
		if idx&1 == 0 {
			t.s.Set(fs, toHash(&cur))
			cur = Compress(&cur, &zeros[i])
		} else {
			left := fromHash(t.s.Get(fs))
			cur = Compress(&left, &cur)
		}
		idx >>= 1
	}
	t.s.Set(slot(kCount, t.ns, 0), hashOfU64(n+1))
	t.s.Set(slot(kRoot, t.ns, 0), toHash(&cur))
	return n, cur, nil
}

// Tree is the note tree in a storage, with its ring of roots and the set of the nullifiers.
type Tree struct {
	s Storage
	t appendTree
}

// NewTree opens the note tree in a storage.
func NewTree(s Storage) *Tree { return &Tree{s: s, t: appendTree{s: s, depth: TreeDepth}} }

// Count is the number of leaves.
func (t *Tree) Count() uint64 { return t.t.count() }

// Append adds a leaf and returns its index and the new root. The leaf is a canonical element (the circuits only know those).
func (t *Tree) Append(leaf fr.Element) (uint64, fr.Element, error) {
	idx, root, err := t.t.append(leaf)
	if err != nil {
		return 0, root, err
	}
	t.s.Set(slot(kMeta, common.Hash{}, 1), hashOfU64(1))
	return idx, root, nil
}

// Root is the root of the note tree now.
func (t *Tree) Root() fr.Element { return t.t.root() }

// Seal is called at the end of a block: when the tree changed in it, its root goes into the ring (the oldest root of the ring is
// forgotten). A proof names a root of the ring, so a registration made against the tree of some blocks ago holds, and a block with
// many appends costs one slot of the ring and not one for each append. The first call stores the empty root.
func (t *Tree) Seal() {
	sealed := u64(t.s.Get(slot(kMeta, common.Hash{}, 0)))
	dirty := u64(t.s.Get(slot(kMeta, common.Hash{}, 1))) == 1
	if sealed > 0 && !dirty {
		return
	}
	root := t.Root()
	if sealed >= RingSize {
		// the slot of the oldest root is reused: forget it, unless a later seal stored the same root again
		rs := slot(kRing, common.Hash{}, sealed%RingSize)
		old := t.s.Get(rs)
		if idx := u64(t.s.Get(slot(kRootIdx, old, 0))); idx != 0 && idx-1 == sealed-RingSize {
			t.s.Set(slot(kRootIdx, old, 0), common.Hash{})
		}
	}
	t.s.Set(slot(kRing, common.Hash{}, sealed%RingSize), toHash(&root))
	t.s.Set(slot(kRootIdx, toHash(&root), 0), hashOfU64(sealed+1))
	t.s.Set(slot(kMeta, common.Hash{}, 0), hashOfU64(sealed+1))
	t.s.Set(slot(kMeta, common.Hash{}, 1), common.Hash{})
}

// IsKnownRoot tells if a root is one of the last RingSize sealed roots.
func (t *Tree) IsKnownRoot(root fr.Element) bool {
	idx := u64(t.s.Get(slot(kRootIdx, toHash(&root), 0)))
	if idx == 0 {
		return false
	}
	sealed := u64(t.s.Get(slot(kMeta, common.Hash{}, 0)))
	return sealed-(idx-1) <= RingSize
}

// Spent tells if a nullifier is spent.
func (t *Tree) Spent(nf fr.Element) bool {
	return t.s.Get(slot(kNull, toHash(&nf), 0)) != (common.Hash{})
}

// Spend marks a nullifier spent, once.
func (t *Tree) Spend(nf fr.Element) error {
	k := slot(kNull, toHash(&nf), 0)
	if t.s.Get(k) != (common.Hash{}) {
		return ErrNullifierSpent
	}
	t.s.Set(k, hashOfU64(1))
	return nil
}

// RootFromPath is the root which a leaf at an index and the siblings of its path give (the check the circuits do, with the bits of
// the index choosing the side at each level).
func RootFromPath(leaf fr.Element, index uint64, path []fr.Element) fr.Element {
	cur := leaf
	for i := range path {
		if index>>uint(i)&1 == 1 {
			cur = Compress(&path[i], &cur)
		} else {
			cur = Compress(&cur, &path[i])
		}
	}
	return cur
}
