// Copyright (c) 2020 vechain.org.
// Licensed under the MIT license, see LICENSE.

// Package vrf is the verifiable random function ECVRF-SECP256K1-SHA256-TAI of
// draft-irtf-cfrg-vrf-06, on the same keys the nodes sign with. Only the owner of
// a private key can compute the output for an input, anybody can check it against
// the public key, and there is exactly one valid output per key and input.
//
// Ported from github.com/vechain/go-ecvrf (commit 5d5a3ef70fc9), which needs a
// newer Go version than this module declares. The secp256k1 operations are the
// ones of go-ethereum here, and the test vectors are the original ones.
package vrf

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/crypto"
)

const (
	suite = 0xfe // ECVRF-SECP256K1-SHA256-TAI

	pointLen     = 33 // compressed point
	challengeLen = 16
	scalarLen    = 32

	// ProofLen is the length of a proof: gamma, the challenge c and s.
	ProofLen = pointLen + challengeLen + scalarLen
)

var errInvalidProof = errors.New("vrf: invalid proof")

type point struct{ x, y *big.Int }

func curve() elliptic.Curve { return crypto.S256() }

func order() *big.Int { return curve().Params().N }

// Prove returns the output for alpha under the key, and the proof of it.
func Prove(key *ecdsa.PrivateKey, alpha []byte) (beta, proof []byte, err error) {
	if key == nil || key.D == nil || key.X == nil || key.Y == nil || !curve().IsOnCurve(key.X, key.Y) {
		return nil, nil, errors.New("vrf: invalid private key")
	}
	h, err := hashToCurve(point{key.X, key.Y}, alpha)
	if err != nil {
		return nil, nil, err
	}
	gamma := scalarMult(h, key.D)
	k := nonce(key.D, marshal(h))

	kB := scalarBaseMult(k)
	c := hashPoints(h, gamma, kB, scalarMult(h, k))

	// s = k + c*x mod q
	s := new(big.Int).Mul(c, key.D)
	s.Add(s, k)
	s.Mod(s, order())

	proof = append(marshal(gamma), pad(c, challengeLen)...)
	proof = append(proof, pad(s, scalarLen)...)
	return gammaToHash(gamma), proof, nil
}

// Verify checks the proof of the output for alpha under the key, and returns the
// output.
func Verify(key *ecdsa.PublicKey, alpha, proof []byte) (beta []byte, err error) {
	if key == nil || key.X == nil || key.Y == nil || !curve().IsOnCurve(key.X, key.Y) {
		return nil, errors.New("vrf: invalid public key")
	}
	gamma, c, s, err := decode(proof)
	if err != nil {
		return nil, err
	}
	// A proof comes from other nodes. Whatever it makes the curve operations do,
	// it must not take the node down.
	defer func() {
		if r := recover(); r != nil {
			beta, err = nil, fmt.Errorf("vrf: invalid proof: %v", r)
		}
	}()

	pk := point{key.X, key.Y}
	h, err := hashToCurve(pk, alpha)
	if err != nil {
		return nil, err
	}
	u, uOK := sub(scalarBaseMult(s), scalarMult(pk, c))   // s*B - c*Y
	v, vOK := sub(scalarMult(h, s), scalarMult(gamma, c)) // s*H - c*gamma
	if !uOK || !vOK {
		return nil, errInvalidProof
	}
	if hashPoints(h, gamma, u, v).Cmp(c) != 0 {
		return nil, errInvalidProof
	}
	return gammaToHash(gamma), nil
}

// ProofToHash returns the output a proof stands for, without checking the proof.
// Use it only on proofs which have been verified before.
func ProofToHash(proof []byte) ([]byte, error) {
	gamma, _, _, err := decode(proof)
	if err != nil {
		return nil, err
	}
	return gammaToHash(gamma), nil
}

func decode(proof []byte) (gamma point, c, s *big.Int, err error) {
	if len(proof) != ProofLen {
		return point{}, nil, nil, errInvalidProof
	}
	gamma, ok := unmarshal(proof[:pointLen])
	if !ok {
		return point{}, nil, nil, errInvalidProof
	}
	c = new(big.Int).SetBytes(proof[pointLen : pointLen+challengeLen])
	s = new(big.Int).SetBytes(proof[pointLen+challengeLen:])
	if c.Sign() == 0 || s.Sign() == 0 || s.Cmp(order()) >= 0 {
		return point{}, nil, nil, errInvalidProof
	}
	return gamma, c, s, nil
}

