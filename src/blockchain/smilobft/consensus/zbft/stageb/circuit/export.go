package circuit

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/consensys/gnark/backend/groth16"
	groth16bn "github.com/consensys/gnark/backend/groth16/bn254"
	"github.com/consensys/gnark/backend/witness"
	"github.com/consensys/gnark/frontend"
)

type fixture struct {
	Alpha  string   `json:"alpha"`  // G1, 64 bytes x||y
	Beta   string   `json:"beta"`   // G2, 128 bytes: x.imag, x.real, y.imag, y.real
	Gamma  string   `json:"gamma"`  // G2
	Delta  string   `json:"delta"`  // G2
	K      []string `json:"k"`      // G1 of the public inputs, the first for the constant one
	A      string   `json:"a"`      // proof: G1
	B      string   `json:"b"`      // proof: G2
	C      string   `json:"c"`      // proof: G1
	Public []string `json:"public"` // 32 bytes big endian each, without the constant one
	// Named is the same public inputs by name, from the struct of the circuit: the node checks its order against Public.
	Named map[string]string `json:"named"`
	// CircuitSHA256 is the hash of circuit.go the key was made for: the node tests refuse a fixture of another circuit.
	CircuitSHA256 string `json:"circuit_sha256"`
}

func ExportFixture(path string, proof groth16.Proof, vk groth16.VerifyingKey, pub witness.Witness, asg *RegCircuit) {
	v := vk.(*groth16bn.VerifyingKey)
	p := proof.(*groth16bn.Proof)
	h := func(b []byte) string { return hex.EncodeToString(b) }
	g1 := func(x interface{ RawBytes() [64]byte }) string { r := x.RawBytes(); return h(r[:]) }
	f := fixture{Alpha: "", Beta: "", Gamma: "", Delta: ""}
	a := v.G1.Alpha.RawBytes()
	f.Alpha = h(a[:])
	b := v.G2.Beta.RawBytes()
	f.Beta = h(b[:])
	g := v.G2.Gamma.RawBytes()
	f.Gamma = h(g[:])
	d := v.G2.Delta.RawBytes()
	f.Delta = h(d[:])
	for i := range v.G1.K {
		f.K = append(f.K, g1(&v.G1.K[i]))
	}
	f.A = g1(&p.Ar)
	bb := p.Bs.RawBytes()
	f.B = h(bb[:])
	f.C = g1(&p.Krs)
	vec := pub.Vector().(fr.Vector)
	for i := range vec {
		e := vec[i].Bytes()
		f.Public = append(f.Public, h(e[:]))
	}
	hb := func(v frontend.Variable) string {
		var b big.Int
		switch x := v.(type) {
		case *big.Int:
			b.Set(x)
		case uint64:
			b.SetUint64(x)
		case int:
			b.SetInt64(int64(x))
		default:
			panic("unexpected type of a public input")
		}
		var e fr.Element
		e.SetBigInt(&b)
		bs := e.Bytes()
		return hex.EncodeToString(bs[:])
	}
	f.Named = map[string]string{"Nullifier": hb(asg.Nullifier), "NewCommit": hb(asg.NewCommit), "NewKeyHash": hb(asg.NewKeyHash),
		"NewTerm": hb(asg.NewTerm), "NoteRoot": hb(asg.NoteRoot), "VerdictAcc": hb(asg.VerdictAcc), "JudgedCount": hb(asg.JudgedCount),
		"Domain": hb(asg.Domain), "SeatFloor": hb(asg.SeatFloor), "Fee": hb(asg.Fee), "Relayer": hb(asg.Relayer)}
	src, err := os.ReadFile("circuit.go")
	if err != nil {
		panic(err)
	}
	sum := sha256.Sum256(src)
	f.CircuitSHA256 = hex.EncodeToString(sum[:])
	out, _ := json.MarshalIndent(f, "", " ")
	if err := os.WriteFile(path, out, 0o644); err != nil {
		panic(err)
	}
}
