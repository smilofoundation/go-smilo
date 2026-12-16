package stageb

import (
	"fmt"
	"math/big"
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

type memStorage map[common.Hash]common.Hash

func (m memStorage) Get(k common.Hash) common.Hash { return m[k] }
func (m memStorage) Set(k, v common.Hash)          { m[k] = v }

// The domain and the rho of a deposit have golden values: the wallet of task 8d computes the same. A change of either is a change of
// every nullifier of a chain.
func TestDomainAndDepositRhoGolden(t *testing.T) {
	d, err := Domain(big.NewInt(1337))
	require.NoError(t, err)
	require.Equal(t, Hash(fromSmall(DomDomain), fromSmall(1337)), d)
	d2, _ := Domain(big.NewInt(1338))
	require.NotEqual(t, d, d2)
	_, err = Domain(new(big.Int).Set(fr.Modulus()))
	require.Error(t, err)
	_, err = Domain(big.NewInt(0))
	require.Error(t, err)
	_, err = Domain(nil)
	require.Error(t, err)

	o := common.HexToAddress("0x00000000000000000000000000000000000000ab")
	r := DepositRho(o, 7, 2)
	require.Equal(t, Hash(fromSmall(DomDeposit), fromSmall(0xab), fromSmall(7), fromSmall(2)), r)
	require.NotEqual(t, r, DepositRho(o, 7, 3), "the index")
	require.NotEqual(t, r, DepositRho(o, 8, 2), "the nonce")
	o2 := o
	o2[0] = 1
	require.NotEqual(t, r, DepositRho(o2, 7, 2), "the origin, also its high bytes")
}

func TestParseVerifyingKey(t *testing.T) {
	for _, n := range []string{"register", "deposit", "exit", "bond", "unshield"} {
		f := readFixture(t, n)
		blob := append(append(append(unhex(t, f.Alpha), unhex(t, f.Beta)...), unhex(t, f.Gamma)...), unhex(t, f.Delta)...)
		for _, k := range f.K {
			blob = append(blob, unhex(t, k)...)
		}
		vk, err := ParseVerifyingKey(blob)
		require.NoError(t, err, n)
		require.Equal(t, len(f.K)-1, vk.NumPublicInputs(), n)
		ref, proof, public := loadNamed(t, n)
		require.True(t, vk.same(ref), n)
		require.NoError(t, vk.Verify(proof, public), n)
		require.Error(t, vk.Verify(proof, append([]*big.Int{}, public[1:]...)), "a wrong number of inputs")
		_, err = ParseVerifyingKey(blob[:len(blob)-1])
		require.Error(t, err, "a short blob")
		_, err = ParseVerifyingKey(blob[:len(blob)-64])
		if len(f.K) > 1 {
			require.NoError(t, err, "one input less is another key which parses (the count is its length)")
		}
	}
	_, err := ParseVerifyingKey(nil)
	require.Error(t, err)
	bad := make([]byte, 64+3*128+64)
	bad[0] = 1
	_, err = ParseVerifyingKey(bad)
	require.Error(t, err, "points not on the curve")
}

func TestCounters(t *testing.T) {
	c := NewCounters(memStorage{})
	require.Equal(t, uint64(0), c.Live())
	c.SetLive(7)
	require.Equal(t, uint64(7), c.Live())
	require.NoError(t, c.AddShielded(big.NewInt(100)))
	require.NoError(t, c.SubShielded(big.NewInt(40)))
	require.Equal(t, int64(60), c.Shielded().Int64())
	require.Equal(t, ErrUnderflow, c.SubShielded(big.NewInt(61)))
	require.Equal(t, int64(60), c.Shielded().Int64(), "a refused subtraction changes nothing")
	require.Equal(t, ErrOverflow, c.AddShielded(new(big.Int).Lsh(big.NewInt(1), 96)))
	require.Equal(t, ErrUnderflow, c.AddShielded(big.NewInt(-1)))
	require.Equal(t, ErrOverflow, c.SubShielded(big.NewInt(-1)))
	require.NoError(t, c.SubShielded(big.NewInt(60)))
	require.Equal(t, int64(0), c.Shielded().Int64())
	c.SetLive(0)
	require.Equal(t, uint64(0), c.Live())
}

// The wallet computes the rho of a deposit itself (it cannot import the node): these are the node's answers, which the wallet's test pins
// too (circuit/wallet, TestDepositRhoIsTheNodes).
func TestDepositRhoVectorsOfTheWallet(t *testing.T) {
	for _, c := range []struct {
		origin       string
		nonce, index uint64
		rho          string
	}{
		{"0x00000000000000000000000000000000000000de", 0, 0, "21e105adbc039796e25c6cd6347edfd5c54cc4a511603451bd63fd90a5dfc3bd"},
		{"0x00de0000000000000000000000000000000000ad", 5, 0, "27c94dbf45ea0a459df483d1513bf69e1f3f9ede63839c6ae7cf399a038427f7"},
		{"0xffffffffffffffffffffffffffffffffffffffff", 18446744073709551615, 3, "25d30b4b047f436d600b1093d9069f62c6fd4667f0382d852e8ed7fd44b954e4"},
		{"0x0102030405060708090a0b0c0d0e0f1011121314", 7, 1, "1eceaa34cc20a804f49631ecfbd81923c1efab0a843df0feda321d5cddb6f8b2"},
	} {
		r := DepositRho(common.HexToAddress(c.origin), c.nonce, c.index)
		require.Equal(t, c.rho, fmt.Sprintf("%x", r.Bytes()))
	}
}
