package backend

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/tracing"
)

// The coin which the end of a block returns from the staking account (a stage B accusation which was not answered).
func TestApplyPayouts(t *testing.T) {
	db, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	db.AddBalance(staking.Address, uint256.NewInt(100), big.NewInt(0), tracing.BalanceChangeUnspecified)
	a, b, c := common.Address{0xa1}, common.Address{0xa2}, common.Address{0xa3}

	applyPayouts(db, big.NewInt(7), nil)
	require.Equal(t, uint64(100), db.GetBalance(staking.Address).Uint64())

	applyPayouts(db, big.NewInt(7), []staking.Payout{
		{To: a, Amount: big.NewInt(60)},
		{To: b, Amount: new(big.Int)},   // nothing to pay
		{To: c, Amount: big.NewInt(70)}, // the account holds 40: paid what it holds, the chain does not halt
		{To: a, Amount: big.NewInt(5)},  // nothing left
	})
	require.Equal(t, uint64(60), db.GetBalance(a).Uint64())
	require.Zero(t, db.GetBalance(b).Uint64())
	require.False(t, db.Exist(b), "a payout of nothing does not touch the account")
	require.Equal(t, uint64(40), db.GetBalance(c).Uint64())
	require.Zero(t, db.GetBalance(staking.Address).Uint64())

	// an amount of more than 256 bits is not paid
	db.AddBalance(staking.Address, uint256.NewInt(10), big.NewInt(0), tracing.BalanceChangeUnspecified)
	applyPayouts(db, big.NewInt(8), []staking.Payout{{To: b, Amount: new(big.Int).Lsh(big.NewInt(1), 300)}})
	require.Zero(t, db.GetBalance(b).Uint64())
	require.Equal(t, uint64(10), db.GetBalance(staking.Address).Uint64())
}
