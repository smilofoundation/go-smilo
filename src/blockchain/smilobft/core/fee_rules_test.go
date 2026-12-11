package core

import (
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"math"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

func feeTestConfig(change func(*params.ChainConfig)) *params.ChainConfig {
	config := &params.ChainConfig{
		ChainID: big.NewInt(10), HomesteadBlock: big.NewInt(0), EIP150Block: big.NewInt(0), EIP155Block: big.NewInt(0),
		EIP158Block: big.NewInt(0), ByzantiumBlock: big.NewInt(0), ConstantinopleBlock: big.NewInt(0),
		PetersburgBlock: big.NewInt(0), IstanbulBlock: big.NewInt(0), IsSmilo: true, IsGas: true, IsGasRefunded: true,
	}
	change(config)
	return config
}

// What one transaction costs its sender, in coin and in SmiloPay, and who gets
// the coin, for every kind of chain. These are consensus rules: a change here
// means that old blocks don't replay.
func TestFeeRules(t *testing.T) {
	from, to, coinbase := common.Address{1}, common.Address{2}, common.Address{3}
	const gasLimit, price = 100000, 1000000000

	sport := feeTestConfig(func(c *params.ChainConfig) { c.Sport = &params.SportConfig{} })
	sportNoRefund := feeTestConfig(func(c *params.ChainConfig) { c.Sport, c.IsGasRefunded = &params.SportConfig{}, false })
	withContract := func(engine func(*params.ChainConfig)) *params.ChainConfig {
		return feeTestConfig(func(c *params.ChainConfig) {
			engine(c)
			c.AutonityContractConfig = &params.AutonityContractGenesis{Deployer: common.Address{9}}
		})
	}
	sportDAO := withContract(func(c *params.ChainConfig) { c.SportDAO = &params.SportDAOConfig{} })
	istanbul := withContract(func(c *params.ChainConfig) { c.Istanbul = &params.IstanbulConfig{} })
	tendermint := withContract(func(c *params.ChainConfig) { c.Tendermint = &params.TendermintConfig{} })
	derived, err := sportDAO.AutonityContractConfig.GetContractAddress()
	require.NoError(t, err)

	const nobody = "nobody"
	cases := []struct {
		name     string
		config   *params.ChainConfig
		reverts  bool
		paidTo   string // who receives the coin the sender loses
		contract common.Address
	}{
		{"Sport, gas refunded", sport, false, nobody, common.Address{}},
		{"Sport, gas refunded, failing", sport, true, "block producer", common.Address{}},
		{"Sport, gas not refunded", sportNoRefund, false, "block producer", common.Address{}},
		{"Sport, gas not refunded, failing", sportNoRefund, true, "block producer", common.Address{}},
		{"SportDAO with the contract", sportDAO, false, "contract", derived},
		{"Istanbul with the contract", istanbul, false, "contract", derived},
		{"Tendermint with the contract", tendermint, false, "contract", params.AutonityContractAddress},
		{"Tendermint with the contract, failing", tendermint, true, "contract", params.AutonityContractAddress},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			statedb, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
			require.NoError(t, err)
			start := new(big.Int).Mul(big.NewInt(1000000), big.NewInt(params.Ether))
			statedb.SetBalance(from, uint256.MustFromBig(start), big.NewInt(0), tracing.BalanceChangeUnspecified)
			if c.reverts {
				statedb.SetCode(to, []byte{0x60, 0x00, 0x60, 0x00, 0xfd}) // REVERT
			}
			block := big.NewInt(1000)
			payBefore := statedb.GetSmiloPay(from, block)

			evm := vm.NewEVM(vm.BlockContext{
				CanTransfer: CanTransfer, Transfer: Transfer, GetHash: func(uint64) common.Hash { return common.Hash{} },
				Coinbase: coinbase, BlockNumber: block, Time: big.NewInt(1), GasLimit: math.MaxUint64,
				Difficulty: big.NewInt(1),
			}, vm.TxContext{Origin: from, GasPrice: big.NewInt(price)}, statedb, statedb, c.config, vm.Config{})
			pool := new(GasPool).AddGas(10 * gasLimit)
			msg := newTestMessage(from, &to, 0, new(big.Int), gasLimit, big.NewInt(price), big.NewInt(price), big.NewInt(price), nil, nil, true)
			result, err := ApplyMessage(evm, msg, pool)
			require.NoError(t, err)
			used, failed := result.UsedGas, result.Failed()
			require.Equal(t, c.reverts, failed)
			require.True(t, used >= 21000 && used < gasLimit, "used %d", used)

			cost := new(big.Int).Mul(new(big.Int).SetUint64(used), big.NewInt(price))
			lost := new(big.Int).Sub(start, statedb.GetBalance(from).ToBig())
			spent := new(big.Int).Sub(payBefore, statedb.GetSmiloPay(from, block))

			// SmiloPay pays for the gas which was used, never for the whole limit
			assert.Equal(t, cost.String(), spent.String(), "SmiloPay spent")
			assert.Equal(t, uint64(10*gasLimit)-used, pool.Gas(), "block gas left")

			wantLost, wantProducer, wantContract := cost, new(big.Int), new(big.Int)
			switch c.paidTo {
			case nobody:
				wantLost = new(big.Int)
			case "block producer":
				wantProducer = cost
			case "contract":
				wantContract = cost
			}
			assert.Equal(t, wantLost.String(), lost.String(), "coin the sender lost")
			assert.Equal(t, wantProducer.String(), statedb.GetBalance(coinbase).String(), "coin of the block producer")
			if c.contract != (common.Address{}) {
				assert.Equal(t, wantContract.String(), statedb.GetBalance(c.contract).String(), "coin of the contract")
			}
		})
	}
}

