package stageb

import (
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

type fixture struct {
	Alpha, Beta, Gamma, Delta string
	K                         []string
	A, B, C                   string
	Public                    []string
}

func unhex(t *testing.T, s string) []byte {
	b, err := hex.DecodeString(s)
	require.NoError(t, err)
	return b
}

func loadFixture(t *testing.T) (*VerifyingKey, *Proof, []*big.Int) {
	raw, err := os.ReadFile("testdata/register_v4.json")
	require.NoError(t, err)
	var f fixture
	require.NoError(t, json.Unmarshal(raw, &f))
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
	require.Error(t, vk.Verify(proof, in[:10]))
	over := append([]*big.Int{}, in...)
	over[0] = new(big.Int).Add(in[0], Order)
	require.Error(t, vk.Verify(proof, over), "an alias above the order is refused")
}
