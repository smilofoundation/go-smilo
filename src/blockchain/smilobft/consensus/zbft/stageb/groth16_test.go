package stageb

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto/bn256"
	"github.com/stretchr/testify/require"
)

type fixture struct {
	Alpha, Beta, Gamma, Delta string
	K                         []string
	A, B, C                   string
	Public                    []string
	Named                     map[string]string
	Circuit                   string
	Files                     []string
	Order                     []string
	CircuitSHA256             string `json:"circuit_sha256"`
}

func unhex(t testing.TB, s string) []byte {
	b, err := hex.DecodeString(s)
	require.NoError(t, err)
	return b
}

func loadFixture(t testing.TB) (*VerifyingKey, *Proof, []*big.Int) { return loadNamed(t, "register") }

func readFixture(t testing.TB, name string) fixture {
	raw, err := os.ReadFile("testdata/" + name + ".json")
	require.NoError(t, err)
	var f fixture
	require.NoError(t, json.Unmarshal(raw, &f))
	return f
}

func loadNamed(t testing.TB, name string) (*VerifyingKey, *Proof, []*big.Int) {
	f := readFixture(t, name)
	var k [][]byte
	for _, s := range f.K {
		k = append(k, unhex(t, s))
	}
	vk, err := NewVerifyingKey(unhex(t, f.Alpha), unhex(t, f.Beta), unhex(t, f.Gamma), unhex(t, f.Delta), k)
	require.NoError(t, err)
	proof, err := NewProof(append(append(unhex(t, f.A), unhex(t, f.B)...), unhex(t, f.C)...))
	require.NoError(t, err)
	var in []*big.Int
	for _, s := range f.Public {
		in = append(in, new(big.Int).SetBytes(unhex(t, s)))
	}
	return vk, proof, in
}

// A proof made by gnark 0.16.5 for the draft register circuit verifies with the vendored bn256, and with no other input.
func TestGnarkProofVerifies(t *testing.T) {
	vk, proof, in := loadFixture(t)
	require.Equal(t, 11, vk.NumPublicInputs())
	require.NoError(t, vk.Verify(proof, in))
	for i := range in {
		bad := append([]*big.Int{}, in...)
		bad[i] = new(big.Int).Add(in[i], big.NewInt(1))
		require.Error(t, vk.Verify(proof, bad), "input %d is bound by the proof", i)
	}
	err := vk.Verify(proof, in[:10])
	require.Error(t, err)
	require.Contains(t, err.Error(), "public inputs", "the count is checked before the pairing")
	err = vk.Verify(proof, append(append([]*big.Int{}, in...), big.NewInt(0)))
	require.Error(t, err)
	require.Contains(t, err.Error(), "public inputs")
	for name, bad := range map[string]*big.Int{
		"an alias above the order": new(big.Int).Add(in[0], Order),
		"the order itself":         new(big.Int).Set(Order),
		"a negative number":        big.NewInt(-1),
		"nil":                      nil,
	} {
		over := append([]*big.Int{}, in...)
		over[0] = bad
		err := vk.Verify(proof, over)
		require.Error(t, err, name)
		require.Contains(t, err.Error(), "below the order", name)
	}
	var one = []*big.Int{}
	for range in {
		one = append(one, big.NewInt(0))
	}
	require.Error(t, vk.Verify(proof, one), "all zero inputs do not verify")
	_ = one
}

func TestProofEncoding(t *testing.T) {
	raw, err := os.ReadFile("testdata/register.json")
	require.NoError(t, err)
	var f fixture
	require.NoError(t, json.Unmarshal(raw, &f))
	good := append(append(unhex(t, f.A), unhex(t, f.B)...), unhex(t, f.C)...)
	_, err = NewProof(good)
	require.NoError(t, err)
	_, err = NewProof(append(append([]byte{}, good...), 0))
	require.Error(t, err, "an overlong proof")
	require.Contains(t, err.Error(), fmt.Sprintf("has %d bytes, not %d", len(good)+1, len(good)))
	_, err = NewProof(good[:len(good)-1])
	require.Error(t, err, "a short proof")
	bad := append([]byte{}, good...)
	bad[10] ^= 1 // a point off the curve
	_, err = NewProof(bad)
	require.Error(t, err)
	bad = append([]byte{}, good...)
	bad[len(good)-1] ^= 1
	_, err = NewProof(bad)
	require.Error(t, err)
	bad = append([]byte{}, good...)
	bad[70] ^= 1 // the G2 point
	_, err = NewProof(bad)
	require.Error(t, err)
}

func hexElem(t *testing.T, s string) fr.Element {
	e, err := ElementFromBytes(unhex(t, s))
	require.NoError(t, err)
	return e
}

