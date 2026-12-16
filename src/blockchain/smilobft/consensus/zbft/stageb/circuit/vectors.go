package circuit

import (
	"encoding/hex"
	"encoding/json"
	"math/rand"
	"os"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
)

// writeVectors writes test vectors of the native Poseidon2 compression of gnark-crypto (the one the circuits agree with):
// pairs (l, r, compress(l, r)) and lists (in..., h(in...)) for the fold with a domain tag first.
func WriteVectors(path string) {
	rng := rand.New(rand.NewSource(20261216))
	hx := func(e fr.Element) string { b := e.Bytes(); return hex.EncodeToString(b[:]) }
	var one, minusOne fr.Element
	one.SetOne()
	minusOne.Neg(&one)
	type pair struct{ L, R, Out string }
	type list struct {
		In  []string
		Out string
	}
	var out struct {
		Compress []pair
		Hash     []list
	}
	var zero fr.Element
	elems := []fr.Element{zero, one, minusOne}
	for i := 0; i < 60; i++ {
		var e fr.Element
		var buf [48]byte
		rng.Read(buf[:])
		e.SetBytes(buf[:])
		elems = append(elems, e)
	}
	for i := 0; i < len(elems); i++ {
		l, r := elems[i], elems[(i*7+1)%len(elems)]
		c := compress(l, r)
		out.Compress = append(out.Compress, pair{hx(l), hx(r), hx(c)})
	}
	for n := 1; n <= 9; n++ {
		for k := 0; k < 4; k++ {
			var in []fr.Element
			for j := 0; j < n; j++ {
				in = append(in, elems[rng.Intn(len(elems))])
			}
			var s []string
			for _, e := range in {
				s = append(s, hx(e))
			}
			out.Hash = append(out.Hash, list{s, hx(hf(in...))})
		}
	}
	b, _ := json.MarshalIndent(out, "", " ")
	if err := os.WriteFile(path, b, 0o644); err != nil {
		panic(err)
	}
}
