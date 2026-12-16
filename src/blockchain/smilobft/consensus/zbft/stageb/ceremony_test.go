package stageb

import (
	"encoding/json"
	"math/big"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// A key made by the ceremony tool (circuit/ceremony: three parties for each phase, at the smallest domain, for the deposit circuit), in the
// blob the genesis holds, verifies a proof in the node's own verifier: the tool's keys are the node's keys. The file is made by
// ZBFT_CEREMONY_MINI_VECTOR=<dir> go test -run TestWriteMiniVector in the ceremony package (CI makes a new one and points ZBFT_CEREMONY_MINI at it).
func TestCeremonySealedKeyVerifiesInTheNodeVerifier(t *testing.T) {
	f := readFixture(t, "ceremony_mini_deposit")
	if path := os.Getenv("ZBFT_CEREMONY_MINI"); path != "" { // CI: a new ceremony of the mini size, made just now
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		f = fixture{}
		require.NoError(t, json.Unmarshal(raw, &f))
	}
	require.Equal(t, pinOf(t, f.Files), f.CircuitSHA256, "the key was made for other sources of the circuit: make it again (make zbft-stageb-fixtures)")
	var blob []byte
	for _, s := range []string{f.Alpha, f.Beta, f.Gamma, f.Delta} {
		blob = append(blob, unhex(t, s)...)
	}
	for _, s := range f.K {
		blob = append(blob, unhex(t, s)...)
	}
	vk, err := ParseVerifyingKey(blob) // the blob as the genesis holds a key
	require.NoError(t, err)
	proof, err := NewProof(append(append(unhex(t, f.A), unhex(t, f.B)...), unhex(t, f.C)...))
	require.NoError(t, err)
	var in []*big.Int
	for _, s := range f.Public {
		in = append(in, new(big.Int).SetBytes(unhex(t, s)))
	}
	require.NoError(t, vk.Verify(proof, in))

	// not under the single party key of the fixture of the same circuit, and the proof of that one is not accepted by this key
	vk0, proof0, in0 := loadNamed(t, "deposit")
	require.Error(t, vk0.Verify(proof, in))
	require.Error(t, vk.Verify(proof0, in0))
	// a changed public input does not verify
	in[0] = new(big.Int).Add(in[0], big.NewInt(1))
	require.Error(t, vk.Verify(proof, in))
}
