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