// The order of the public inputs of the node is the order of the circuit: the named values of the fixture, put in a
// RegisterInputs, give the public vector of the proof, and the proof verifies through VerifyRegister.
func TestRegisterInputsOrder(t *testing.T) {
	raw, err := os.ReadFile("testdata/register.json")
	require.NoError(t, err)
	var f struct {
		Public []string
		Named  map[string]string
	}
	require.NoError(t, json.Unmarshal(raw, &f))
	n := func(k string) fr.Element { return hexElem(t, f.Named[k]) }
	u := func(k string) uint64 { e := n(k); return e.Uint64() }
	big96 := func(k string) *big.Int { e := n(k); return e.BigInt(new(big.Int)) }
	relayer := n("Relayer")
	rb := relayer.Bytes()
	in := &RegisterInputs{
		Nullifier: n("Nullifier"), NewCommit: n("NewCommit"), NewKeyHash: n("NewKeyHash"), NewTerm: u("NewTerm"), NoteRoot: n("NoteRoot"),
		VerdictAcc: n("VerdictAcc"), JudgedCount: u("JudgedCount"), Domain: n("Domain"), SeatFloor: big96("SeatFloor"), Fee: big96("Fee"),
		Relayer: common.BytesToAddress(rb[12:]),
	}
	vec, err := in.Vector()
	require.NoError(t, err)
	require.Len(t, vec, NumRegisterInputs)
	for i, s := range f.Public {
		require.Equal(t, new(big.Int).SetBytes(unhex(t, s)).String(), vec[i].String(), "public input %d", i)
	}
	_, proof, _ := loadFixture(t)
	vk := loadKeys(t)
	require.NoError(t, vk.VerifyRegister(proof, in))

	// each input changed: the proof is refused
	for name, mod := range map[string]func(*RegisterInputs){
		"Nullifier":   func(r *RegisterInputs) { r.Nullifier.SetUint64(1) },
		"NewCommit":   func(r *RegisterInputs) { r.NewCommit.SetUint64(1) },
		"NewKeyHash":  func(r *RegisterInputs) { r.NewKeyHash.SetUint64(1) },
		"NewTerm":     func(r *RegisterInputs) { r.NewTerm++ },
		"NoteRoot":    func(r *RegisterInputs) { r.NoteRoot.SetUint64(1) },
		"VerdictAcc":  func(r *RegisterInputs) { r.VerdictAcc.SetUint64(1) },
		"JudgedCount": func(r *RegisterInputs) { r.JudgedCount++ },
		"Domain":      func(r *RegisterInputs) { r.Domain.SetUint64(1) },
		"SeatFloor":   func(r *RegisterInputs) { r.SeatFloor = new(big.Int).Add(r.SeatFloor, big.NewInt(1)) },
		"Fee":         func(r *RegisterInputs) { r.Fee = new(big.Int).Add(r.Fee, big.NewInt(1)) },
		"Relayer":     func(r *RegisterInputs) { r.Relayer[19] ^= 1 },
	} {
		c := *in
		c.SeatFloor, c.Fee = new(big.Int).Set(in.SeatFloor), new(big.Int).Set(in.Fee)
		mod(&c)
		require.Error(t, vk.VerifyRegister(proof, &c), name)
	}

	// ranges
	c := *in
	c.NewTerm = MaxTerms
	_, err = c.Vector()
	require.True(t, errors.Is(err, ErrInputRange))
	c = *in
	c.Fee = new(big.Int).Lsh(big.NewInt(1), 64)
	_, err = c.Vector()
	require.True(t, errors.Is(err, ErrInputRange))
	c = *in
	c.SeatFloor = new(big.Int).Lsh(big.NewInt(1), 96)
	_, err = c.Vector()
	require.True(t, errors.Is(err, ErrInputRange))
}

// BenchmarkVerifyRegister is the cost of the proof of one registration in a block (the node verifies every anonymous operation).
func BenchmarkVerifyRegister(b *testing.B) {
	vk, proof, in := loadFixture(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := vk.Verify(proof, in); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkVerifyRegisterBlock is a block of 32 anonymous operations verified by the pre-pass of the state processor (one goroutine for each
// core) against the same 32 one after the other: what the parallel pass saves a node on every proposal it checks.
func BenchmarkVerifyRegisterBlock(b *testing.B) {
	vk, proof, in := loadFixture(b)
	const ops = 32
	b.Run("sequential", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			for j := 0; j < ops; j++ {
				if err := vk.Verify(proof, in); err != nil {
					b.Fatal(err)
				}
			}
		}
	})
	b.Run("parallel", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			var wg sync.WaitGroup
			var next atomic.Int64
			for w := 0; w < runtime.GOMAXPROCS(0); w++ {
				wg.Add(1)
				go func() {
					defer wg.Done()
					for next.Add(1) <= ops {
						if err := vk.Verify(proof, in); err != nil {
							b.Error(err)
							return
						}
					}
				}()
			}
			wg.Wait()
		}
	})
}

// A key or a proof which is not made by its constructor (a zero value, nil) is refused and does not panic the node.
func TestVerifyRefusesZeroValues(t *testing.T) {
	vk, proof, in := loadFixture(t)
	require.Error(t, (*VerifyingKey)(nil).Verify(proof, in))
	require.Error(t, (&VerifyingKey{}).Verify(proof, in))
	require.Error(t, (&VerifyingKey{}).Verify(proof, nil))
	require.Error(t, vk.Verify(nil, in))
	require.Error(t, vk.Verify(&Proof{}, in))
	require.Error(t, vk.Verify(&Proof{A: new(bn256.G1), B: new(bn256.G2), C: new(bn256.G1)}, in))
	require.Error(t, vk.Verify(proof, nil))
}
