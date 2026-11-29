package core

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_060"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// The gas spent by the EVM has to be charged on Tendermint chains and the fee goes
// to the Autonity Contract.
func TestStateTransitionTendermintChargesExecutionGas(t *testing.T) {
	config := *params.TestChainConfig
	config.Tendermint = &params.TendermintConfig{}
	config.Ethash = nil
	config.AutonityContractConfig = &params.AutonityContractGenesis{}

	var (
		sender     = common.HexToAddress("0x1111")
		contract   = common.HexToAddress("0x2222")
		balance    = new(big.Int).Exp(big.NewInt(2), big.NewInt(128), nil)
		gasPrice   = big.NewInt(1000)
		statedb, _ = state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()))
	)
	statedb.AddBalance(sender, balance, big.NewInt(0))
	// PUSH1 1 PUSH1 0 SSTORE STOP
	statedb.SetCode(contract, common.FromHex("0x600160005500"))

	msg := types.NewMessage(sender, &contract, 0, new(big.Int), 100000, gasPrice, nil, false)
	header := &types.Header{Number: big.NewInt(100), Time: 1, Difficulty: big.NewInt(1), GasLimit: 1000000}
	author := common.HexToAddress("0x3333")
	evm := vm.NewEVM(NewEVMContext(msg, header, nil, &author), statedb, statedb, &config, vm.Config{})

	_, gasUsed, failed, err := ApplyMessage(evm, msg, new(GasPool).AddGas(header.GasLimit))
	require.NoError(t, err)
	require.False(t, failed)
	require.Equal(t, common.BigToHash(big.NewInt(1)), statedb.GetState(contract, common.Hash{}))

	// 21000 intrinsic gas, plus at least the 20000 of a fresh SSTORE
	require.True(t, gasUsed > 41000, "execution gas was not charged: %d", gasUsed)
	fee := new(big.Int).Mul(new(big.Int).SetUint64(gasUsed), gasPrice)
	require.Equal(t, fee, statedb.GetBalance(autonity_tendermint_060.ContractAddress))
	require.Equal(t, new(big.Int).Sub(balance, fee), statedb.GetBalance(sender))
}
