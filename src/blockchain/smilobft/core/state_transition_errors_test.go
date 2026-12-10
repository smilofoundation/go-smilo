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
		statedb, _ = state.New(common.Hash{}, state.NewDatabaseForTesting())
	)
	statedb.SetSmiloPay(sender, new(big.Int).Exp(big.NewInt(2), big.NewInt(128), nil))
	require.Equal(t, 0, statedb.GetBalance(sender).Sign())

	msg := newTestMessage(sender, &common.Address{}, 0, new(big.Int), gasLimit, gasPrice, gasPrice, gasPrice, nil, nil, true)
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
		statedb, _ := state.New(common.Hash{}, state.NewDatabaseForTesting())
		statedb.SetSmiloPay(sender, new(big.Int).Exp(big.NewInt(2), big.NewInt(128), nil))
		statedb.SetBalance(sender, uint256.MustFromBig(balance), big.NewInt(0), tracing.BalanceChangeUnspecified)
		msg := newTestMessage(sender, &common.Address{2}, 0, value, gasLimit, gasPrice, gasPrice, gasPrice, nil, nil, true)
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
	apply := func(isFake bool) error {
		statedb, _ := state.New(common.Hash{}, state.NewDatabaseForTesting())
		statedb.SetCode(sender, []byte{0xB0, 0xB0, 0xFA, 0xCE})
		msg := newTestMessage(sender, &common.Address{2}, 0, new(big.Int), 21000, new(big.Int), new(big.Int), new(big.Int), nil, nil, isFake)
		evm := vm.NewEVM(NewEVMBlockContext(header, nil, &common.Address{}), NewEVMTxContext(msg), statedb, statedb, params.TestChainConfig, vm.Config{})
		_, err := ApplyMessage(evm, msg, new(GasPool).AddGas(header.GasLimit))
		return err
	}
	// a transaction
	err := apply(false)
	require.Error(t, err)
	require.True(t, errors.Is(err, ErrSenderNoEOA), "%v", err)
	require.Contains(t, err.Error(), "codehash:")
	// a call (fake)
	require.NotEqual(t, ErrSenderNoEOA, apply(true))
	if err := apply(true); err != nil {
		require.False(t, errors.Is(err, ErrSenderNoEOA), "%v", err)
	}
}

// EIP-2681 (go-ethereum 1.10.13, #23853): the nonce of an account is at most 2^64-1, and a transaction
// from an account which has it is refused (the nonce cannot be incremented), while the one before it
// goes through. A CREATE from such an account fails with ErrNonceUintOverflow and not with a wrap to 0.
func TestNonceMaxIsRefused(t *testing.T) {
	var (
		sender   = common.HexToAddress("0x1111")
		gasPrice = big.NewInt(1000)
		header   = &types.Header{Number: big.NewInt(100), Time: 1, Difficulty: big.NewInt(1), GasLimit: 1000000}
	)
	apply := func(nonce uint64) error {
		statedb, _ := state.New(common.Hash{}, state.NewDatabaseForTesting())
		statedb.SetSmiloPay(sender, new(big.Int).Exp(big.NewInt(2), big.NewInt(128), nil))
		statedb.SetBalance(sender, uint256.NewInt(uint64(1e9)), big.NewInt(0), tracing.BalanceChangeUnspecified)
		statedb.SetNonce(sender, nonce)
		msg := newTestMessage(sender, &common.Address{2}, nonce, new(big.Int), 21000, gasPrice, gasPrice, gasPrice, nil, nil, false)
		evm := vm.NewEVM(NewEVMBlockContext(header, nil, &common.Address{}), NewEVMTxContext(msg), statedb, statedb, params.TestChainConfig, vm.Config{})
		_, err := ApplyMessage(evm, msg, new(GasPool).AddGas(header.GasLimit))
		return err
	}
	err := apply(math.MaxUint64)
	require.Error(t, err)
	require.True(t, errors.Is(err, ErrNonceMax), "%v", err)
	require.Contains(t, err.Error(), "nonce has max value")
	require.NoError(t, apply(math.MaxUint64-1))
}

func TestCreateFromNonceMaxOverflows(t *testing.T) {
	var (
		sender = common.HexToAddress("0x1111")
		header = &types.Header{Number: big.NewInt(100), Time: 1, Difficulty: big.NewInt(1), GasLimit: 1000000}
	)
	statedb, _ := state.New(common.Hash{}, state.NewDatabaseForTesting())
	statedb.SetNonce(sender, math.MaxUint64)
	evm := vm.NewEVM(NewEVMBlockContext(header, nil, &common.Address{}), vm.TxContext{Origin: sender}, statedb, statedb, params.TestChainConfig, vm.Config{})
	_, _, _, err := evm.Create(sender, []byte{0x00}, 100000, new(uint256.Int), false)
	require.Equal(t, vm.ErrNonceUintOverflow, err)
	require.Equal(t, uint64(math.MaxUint64), statedb.GetNonce(sender), "the nonce did not wrap")
}

// go-ethereum 1.17.9: a message with a blob fee cap is refused before Cancun, with the error of the blob hashes
// check (eth_simulateV1 and debug_traceCall can carry a lone cap).
func TestBlobFeeCapRefusedBeforeCancun(t *testing.T) {
	var (
		sender = common.HexToAddress("0x1111")
		header = &types.Header{Number: big.NewInt(100), Time: 1, Difficulty: big.NewInt(1), GasLimit: 1000000}
	)
	statedb, _ := state.New(common.Hash{}, state.NewDatabaseForTesting())
	msg := newTestMessage(sender, &common.Address{2}, 0, new(big.Int), 21000, new(big.Int), new(big.Int), new(big.Int), nil, nil, true)
	msg.BlobGasFeeCap = big.NewInt(1)
	evm := vm.NewEVM(NewEVMBlockContext(header, nil, &common.Address{}), NewEVMTxContext(msg), statedb, statedb, params.TestChainConfig, vm.Config{})
	_, err := ApplyMessage(evm, msg, new(GasPool).AddGas(header.GasLimit))
	require.Error(t, err)
	require.True(t, errors.Is(err, ErrTxTypeNotSupported), "%v", err)
}
