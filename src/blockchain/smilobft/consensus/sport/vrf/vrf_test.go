package vrf

import (
	"encoding/hex"
	"encoding/json"
	"io/ioutil"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The test vectors of github.com/vechain/go-ecvrf, which this is ported from.
func TestVectors(t *testing.T) {
	data, err := ioutil.ReadFile("testdata/secp256_k1_sha256_tai.json")
	require.NoError(t, err)
	var cases []struct{ Sk, Pk, Alpha, Pi, Beta string }
	require.NoError(t, json.Unmarshal(data, &cases))
	require.NotEmpty(t, cases)

	for i, c := range cases {
		// some keys of the vectors are written without their leading zeros
		key, err := crypto.HexToECDSA(strings.Repeat("0", 64-len(c.Sk)) + c.Sk)
		require.NoError(t, err)
		assert.Equal(t, c.Pk, hex.EncodeToString(crypto.CompressPubkey(&key.PublicKey)), "case %d", i)
		alpha, err := hex.DecodeString(c.Alpha)
		require.NoError(t, err)

		beta, proof, err := Prove(key, alpha)
		require.NoError(t, err)
		assert.Equal(t, c.Pi, hex.EncodeToString(proof), "proof of case %d", i)
		assert.Equal(t, c.Beta, hex.EncodeToString(beta), "output of case %d", i)

		verified, err := Verify(&key.PublicKey, alpha, proof)
		require.NoError(t, err)
		assert.Equal(t, beta, verified)

		unchecked, err := ProofToHash(proof)
		require.NoError(t, err)
		assert.Equal(t, beta, unchecked)
	}
}

func TestVerifyRejects(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	other, err := crypto.GenerateKey()
	require.NoError(t, err)
	alpha := []byte("input")
	_, proof, err := Prove(key, alpha)
	require.NoError(t, err)

	_, err = Verify(&other.PublicKey, alpha, proof)
	assert.Error(t, err, "another key")
	_, err = Verify(&key.PublicKey, []byte("other"), proof)
	assert.Error(t, err, "another input")
	_, err = Verify(&key.PublicKey, alpha, proof[1:])
	assert.Error(t, err, "short proof")
	_, err = Verify(&key.PublicKey, alpha, make([]byte, ProofLen))
	assert.Error(t, err, "empty proof")
	for i := range proof {
		changed := append([]byte{}, proof...)
		changed[i] ^= 0x01
		_, err = Verify(&key.PublicKey, alpha, changed)
		assert.Error(t, err, "byte %d changed", i)
	}
}

// A proof made with a zero nonce puts both check points at infinity. The curve
// code with and without cgo would answer differently, so it is refused outright.
func TestVerifyRefusesZeroNonce(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	alpha := []byte("input")
	h, err := hashToCurve(point{key.X, key.Y}, alpha)
	require.NoError(t, err)
	gamma := scalarMult(h, key.D)

	infinity := point{new(big.Int), new(big.Int)}
	c := hashPoints(h, gamma, infinity, infinity)
	s := new(big.Int).Mod(new(big.Int).Mul(c, key.D), order())
	proof := append(append(marshal(gamma), pad(c, challengeLen)...), pad(s, scalarLen)...)

	_, err = Verify(&key.PublicKey, alpha, proof)
	assert.Error(t, err)
}
