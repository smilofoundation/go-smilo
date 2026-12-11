package vrf

import (
	"crypto/sha256"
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

// The test vectors of github.com/vechain/go-ecvrf, which this is ported from. The outputs and the old proofs are
// the vectors; the proofs the node makes now differ from them, because the nonce has a tag (nonceTag).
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
		assert.Equal(t, c.Beta, hex.EncodeToString(beta), "output of case %d", i)
		assert.NotEqual(t, c.Pi, hex.EncodeToString(proof), "the nonce has a tag, so the proof of case %d changed", i)

		// a proof made before the tag still verifies, and stands for the same output
		old, err := hex.DecodeString(c.Pi)
		require.NoError(t, err)
		oldBeta, err := Verify(&key.PublicKey, alpha, old)
		require.NoError(t, err, "old proof of case %d", i)
		assert.Equal(t, beta, oldBeta)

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

// The nonce of a proof must not be the nonce which deterministic ECDSA takes for any digest the attacker can
// compute: with one proof and one ECDSA signature with the same nonce, the private key follows. The digest which the
// untagged nonce met is SHA256 of the compressed point the input is hashed to.
func TestNonceIsNotTheEcdsaNonce(t *testing.T) {
	for i := 0; i < 20; i++ {
		key, err := crypto.GenerateKey()
		require.NoError(t, err)
		alpha := []byte{byte(i), 0x42}
		h, err := hashToCurve(point{key.X, key.Y}, alpha)
		require.NoError(t, err)
		digest := sha256.Sum256(marshal(h))

		sig, err := crypto.Sign(digest[:], key)
		require.NoError(t, err)
		r := new(big.Int).SetBytes(sig[:32]) // the x of the nonce point of the signature

		kB := scalarBaseMult(nonce(key.D, marshal(h)))
		assert.NotEqual(t, 0, new(big.Int).Mod(kB.x, order()).Cmp(r), "VRF nonce is the ECDSA nonce, round %d", i)
	}
}

// A pinned proof: a change of the nonce (or of anything else a proof depends on) must be on purpose.
func TestProofIsPinned(t *testing.T) {
	key, err := crypto.HexToECDSA("b71c71a67e1177ad4e901695e1b4b9ee17ae16c6668d313eac2f96dbcda3f291")
	require.NoError(t, err)
	beta, proof, err := Prove(key, []byte("smilo-sport-lottery"))
	require.NoError(t, err)
	assert.Equal(t, "2cdf8ec4fcf911a1501ce05d9084af5142bd045ac8bb04b57bc17c6544a13c49", hex.EncodeToString(beta))
	verified, err := Verify(&key.PublicKey, []byte("smilo-sport-lottery"), proof)
	require.NoError(t, err)
	assert.Equal(t, beta, verified)
	assert.Equal(t, "0218d9f8acc541287cfecd1ba5d7a48d3b0713f00d1d1d8d434b87c41118fd38f405f32992e9f9ed23c1574bf8587f49b07982bbaa2cbe85ae7d9d0f50debc79271d4095fe8efab15551e5112636e0a258", hex.EncodeToString(proof))
}
