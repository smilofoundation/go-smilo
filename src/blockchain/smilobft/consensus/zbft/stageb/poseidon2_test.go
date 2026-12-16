package stageb

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/stretchr/testify/require"
)

func el(t *testing.T, s string) fr.Element {
	b, err := hex.DecodeString(s)
	require.NoError(t, err)
	e, err := ElementFromBytes(b)
	require.NoError(t, err)
	return e
}

// The vectors were made with the compressor of gnark-crypto (the one the circuits agree with), by the tool of the draft circuit.
func TestPoseidon2Vectors(t *testing.T) {
	raw, err := os.ReadFile("testdata/poseidon2_vectors.json")
	require.NoError(t, err)
	var v struct {
		Compress []struct{ L, R, Out string }
		Hash     []struct {
			In  []string
			Out string
		}
	}
	require.NoError(t, json.Unmarshal(raw, &v))
	require.GreaterOrEqual(t, len(v.Compress), 60)
	require.GreaterOrEqual(t, len(v.Hash), 36)
	for i, c := range v.Compress {
		l, r, want := el(t, c.L), el(t, c.R), el(t, c.Out)
		got := Compress(&l, &r)
		require.True(t, got.Equal(&want), "compress vector %d", i)
	}
	for i, h := range v.Hash {
		var in []fr.Element
		for _, s := range h.In {
			in = append(in, el(t, s))
		}
		want := el(t, h.Out)
		got := Hash(in...)
		require.True(t, got.Equal(&want), "hash vector %d", i)
	}
}

func TestElementFromBytesIsCanonical(t *testing.T) {
	_, err := ElementFromBytes(make([]byte, 31))
	require.Error(t, err)
	_, err = ElementFromBytes(Order.FillBytes(make([]byte, 32)))
	require.Error(t, err, "the order itself is not an element")
	_, err = ElementFromBytes(append(make([]byte, 31), 5))
	require.NoError(t, err)
}

func BenchmarkCompress(b *testing.B) {
	var l, r fr.Element
	l.SetUint64(1)
	r.SetUint64(2)
	for i := 0; i < b.N; i++ {
		l = Compress(&l, &r)
	}
}
