package circuit

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/consensys/gnark/backend/groth16"
	groth16bn "github.com/consensys/gnark/backend/groth16/bn254"
	"github.com/consensys/gnark/constraint"
	"github.com/consensys/gnark/frontend"
	"github.com/consensys/gnark/frontend/cs/r1cs"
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
	// CircuitSHA256 is the hash of the files of the circuit (Files, in this order) the key was made for: the node tests refuse a fixture of another circuit.
	CircuitSHA256 string `json:"circuit_sha256"`
	// Circuit is the name of the circuit and Files the sources the hash covers (see Pin); Order is the names of the public inputs in
	// the order of the circuit.
	Circuit string   `json:"circuit"`
	Files   []string `json:"files"`
	Order   []string `json:"order"`
}

// ExportFixture compiles a circuit, makes a single party test key, proves the honest witness and writes <dir>/<name>.json. The key is
// a test key: never for a chain. It returns the number of constraints and of public inputs.
func ExportFixture(dir string, spec Spec) (constraints, public int, err error) {
	cir := spec.New()
	ccs, err := frontend.Compile(ecc.BN254.ScalarField(), r1cs.NewBuilder, cir)
	if err != nil {
		return 0, 0, err
	}
	pk, vk, err := groth16.Setup(ccs)
	if err != nil {
		return 0, 0, err
	}
	return ExportFixtureWithKeys(dir, spec, ccs, pk, vk)
}

// ExportFixtureWithKeys is ExportFixture for keys which are given: the ones of a ceremony. It proves the honest witness of the spec under pk,
// checks the proof under vk and writes <dir>/<name>.json with vk, the proof and the public inputs.
func ExportFixtureWithKeys(dir string, spec Spec, ccs constraint.ConstraintSystem, pk groth16.ProvingKey, vk groth16.VerifyingKey) (constraints, public int, err error) {
	asg := spec.Default()
	full, err := frontend.NewWitness(asg, ecc.BN254.ScalarField())
	if err != nil {
		return 0, 0, err
	}
	pub, err := full.Public()
	if err != nil {
		return 0, 0, err
	}
	proof, err := groth16.Prove(ccs, pk, full)
	if err != nil {
		return 0, 0, err
	}
	if err := groth16.Verify(proof, vk, pub); err != nil {
		return 0, 0, err
	}
	v := vk.(*groth16bn.VerifyingKey)
	p := proof.(*groth16bn.Proof)
	h := func(b []byte) string { return hex.EncodeToString(b) }
	g1 := func(x interface{ RawBytes() [64]byte }) string { r := x.RawBytes(); return h(r[:]) }
	f := fixture{}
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
	// the names of the public inputs, in the order of the struct of the circuit (the order of the public vector)
	f.Named = map[string]string{}
	rv := reflect.ValueOf(asg).Elem()
	for i := 0; i < rv.NumField(); i++ {
		if !strings.Contains(rv.Type().Field(i).Tag.Get("gnark"), "public") {
			continue
		}
		name := rv.Type().Field(i).Name
		f.Order = append(f.Order, name)
		f.Named[name] = hexOfVariable(rv.Field(i).Interface())
	}
	if len(f.Order) != len(f.Public) {
		return 0, 0, fmt.Errorf("%s: %d named public inputs, %d in the vector", spec.Name, len(f.Order), len(f.Public))
	}
	for i, name := range f.Order {
		if f.Named[name] != f.Public[i] {
			return 0, 0, fmt.Errorf("%s: public input %s is not at index %d", spec.Name, name, i)
		}
	}
	f.Circuit, f.Files = spec.Name, spec.Files
	if f.CircuitSHA256, err = Pin(".", spec.Files); err != nil {
		return 0, 0, err
	}
	out, _ := json.MarshalIndent(f, "", " ")
	if err := os.WriteFile(filepath.Join(dir, spec.Name+".json"), out, 0o644); err != nil {
		return 0, 0, err
	}
	return ccs.GetNbConstraints(), len(f.Public), nil
}

func hexOfVariable(v interface{}) string {
	var b big.Int
	switch x := v.(type) {
	case *big.Int:
		b.Set(x)
	case uint64:
		b.SetUint64(x)
	case int:
		b.SetInt64(int64(x))
	case fr.Element:
		x.BigInt(&b)
	default:
		panic(fmt.Sprintf("unexpected type %T of a public input", v))
	}
	var e fr.Element
	e.SetBigInt(&b)
	bs := e.Bytes()
	return hex.EncodeToString(bs[:])
}