// A private transaction with a gas price would leave its parties and the other
// nodes with different balances, so no block may carry one.
func TestPrivateTransactionWithGasPriceRefused(t *testing.T) {
	config := feeTestConfig(func(c *params.ChainConfig) { c.Sport = &params.SportConfig{} })
	apply := func(price int64) error {
		statedb, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
		require.NoError(t, err)
		tx := types.NewTransaction(0, common.Address{2}, new(big.Int), 100000, big.NewInt(price), make([]byte, 64))
		tx.SetPrivate()
		require.True(t, tx.IsPrivate())
		header := &types.Header{Number: big.NewInt(1), Difficulty: big.NewInt(1), GasLimit: 1000000}
		_, _, err = ApplyTransaction(config, nil, &common.Address{}, new(GasPool).AddGas(1000000), statedb, statedb, header, tx, new(uint64), vm.Config{})
		return err
	}
	assert.Equal(t, ErrInvalidGasPrice, apply(1))
	// without a price it gets on to the signature, which this one lacks
	assert.NotEqual(t, ErrInvalidGasPrice, apply(0))
}

// A chain without SmiloPay (params.ChainConfig.NoSmiloPay) is an Ethereum chain as far as gas goes: the sender pays
// in coin only, the block producer gets the coin, and an account with no SmiloPay can transact. The same transaction
// on a chain with SmiloPay is refused.
func TestFeeRulesWithoutSmiloPay(t *testing.T) {
	from, to, coinbase := common.Address{1}, common.Address{2}, common.Address{3}
	const gasLimit = 100000
	price := big.NewInt(1e13) // gas limit * price = 1e18: more than the SmiloPay of 1 coin at block 1000

	run := func(noSmiloPay bool) (*state.StateDB, *ExecutionResult, error) {
		config := feeTestConfig(func(c *params.ChainConfig) {
			c.IsSmilo, c.IsGas, c.IsGasRefunded, c.NoSmiloPay = false, false, false, noSmiloPay
		})
		statedb, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
		require.NoError(t, err)
		statedb.SetBalance(from, uint256.MustFromBig(big.NewInt(params.Ether*2)), big.NewInt(0), tracing.BalanceChangeUnspecified)
		block := big.NewInt(1000)
		evm := vm.NewEVM(vm.BlockContext{
			CanTransfer: CanTransfer, Transfer: Transfer, GetHash: func(uint64) common.Hash { return common.Hash{} },
			Coinbase: coinbase, BlockNumber: block, Time: big.NewInt(1), GasLimit: math.MaxUint64, Difficulty: big.NewInt(1),
		}, vm.TxContext{Origin: from, GasPrice: price}, statedb, statedb, config, vm.Config{})
		msg := newTestMessage(from, &to, 0, new(big.Int), gasLimit, price, price, price, nil, nil, true)
		result, err := ApplyMessage(evm, msg, new(GasPool).AddGas(10*gasLimit))
		return statedb, result, err
	}

	_, _, err := run(false)
	require.Error(t, err, "with SmiloPay the sender has too little of it")
	assert.Contains(t, err.Error(), ErrInsufficientSmiloPay.Error())

	statedb, result, err := run(true)
	require.NoError(t, err)
	require.False(t, result.Failed())
	cost := new(big.Int).Mul(new(big.Int).SetUint64(result.UsedGas), price)
	assert.Equal(t, cost.String(), statedb.GetBalance(coinbase).String(), "coin of the block producer")
	lost := new(big.Int).Sub(big.NewInt(params.Ether*2), statedb.GetBalance(from).ToBig())
	assert.Equal(t, cost.String(), lost.String(), "coin the sender lost")
	assert.Equal(t, "0", statedb.GetSmiloPay(to, big.NewInt(1000)).String())
}
