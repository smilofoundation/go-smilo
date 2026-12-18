package backend

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
)

// The reserve check: whole when the account holds at least what it owes, exact when it holds exactly that and the counter of the pools is
// the sum of the pools. Each edge is a case, and a counter which is not the sum of the pools is not exact.
func TestStageBReserve(t *testing.T) {
	v := apiView(t, 5)
	staking.AddToRewardPool(v.db, v.p, 5, big.NewInt(300))  // the term 0
	staking.AddToRewardPool(v.db, v.p, 150, big.NewInt(40)) // the term 1
	shielded := v.l.Shielded()                              // 7000
	require.Equal(t, big.NewInt(7000), shielded)
	owed := big.NewInt(7000 + 340)
	term := v.p.TermOf(6)
	read := func(held *big.Int) (pools, rewards *big.Int, whole, exact bool) {
		pools, rewards, _, whole, exact = reserveOf(v.db, v.p, shielded, held, term)
		return
	}
	pools, rewards, whole, exact := read(owed)
	require.Equal(t, big.NewInt(340), pools)
	require.Equal(t, big.NewInt(340), rewards, "the counter is the sum of the pools")
	require.True(t, whole)
	require.True(t, exact)
	_, _, whole, exact = read(new(big.Int).Add(owed, big.NewInt(1)))
	require.True(t, whole, "a coin more (a donation) is not owed to anybody, and nothing is short")
	require.False(t, exact)
	_, _, whole, exact = read(new(big.Int).Sub(owed, big.NewInt(1)))
	require.False(t, whole, "a coin short")
	require.False(t, exact)
	// the pool of a term above the last one read is not counted: the reading stops at the term of the next block plus two
	staking.AddToRewardPool(v.db, v.p, 450, big.NewInt(5)) // the term 4
	pools, rewards, _, _ = read(owed)
	require.Equal(t, big.NewInt(340), pools)
	require.Equal(t, big.NewInt(345), rewards, "the counter has it: the two disagree and the reserve is not exact")
	_, _, _, exact = read(owed)
	require.False(t, exact)
}
