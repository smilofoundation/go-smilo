package stageb

import (
	"bytes"
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/crypto/bn256"
)

// Order is the order of the scalar field of BN254 (r): every public input of a proof is below it.
var Order, _ = new(big.Int).SetString("21888242871839275222246405745257275088548364400416034343698204186575808495617", 10)

const (
	g1Size = 64
	g2Size = 128
	fSize  = 32
)

// VerifyingKey is the key of one circuit, in the raw encoding of gnark-crypto (G1: x, y; G2: x.imag, x.real, y.imag, y.real, each
// 32 bytes big endian), which is the encoding of the EVM precompiles.
type VerifyingKey struct {
	alpha         *bn256.G1
	beta, gamma   *bn256.G2
	delta         *bn256.G2
	k             []*bn256.G1 // k[0] is for the constant one, k[i+1] for the public input i
	nPublicInputs int
}

// Proof is a Groth16 proof.
type Proof struct {
	A *bn256.G1
	B *bn256.G2
	C *bn256.G1
}

func g1(b []byte) (*bn256.G1, error) {
	if len(b) != g1Size {
		return nil, fmt.Errorf("stageb: a G1 point has %d bytes, not %d", g1Size, len(b))
	}
	p := new(bn256.G1)
	if _, err := p.Unmarshal(b); err != nil {
		return nil, fmt.Errorf("stageb: bad G1 point: %w", err)
	}
	return p, nil
}

func g2(b []byte) (*bn256.G2, error) {
	if len(b) != g2Size {
		return nil, fmt.Errorf("stageb: a G2 point has %d bytes, not %d", g2Size, len(b))
	}
	p := new(bn256.G2)
	if _, err := p.Unmarshal(b); err != nil {
		return nil, fmt.Errorf("stageb: bad G2 point: %w", err)
	}
	return p, nil
}

// NewVerifyingKey reads the points of a key: alpha (G1), beta, gamma, delta (G2) and k (G1, one more than the public inputs).
// Unmarshal checks that each point is on its curve, and, for G2, in the right subgroup.
func NewVerifyingKey(alpha, beta, gamma, delta []byte, k [][]byte) (*VerifyingKey, error) {
	if len(k) < 1 {
		return nil, errors.New("stageb: a key has at least the point of the constant one")
	}
	v := &VerifyingKey{nPublicInputs: len(k) - 1}
	var err error
	if v.alpha, err = g1(alpha); err != nil {
		return nil, err
	}
	if v.beta, err = g2(beta); err != nil {
		return nil, err
	}
	if v.gamma, err = g2(gamma); err != nil {
		return nil, err
	}
	if v.delta, err = g2(delta); err != nil {
		return nil, err
	}
	for i := range k {
		p, err := g1(k[i])
		if err != nil {
			return nil, err
		}
		v.k = append(v.k, p)
	}
	return v, nil
}

// NumPublicInputs is the number of public inputs a proof of this key has.
func (v *VerifyingKey) NumPublicInputs() int { return v.nPublicInputs }

// NewProof reads a proof from its raw bytes: A (64), B (128), C (64).
func NewProof(raw []byte) (*Proof, error) {
	if len(raw) != 2*g1Size+g2Size {
		return nil, fmt.Errorf("stageb: a proof has %d bytes, not %d", len(raw), 2*g1Size+g2Size)
	}
	a, err := g1(raw[:g1Size])
	if err != nil {
		return nil, err
	}
	b, err := g2(raw[g1Size : g1Size+g2Size])
	if err != nil {
		return nil, err
	}
	c, err := g1(raw[g1Size+g2Size:])
	if err != nil {
		return nil, err
	}
	return &Proof{A: a, B: b, C: c}, nil
}

// Verify checks a proof against the public inputs: e(A, B) = e(alpha, beta) * e(vk_x, gamma) * e(C, delta), with
// vk_x = k[0] + sum(input[i] * k[i+1]). Every input must be below the order of the field (a larger one is an alias of a smaller one,
// and would make two encodings of one statement). The check is a single pairing product.
func (v *VerifyingKey) Verify(p *Proof, inputs []*big.Int) (err error) {
	// A key or a proof which did not come from NewVerifyingKey and NewProof (a zero value) must not panic a node which validates a
	// block: it is refused.
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("stageb: a key or a proof which was not made by its constructor: %v", r)
		}
	}()
	if v == nil || v.alpha == nil || v.beta == nil || v.gamma == nil || v.delta == nil || len(v.k) != v.nPublicInputs+1 {
		return errors.New("stageb: no verifying key")
	}
	if p == nil || p.A == nil || p.B == nil || p.C == nil {
		return errors.New("stageb: no proof")
	}
	if len(inputs) != v.nPublicInputs {
		return fmt.Errorf("stageb: %d public inputs, the key has %d", len(inputs), v.nPublicInputs)
	}
	x := new(bn256.G1).Set(v.k[0])
	for i, in := range inputs {
		if in == nil || in.Sign() < 0 || in.Cmp(Order) >= 0 {
			return fmt.Errorf("stageb: public input %d is not below the order of the field", i)
		}
		if in.Sign() == 0 {
			continue
		}
		x.Add(x, new(bn256.G1).ScalarMult(v.k[i+1], in))
	}
	negA := new(bn256.G1).Neg(p.A)
	if !bn256.PairingCheck([]*bn256.G1{negA, v.alpha, x, p.C}, []*bn256.G2{p.B, v.beta, v.gamma, v.delta}) {
		return errors.New("stageb: the proof does not verify")
	}
	return nil
}

// same reports whether two keys are the same key (the points of the key which no two circuits share).
func (v *VerifyingKey) same(o *VerifyingKey) bool {
	if v.nPublicInputs != o.nPublicInputs || len(v.k) != len(o.k) || !bytes.Equal(v.alpha.Marshal(), o.alpha.Marshal()) ||
		!bytes.Equal(v.delta.Marshal(), o.delta.Marshal()) {
		return false
	}
	for i := range v.k {
		if !bytes.Equal(v.k[i].Marshal(), o.k[i].Marshal()) {
			return false
		}
	}
	return true
}
