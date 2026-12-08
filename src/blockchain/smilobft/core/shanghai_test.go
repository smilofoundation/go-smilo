package core

import (
	"errors"
	"math"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// EIP-3860: a contract creation pays InitCodeWordGas for every word of its init code, from the
// Shanghai fork on, and only a creation does.
func TestIntrinsicGasInitCode(t *testing.T) {
	data := make([]byte, 65) // 3 words
	for i := range data {
		data[i] = 1
	}
	without, err := IntrinsicGas(data, nil, true, true, true, false)
	require.NoError(t, err)
	with, err := IntrinsicGas(data, nil, true, true, true, true)
	require.NoError(t, err)
	require.Equal(t, 3*params.InitCodeWordGas, with-without)

	// a call does not pay it
	call, err := IntrinsicGas(data, nil, false, true, true, true)
	require.NoError(t, err)
	callWithout, err := IntrinsicGas(data, nil, false, true, true, false)
	require.NoError(t, err)
	require.Equal(t, callWithout, call)
}

// EIP-3860: from the Shanghai fork on, a creation transaction with init code of more than
// params.MaxInitCodeSize bytes is invalid. Before it, it is not.
func TestShanghaiInitCodeLimit(t *testing.T) {
	from, coinbase := common.Address{1}, common.Address{3}
	const fork = 100
	forkTime := uint64(fork)
	config := feeTestConfig(func(c *params.ChainConfig) {
		c.Sport = &params.SportConfig{}
		c.ShanghaiTime = &forkTime
	})
	apply := func(time int64, size int) error {
		statedb, err := state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
		require.NoError(t, err)
		statedb.SetBalance(from, new(big.Int).Mul(big.NewInt(1000000), big.NewInt(params.Ether)), big.NewInt(0))
		evm := vm.NewEVM(vm.BlockContext{
			CanTransfer: CanTransfer, Transfer: Transfer, GetHash: func(uint64) common.Hash { return common.Hash{} },
			Coinbase: coinbase, BlockNumber: big.NewInt(1000), Time: big.NewInt(time), GasLimit: math.MaxUint64,
			Difficulty: big.NewInt(1),
		}, vm.TxContext{Origin: from, GasPrice: big.NewInt(0)}, statedb, statedb, config, vm.Config{})
		msg := types.NewMessage(from, nil, 0, new(big.Int), 30_000_000, big.NewInt(0), big.NewInt(0), big.NewInt(0), make([]byte, size), nil, true)
		_, err = ApplyMessage(evm, msg, new(GasPool).AddGas(30_000_000))
		return err
	}
	// at the limit: valid on both sides of the fork
	require.NoError(t, apply(fork-1, params.MaxInitCodeSize))
	require.NoError(t, apply(fork, params.MaxInitCodeSize))
	// above it: valid before the fork, invalid from it
	require.False(t, errors.Is(apply(fork-1, params.MaxInitCodeSize+1), ErrMaxInitCodeSizeExceeded))
	require.True(t, errors.Is(apply(fork, params.MaxInitCodeSize+1), ErrMaxInitCodeSizeExceeded))
}
