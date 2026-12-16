package stageb

import (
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
