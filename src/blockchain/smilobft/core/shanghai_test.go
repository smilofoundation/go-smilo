package core

import (
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"errors"
	"math"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/trie"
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
		c.LondonBlock = new(big.Int) // the timestamp forks need London
	})
	apply := func(time int64, size int) error {
		statedb, err := state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
		require.NoError(t, err)
		statedb.SetBalance(from, uint256.MustFromBig(new(big.Int).Mul(big.NewInt(1000000), big.NewInt(params.Ether))), big.NewInt(0), tracing.BalanceChangeUnspecified)
		evm := vm.NewEVM(vm.BlockContext{
			CanTransfer: CanTransfer, Transfer: Transfer, GetHash: func(uint64) common.Hash { return common.Hash{} },
			Coinbase: coinbase, BlockNumber: big.NewInt(1000), Time: big.NewInt(time), GasLimit: math.MaxUint64,
			Difficulty: big.NewInt(1), BaseFee: big.NewInt(0),
		}, vm.TxContext{Origin: from, GasPrice: big.NewInt(0)}, statedb, statedb, config, vm.Config{})
		msg := newTestMessage(from, nil, 0, new(big.Int), 30_000_000, big.NewInt(0), big.NewInt(0), big.NewInt(0), make([]byte, size), nil, true)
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

// A block carries withdrawals if and only if its header has their hash, and the hash is the one of
// the list (EIP-4895).
func TestValidateBodyWithdrawals(t *testing.T) {
	_, blockchain, err := newCanonical(ethash.NewFaker(), 1, true)
	require.NoError(t, err)
	defer blockchain.Stop()

	parent := blockchain.CurrentBlock()
	header := func(hash *common.Hash) *types.Header {
		return &types.Header{
			ParentHash: parent.Hash(), Number: new(big.Int).Add(parent.Number, big.NewInt(1)), Difficulty: big.NewInt(1), BaseFee: big.NewInt(0),
			GasLimit: parent.GasLimit, Time: parent.Time + 1, UncleHash: types.EmptyUncleHash, TxHash: types.EmptyRootHash,
			WithdrawalsHash: hash,
		}
	}
	list := []*types.Withdrawal{{Index: 0, Validator: 1, Address: common.Address{1}, Amount: 5}}
	listHash := types.DeriveSha(types.Withdrawals(list), trie.NewStackTrie(nil))
	wrong := common.Hash{9}

	// not a Shanghai block: no list allowed
	block := types.NewBlockWithHeader(header(nil)).WithBody(types.Body{Withdrawals: []*types.Withdrawal{}})
	require.EqualError(t, blockchain.validator.ValidateBody(block), "withdrawals present in block body")
	// a Shanghai block without the list
	block = types.NewBlockWithHeader(header(&listHash))
	require.EqualError(t, blockchain.validator.ValidateBody(block), "missing withdrawals in block body")
	// a list which is not the one of the header
	block = types.NewBlockWithHeader(header(&wrong)).WithBody(types.Body{Withdrawals: list})
	err = blockchain.validator.ValidateBody(block)
	require.Error(t, err)
	require.Contains(t, err.Error(), "withdrawals root hash mismatch")
	// the list of the header: the withdrawals are not what is wrong
	block = types.NewBlockWithHeader(header(&listHash)).WithBody(types.Body{Withdrawals: list})
	if err := blockchain.validator.ValidateBody(block); err != nil {
		require.NotContains(t, err.Error(), "withdrawals")
	}
}
