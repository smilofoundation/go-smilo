package core

import (
	"math"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// The fee of a transaction of a ZBFT chain with rewards: a part (reward-share-bps) goes to the staking account and to the pool of the
// term of the block, the rest to the block producer, and the coin only moves (the two add up to what the sender lost). With the share
// at 0, or without terms, the producer gets all of it, as before.
func TestZBFTFeeShareGoesToThePoolOfTheTerm(t *testing.T) {
	from, to, coinbase := common.Address{1}, common.Address{2}, common.Address{3}
	const gasLimit, price = 100000, 1000000000
	const block = 1000 // term (1000-1)/100 = 9

	run := func(t *testing.T, shareBps uint64, terms bool, refunded, reverts bool) (producer, stake, pool, lost, cost *big.Int) {
		z := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 50, SeatSize: big.NewInt(1000), UnbondingPeriod: 10, RewardShareBps: shareBps}
		if terms {
			z.TermLength = 100
		}
		config := feeTestConfig(func(c *params.ChainConfig) { c.ZBFT, c.IsGasRefunded = z, refunded })
		statedb, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
		require.NoError(t, err)
		start := new(big.Int).Mul(big.NewInt(1000000), big.NewInt(params.Ether))
		statedb.SetBalance(from, uint256.MustFromBig(start), big.NewInt(0), tracing.BalanceChangeUnspecified)
		statedb.SetNonce(staking.Address, 1)
		if reverts {
			statedb.SetCode(to, []byte{0x60, 0x00, 0x60, 0x00, 0xfd}) // REVERT
		}
		bn := big.NewInt(block)
		evm := vm.NewEVM(vm.BlockContext{
			CanTransfer: CanTransfer, Transfer: Transfer, GetHash: func(uint64) common.Hash { return common.Hash{} },
			Coinbase: coinbase, BlockNumber: bn, Time: big.NewInt(1), GasLimit: math.MaxUint64, Difficulty: big.NewInt(1),
		}, vm.TxContext{Origin: from, GasPrice: big.NewInt(price)}, statedb, statedb, config, vm.Config{})
		msg := newTestMessage(from, &to, 0, new(big.Int), gasLimit, big.NewInt(price), big.NewInt(price), big.NewInt(price), nil, nil, true)
		result, err := ApplyMessage(evm, msg, new(GasPool).AddGas(10*gasLimit))
		require.NoError(t, err)
		require.Equal(t, reverts, result.Failed())
		cost = new(big.Int).Mul(new(big.Int).SetUint64(result.UsedGas), big.NewInt(price))
		p := ZBFTStakingParams(config)
		term := p.TermOf(block)
		return statedb.GetBalance(coinbase).ToBig(), statedb.GetBalance(staking.Address).ToBig(),
			staking.RewardPool(statedb, term), new(big.Int).Sub(start, statedb.GetBalance(from).ToBig()), cost
	}

	t.Run("a quarter of the fee goes to the pool of the term", func(t *testing.T) {
		producer, stake, pool, lost, cost := run(t, 2500, true, false, false)
		require.Equal(t, cost, lost)
		want := new(big.Int).Div(new(big.Int).Mul(cost, big.NewInt(2500)), big.NewInt(10000))
		require.Equal(t, want, pool)
		require.Equal(t, want, stake, "the coin of the pool is in the staking account")
		require.Equal(t, new(big.Int).Sub(cost, want), producer)
		require.Equal(t, cost, new(big.Int).Add(producer, stake), "nothing is minted or lost")
	})
	t.Run("a failing transaction pays the fee and the share too", func(t *testing.T) {
		producer, stake, pool, lost, cost := run(t, 2500, true, true, true)
		require.Equal(t, cost, lost)
		require.Equal(t, pool, stake)
		require.Equal(t, 1, pool.Sign())
		require.Equal(t, cost, new(big.Int).Add(producer, stake))
	})
	t.Run("share 0: the producer gets the whole fee", func(t *testing.T) {
		producer, stake, pool, lost, cost := run(t, 0, true, false, false)
		require.Equal(t, cost, producer)
		require.Equal(t, cost, lost)
		require.Zero(t, stake.Sign())
		require.Zero(t, pool.Sign())
	})
	t.Run("no terms: the producer gets the whole fee", func(t *testing.T) {
		producer, stake, pool, _, cost := run(t, 2500, false, false, false)
		require.Equal(t, cost, producer)
		require.Zero(t, stake.Sign())
		require.Zero(t, pool.Sign())
	})
	t.Run("gas refunded and the transaction succeeds: no fee, so no pool", func(t *testing.T) {
		producer, stake, pool, _, _ := run(t, 2500, true, true, false)
		require.Zero(t, producer.Sign())
		require.Zero(t, stake.Sign())
		require.Zero(t, pool.Sign())
	})
	t.Run("all of the fee", func(t *testing.T) {
		producer, stake, pool, _, cost := run(t, 10000, true, false, false)
		require.Zero(t, producer.Sign())
		require.Equal(t, cost, pool)
		require.Equal(t, cost, stake)
	})
}
