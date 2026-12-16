package stageb

import (
	"fmt"
	"sync"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/crypto"
)

// Poseidon2 on the scalar field of BN254, width 2, 6 full and 50 partial rounds, the sBox x^5: the permutation which the circuits
// of gnark (std/permutation/poseidon2, default parameters) and gnark-crypto (ecc/bn254/fr/poseidon2) use. It is written again here
// because the node is held at an older Go than the version of gnark-crypto which has it. The round keys are the ones gnark-crypto
// derives from the seed of the parameters with a chain of Keccak256, and the tests compare the output with its own vectors.
//
// Specification: https://eprint.iacr.org/2023/323.pdf; reference code of the authors:
// https://github.com/HorizenLabs/poseidon2/blob/main/plain_implementations/src/poseidon2/poseidon2.rs
const (
	p2Width   = 2
	p2Full    = 6
	p2Partial = 50
	p2Seed    = "Poseidon2-BN254[t=2,rF=6,rP=50,d=5]"
)

var (
	p2Once sync.Once
	p2Keys [][]fr.Element // p2Full + p2Partial rows: p2Width keys in a full round, one in a partial round
)

// initKeys derives the round keys: rnd = keccak(seed), then each next key is keccak of the one before, read as a big endian
// number reduced by the order of the field. The first half of the full rounds, then the partial rounds, then the other half.
func initKeys() {
	rnd := crypto.Keccak256([]byte(p2Seed))
	next := func() fr.Element {
		rnd = crypto.Keccak256(rnd)
		var e fr.Element
		e.SetBytes(rnd)
		return e
	}
	keys := make([][]fr.Element, p2Full+p2Partial)
	for i := 0; i < p2Full/2; i++ {
		keys[i] = make([]fr.Element, p2Width)
		for j := range keys[i] {
			keys[i][j] = next()
		}
	}
	for i := p2Full / 2; i < p2Full/2+p2Partial; i++ {
		keys[i] = []fr.Element{next()}
	}
	for i := p2Full/2 + p2Partial; i < p2Full+p2Partial; i++ {
		keys[i] = make([]fr.Element, p2Width)
		for j := range keys[i] {
			keys[i][j] = next()
		}
	}
	p2Keys = keys
}

func sbox(x *fr.Element) {
	var t fr.Element
	t.Set(x)
	x.Square(x).Square(x).Mul(x, &t)
}

// external is the matrix [[2, 1], [1, 2]].
func external(s *[2]fr.Element) {
	var t fr.Element
	t.Add(&s[0], &s[1])
	s[0].Add(&t, &s[0])
	s[1].Add(&t, &s[1])
}

// internal is the matrix [[2, 1], [1, 3]].
func internal(s *[2]fr.Element) {
	var t fr.Element
	t.Add(&s[0], &s[1])
	s[0].Add(&s[0], &t)
	s[1].Double(&s[1]).Add(&s[1], &t)
}

func permute(s *[2]fr.Element) {
	p2Once.Do(initKeys)
	external(s)
	half := p2Full / 2
	for i := 0; i < half; i++ {
		s[0].Add(&s[0], &p2Keys[i][0])
		s[1].Add(&s[1], &p2Keys[i][1])
		sbox(&s[0])
		sbox(&s[1])
		external(s)
	}
	for i := half; i < half+p2Partial; i++ {
		s[0].Add(&s[0], &p2Keys[i][0])
		sbox(&s[0])
		internal(s)
	}
	for i := half + p2Partial; i < p2Full+p2Partial; i++ {
		s[0].Add(&s[0], &p2Keys[i][0])
		s[1].Add(&s[1], &p2Keys[i][1])
		sbox(&s[0])
		sbox(&s[1])
		external(s)
	}
}

// Compress is the compression function of the tree and of the hash: right + permutation(left, right)[1].
func Compress(left, right *fr.Element) fr.Element {
	s := [2]fr.Element{*left, *right}
	permute(&s)
	var out fr.Element
	out.Add(right, &s[1])
	return out
}

// Hash is the hash of a list in the circuits: it starts at zero and folds compress(s, x) over the elements. The first element of
// every list is a domain tag, so lists of different kinds never collide, and every kind has a fixed length.
func Hash(in ...fr.Element) fr.Element {
	var s fr.Element
	for i := range in {
		s = Compress(&s, &in[i])
	}
	return s
}

// ElementFromBytes reads a canonical 32 byte big endian element: a value which is not below the order of the field is refused (it
// would be a second encoding of a smaller one).
func ElementFromBytes(b []byte) (fr.Element, error) {
	var e fr.Element
	if len(b) != fr.Bytes {
		return e, fmt.Errorf("stageb: a field element has %d bytes, not %d", fr.Bytes, len(b))
	}
	if err := e.SetBytesCanonical(b); err != nil {
		return e, fmt.Errorf("stageb: %w", err)
	}
	return e, nil
}
