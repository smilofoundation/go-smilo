package core

import (
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// The gas spent by the EVM has to be charged on chains with an Autonity Contract,
// and the fee goes to that contract.
func TestStateTransitionChargesExecutionGas(t *testing.T) {
	deployer := common.HexToAddress("0x4444")
	deployed := crypto.CreateAddress(deployer, 0)

	t.Run("tendermint", func(t *testing.T) {
		testChargesExecutionGas(t, params.AutonityContractAddress, func(config *params.ChainConfig) {
			config.Tendermint = &params.TendermintConfig{}
		})
	})
	t.Run("istanbul", func(t *testing.T) {
		testChargesExecutionGas(t, deployed, func(config *params.ChainConfig) {
			config.Istanbul = &params.IstanbulConfig{}
			config.AutonityContractConfig.Deployer = deployer
		})
	})
	t.Run("sportdao", func(t *testing.T) {
		testChargesExecutionGas(t, deployed, func(config *params.ChainConfig) {
			config.SportDAO = &params.SportDAOConfig{}
			config.AutonityContractConfig.Deployer = deployer
		})
	})
}

func testChargesExecutionGas(t *testing.T, feeCollector common.Address, engine func(*params.ChainConfig)) {
	config := *params.TestChainConfig
	config.Ethash = nil
	config.AutonityContractConfig = &params.AutonityContractGenesis{}
	engine(&config)

	var (
		sender     = common.HexToAddress("0x1111")
		contract   = common.HexToAddress("0x2222")
		balance    = new(big.Int).Exp(big.NewInt(2), big.NewInt(128), nil)
		gasPrice   = big.NewInt(1000)
		statedb, _ = state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
	)
	statedb.AddBalance(sender, uint256.MustFromBig(balance), big.NewInt(0), tracing.BalanceChangeUnspecified)
	// PUSH1 1 PUSH1 0 SSTORE STOP
	statedb.SetCode(contract, common.FromHex("0x600160005500"))

	msg := newTestMessage(sender, &contract, 0, new(big.Int), 100000, gasPrice, gasPrice, gasPrice, nil, nil, true)
	header := &types.Header{Number: big.NewInt(100), Time: 1, Difficulty: big.NewInt(1), GasLimit: 1000000}
	author := common.HexToAddress("0x3333")
	evm := vm.NewEVM(NewEVMBlockContext(header, nil, &author), NewEVMTxContext(msg), statedb, statedb, &config, vm.Config{})

	result, err := ApplyMessage(evm, msg, new(GasPool).AddGas(header.GasLimit))
	require.NoError(t, err)
	gasUsed, failed := result.UsedGas, result.Failed()
	require.False(t, failed)
	require.Equal(t, common.BigToHash(big.NewInt(1)), statedb.GetState(contract, common.Hash{}))

	// 21000 intrinsic gas, plus at least the 20000 of a fresh SSTORE
	require.True(t, gasUsed > 41000, "execution gas was not charged: %d", gasUsed)
	fee := new(big.Int).Mul(new(big.Int).SetUint64(gasUsed), gasPrice)
	require.Equal(t, fee, statedb.GetBalance(feeCollector).ToBig())
	require.Equal(t, new(big.Int).Sub(balance, fee), statedb.GetBalance(sender).ToBig())
}
