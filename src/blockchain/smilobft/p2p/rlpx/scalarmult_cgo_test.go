//go:build cgo && !gofuzz

package rlpx

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/crypto/secp256k1"
)

// TestScalarMultNonCanonicalCoordinate checks the hand edit of the vendored
// ext.h (go-ethereum 1.17.0, "crypto/secp256k1: fix coordinate check"): a point
// whose coordinate is not below the field prime must be refused by the C scalar
// multiplication, not silently reduced.
func TestScalarMultNonCanonicalCoordinate(t *testing.T) {
	c := secp256k1.S256()
	x := new(big.Int).Add(c.P, big.NewInt(5))
	if rx, ry := c.ScalarMult(x, c.Gy, big.NewInt(2).Bytes()); rx != nil || ry != nil {
		t.Fatalf("ScalarMult accepted a coordinate >= P: %v", rx)
	}
	if rx, _ := c.ScalarMult(c.Gx, c.Gy, big.NewInt(2).Bytes()); rx == nil {
		t.Fatal("ScalarMult refused the generator")
	}
}
