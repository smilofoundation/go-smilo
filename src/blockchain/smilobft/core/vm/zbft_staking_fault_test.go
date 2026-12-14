package vm

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/params"
)

func faultCall(t *testing.T, z *params.ZBFTConfig, input []byte, value *uint256.Int) (db *state.StateDB, out []byte, left uint64, err error) {
	db, err = state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	cfg := &params.ChainConfig{ChainID: big.NewInt(1), ZBFT: z}
	evm := NewEVM(BlockContext{BlockNumber: big.NewInt(5), Random: nil}, TxContext{}, db, db, cfg, Config{})
	out, left, err = evm.runZBFTStaking(common.Address{9}, input, 5_000_000, value)
	return
}

// The operation 0x06 is for the chains which enforce the rules: without slash-rule-bps it reverts with its gas intact and writes nothing, the
// state is the one of a chain which never had it.
func TestStakingOpFaultIsOffWithoutTheRules(t *testing.T) {
	base := &params.ZBFTConfig{SeatSize: big.NewInt(1000), TermLength: 100, UnbondingPeriod: 300, EpochPeriod: 20}
	require.False(t, staking.ParamsOf(big.NewInt(1), base).FaultsOn())
	empty, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	want := empty.IntermediateRoot(true)

	for _, input := range [][]byte{{StakingOpFault}, append([]byte{StakingOpFault}, make([]byte, 40)...)} {
		db, out, left, err := faultCall(t, base, input, new(uint256.Int))
		require.Equal(t, ErrExecutionReverted, err)
		require.Equal(t, errStakingInput.Error(), string(out))
		require.Equal(t, uint64(5_000_000), left, "the gas is intact")
		require.Equal(t, want, db.IntermediateRoot(true), "nothing was written")
	}
}

// With the rules on, a report which is not a report reverts (and keeps the gas it did not use); coin with the call is refused.
func TestStakingOpFaultWithRulesOn(t *testing.T) {
	on := &params.ZBFTConfig{SeatSize: big.NewInt(1000), TermLength: 100, UnbondingPeriod: 300, EpochPeriod: 20, SlashRuleBps: 2000}
	require.True(t, staking.ParamsOf(big.NewInt(1), on).FaultsOn())
	_, out, left, err := faultCall(t, on, []byte{StakingOpFault, 1, 2, 3}, new(uint256.Int))
	require.Equal(t, ErrExecutionReverted, err)
	require.NotEmpty(t, out)
	require.Equal(t, uint64(5_000_000), left)
	_, out, _, err = faultCall(t, on, []byte{StakingOpFault}, uint256.NewInt(1))
	require.Equal(t, ErrExecutionReverted, err)
	require.Equal(t, errStakingNoValue.Error(), string(out))
}
