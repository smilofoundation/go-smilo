package ceremony

import (
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/consensys/gnark-crypto/ecc"
	"github.com/consensys/gnark/backend/groth16"
	"github.com/consensys/gnark/frontend"
	"github.com/stretchr/testify/require"

	circuit "go-smilo-stageb-circuit"
)

// The test keys: for each circuit the proving key is read back the way the wallet reads it, a proof of the honest witness made with it
// verifies under the verifying key read back, the node blob is the blob of that verifying key, and nothing is written over.
func TestDevKeysProveAndVerify(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, WriteDevKeys(dir))
	for _, s := range circuit.Specs {
		c, err := Compile(s.Name)
		require.NoError(t, err)
		pk := groth16.NewProvingKey(ecc.BN254)
		f, err := os.Open(filepath.Join(dir, s.Name+".pk"))
		require.NoError(t, err)
		_, err = pk.ReadFrom(f) // the call of wallet.NewProver
		f.Close()
		require.NoError(t, err, s.Name)
		vk := groth16.NewVerifyingKey(ecc.BN254)
		f, err = os.Open(filepath.Join(dir, s.Name+".vk"))
		require.NoError(t, err)
		_, err = vk.ReadFrom(f)
		f.Close()
		require.NoError(t, err, s.Name)

		w, err := frontend.NewWitness(s.Default(), ecc.BN254.ScalarField())
		require.NoError(t, err)
		pub, err := w.Public()
		require.NoError(t, err)
		proof, err := groth16.Prove(c.R1CS, pk, w)
		require.NoError(t, err, s.Name)
		require.NoError(t, groth16.Verify(proof, vk, pub), s.Name)

		// the blob of the node is the one of this verifying key, and has the length the node reads: alpha, three G2 points, one G1 for
		// each public input and one for the constant
		raw, err := os.ReadFile(filepath.Join(dir, s.Name+".nodevk"))
		require.NoError(t, err)
		blob, err := hex.DecodeString(strings.TrimSpace(string(raw)))
		require.NoError(t, err)
		want, err := NodeVK(vk)
		require.NoError(t, err)
		require.Equal(t, want, blob, s.Name)
		require.Equal(t, 64+3*128+64*(c.R1CS.GetNbPublicVariables()), len(blob), s.Name)
	}
	marker, err := os.ReadFile(filepath.Join(dir, "TEST-KEYS-ONE-PARTY.txt"))
	require.NoError(t, err)
	require.Contains(t, string(marker), "ONE party")
	keys, err := os.ReadFile(filepath.Join(dir, "genesis-keys.json"))
	require.NoError(t, err)
	for _, s := range circuit.Specs {
		require.Contains(t, string(keys), `"`+s.Name+`": "0x`)
	}
	// never over a file
	require.Error(t, WriteDevKeys(dir))
}
