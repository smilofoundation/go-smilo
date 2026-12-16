package stageb

import (
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/stretchr/testify/require"
)

// The field of the circuits is the scalar field of BN254: the order of the vendored fr package is the Order of the verifier.
func TestFrModulus(t *testing.T) {
	require.Equal(t, Order.String(), fr.Modulus().String())
}