// hashToCurve is the try and increment method of the draft, section 5.4.1.1.
func hashToCurve(pk point, alpha []byte) (point, error) {
	pkBytes := marshal(pk)
	for ctr := 0; ctr < 256; ctr++ {
		hasher := sha256.New()
		hasher.Write([]byte{suite, 0x01})
		hasher.Write(pkBytes)
		hasher.Write(alpha)
		hasher.Write([]byte{byte(ctr)})
		if h, ok := unmarshal(hasher.Sum([]byte{0x02})); ok {
			return h, nil
		}
	}
	return point{}, errors.New("vrf: no point found for the input")
}

func hashPoints(points ...point) *big.Int {
	hasher := sha256.New()
	hasher.Write([]byte{suite, 0x02})
	for _, p := range points {
		hasher.Write(marshal(p))
	}
	return new(big.Int).SetBytes(hasher.Sum(nil)[:challengeLen])
}

func gammaToHash(gamma point) []byte {
	hasher := sha256.New()
	hasher.Write([]byte{suite, 0x03})
	hasher.Write(marshal(gamma))
	return hasher.Sum(nil)
}

// nonceTag is the "additional data" of RFC 6979 section 3.6 of the nonce of a proof. Without it the nonce is the one
// which deterministic ECDSA (crypto.Sign) uses for the digest SHA256(message): one proof and one ECDSA signature of
// that digest with the same key then give the private key away. With it the seed is longer than the one of any
// ECDSA signature, so the nonces of the two never meet. The proofs change, the outputs do not (they depend on gamma
// only), and Verify does not use the nonce, so proofs made before the tag still verify.
var nonceTag = []byte("smilo-sport-vrf-nonce")

// nonce is the deterministic nonce of RFC 6979 section 3.2 for HMAC-SHA256 and the 256 bit order of secp256k1, with
// the additional data nonceTag (section 3.6).
func nonce(key *big.Int, message []byte) *big.Int {
	digest := sha256.Sum256(message)
	h := new(big.Int).SetBytes(digest[:])
	h.Mod(h, order()) // bits2octets

	seed := append(pad(key, scalarLen), pad(h, scalarLen)...)
	seed = append(seed, nonceTag...)
	mac := func(k []byte, parts ...[]byte) []byte {
		m := hmac.New(sha256.New, k)
		for _, p := range parts {
			m.Write(p)
		}
		return m.Sum(nil)
	}
	v := make([]byte, sha256.Size)
	for i := range v {
		v[i] = 0x01
	}
	k := make([]byte, sha256.Size)
	for _, sep := range []byte{0x00, 0x01} {
		k = mac(k, v, []byte{sep}, seed)
		v = mac(k, v)
	}
	for {
		v = mac(k, v)
		if n := new(big.Int).SetBytes(v); n.Sign() > 0 && n.Cmp(order()) < 0 {
			return n
		}
		k = mac(k, v, []byte{0x00})
		v = mac(k, v)
	}
}

func marshal(p point) []byte { return elliptic.MarshalCompressed(curve(), p.x, p.y) }

func unmarshal(in []byte) (point, bool) {
	if len(in) != pointLen || (in[0] != 0x02 && in[0] != 0x03) {
		return point{}, false
	}
	key, err := crypto.DecompressPubkey(in)
	if err != nil {
		return point{}, false
	}
	return point{key.X, key.Y}, true
}

func scalarMult(p point, k *big.Int) point {
	x, y := curve().ScalarMult(p.x, p.y, k.Bytes())
	return point{x, y}
}

func scalarBaseMult(k *big.Int) point {
	x, y := curve().ScalarBaseMult(k.Bytes())
	return point{x, y}
}

// sub returns a-b. It refuses two points with the same x, so a-a, which is the
// point at infinity, and a-(-a), which is a doubling: the addition with cgo
// handles neither, and an honest proof doesn't need them.
func sub(a, b point) (point, bool) {
	if a.x.Cmp(b.x) == 0 {
		return point{}, false
	}
	x, y := curve().Add(a.x, a.y, b.x, new(big.Int).Sub(curve().Params().P, b.y))
	return point{x, y}, true
}

func pad(v *big.Int, length int) []byte {
	out := make([]byte, length)
	b := v.Bytes()
	copy(out[length-len(b):], b)
	return out
}
