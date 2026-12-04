package core

import (
	"errors"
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

// go-ethereum 1.9.25 wraps the errors of the state transition with the account and
// the numbers (#21869), and callers match them with errors.Is. An account which has
// SmiloPay and no balance gets to the check of the balance: the error is
// ErrInsufficientFunds, and says whose balance it is and what was missing.
func TestInsufficientFundsErrorNamesTheAccount(t *testing.T) {
	var (
		sender     = common.HexToAddress("0x1111")
		gasPrice   = big.NewInt(1000)
		gasLimit   = uint64(21000)
		statedb, _ = state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
	)
	statedb.SetSmiloPay(sender, new(big.Int).Exp(big.NewInt(2), big.NewInt(128), nil))
	require.Equal(t, 0, statedb.GetBalance(sender).Sign())

	msg := types.NewMessage(sender, &common.Address{}, 0, new(big.Int), gasLimit, gasPrice, gasPrice, gasPrice, nil, nil, false)
	header := &types.Header{Number: big.NewInt(100), Time: 1, Difficulty: big.NewInt(1), GasLimit: 1000000}
	evm := vm.NewEVM(NewEVMBlockContext(header, nil, &common.Address{}), NewEVMTxContext(msg), statedb, statedb, params.TestChainConfig, vm.Config{})

	_, err := ApplyMessage(evm, msg, new(GasPool).AddGas(header.GasLimit))
	require.Error(t, err)
	require.True(t, errors.Is(err, ErrInsufficientFunds), "%v", err)
	require.NotEqual(t, ErrInsufficientFunds, err, "the error carries the account")
	require.Equal(t, "insufficient funds for gas * price + value: address 0x0000000000000000000000000000000000001111 have 0 want 21000000", err.Error())
}

// go-ethereum 1.10.6 (#23244) counts the value of the transaction in the check of the balance made
// before the gas is bought: the balance has to cover the gas at the price and the value together,
// which is what the deposit and the transfer take from it. An account which has the one but not
// the sum is refused with the same error, and one which has the sum is not.
func TestBalanceCoversGasAndValueTogether(t *testing.T) {
	var (
		sender   = common.HexToAddress("0x1111")
		gasPrice = big.NewInt(1000)
		gasLimit = uint64(21000)
		fee      = new(big.Int).Mul(gasPrice, new(big.Int).SetUint64(gasLimit)) // 21,000,000
		value    = big.NewInt(5000000)
		header   = &types.Header{Number: big.NewInt(100), Time: 1, Difficulty: big.NewInt(1), GasLimit: 1000000}
	)
	apply := func(balance *big.Int) error {
		statedb, _ := state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
		statedb.SetSmiloPay(sender, new(big.Int).Exp(big.NewInt(2), big.NewInt(128), nil))
		statedb.SetBalance(sender, balance, big.NewInt(0))
		msg := types.NewMessage(sender, &common.Address{2}, 0, value, gasLimit, gasPrice, gasPrice, gasPrice, nil, nil, false)
		evm := vm.NewEVM(NewEVMBlockContext(header, nil, &common.Address{}), NewEVMTxContext(msg), statedb, statedb, params.TestChainConfig, vm.Config{})
		_, err := ApplyMessage(evm, msg, new(GasPool).AddGas(header.GasLimit))
		return err
	}
	sum := new(big.Int).Add(fee, value)

	// enough for the gas and enough for the value, not for both
	err := apply(new(big.Int).Sub(sum, big.NewInt(1)))
	require.Error(t, err)
	require.True(t, errors.Is(err, ErrInsufficientFunds), "%v", err)
	require.Contains(t, err.Error(), "want 26000000")
	// exactly both
	require.NoError(t, apply(sum))
}

// go-ethereum 1.10.7 (#23303, EIP-3607): a transaction whose sender has code is refused. The check
// is for transactions, which are nonce checked: a call (eth_call and the like) may come from a
// contract, which go-ethereum 1.10.7 broke and 1.10.8 fixed.
func TestSenderWithCodeIsRefused(t *testing.T) {
	var (
		sender = common.HexToAddress("0x1111")
		header = &types.Header{Number: big.NewInt(100), Time: 1, Difficulty: big.NewInt(1), GasLimit: 1000000}
	)
	apply := func(checkNonce bool) error {
		statedb, _ := state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
		statedb.SetCode(sender, []byte{0xB0, 0xB0, 0xFA, 0xCE})
		msg := types.NewMessage(sender, &common.Address{2}, 0, new(big.Int), 21000, new(big.Int), new(big.Int), new(big.Int), nil, nil, checkNonce)
		evm := vm.NewEVM(NewEVMBlockContext(header, nil, &common.Address{}), NewEVMTxContext(msg), statedb, statedb, params.TestChainConfig, vm.Config{})
		_, err := ApplyMessage(evm, msg, new(GasPool).AddGas(header.GasLimit))
		return err
	}
	// a transaction
	err := apply(true)
	require.Error(t, err)
	require.True(t, errors.Is(err, ErrSenderNoEOA), "%v", err)
	require.Contains(t, err.Error(), "codehash:")
	// a call
	require.NotEqual(t, ErrSenderNoEOA, apply(false))
	if err := apply(false); err != nil {
		require.False(t, errors.Is(err, ErrSenderNoEOA), "%v", err)
	}
}
