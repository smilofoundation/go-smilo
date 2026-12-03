package autonity_tendermint_070_test

import (
	"fmt"
	"math"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/metrics"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/cmn/acdefault"
	autonity "go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_070"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

type testChain struct {
	config *params.ChainConfig
	stored map[string][]byte
}

func (c *testChain) Config() *params.ChainConfig          { return c.config }
func (c *testChain) UpdateEnodeWhitelist(*types.Nodes)    {}
func (c *testChain) ReadEnodeWhitelist(bool) *types.Nodes { return nil }
func (c *testChain) PutKeyValue(key []byte, value []byte) error {
	c.stored[string(key)] = value
	return nil
}

func (c *testChain) EVM(header *types.Header, origin common.Address, statedb *state.StateDB) *vm.EVM {
	context := vm.BlockContext{
		CanTransfer: core.CanTransfer,
		Transfer:    core.Transfer,
		GetHash:     func(uint64) common.Hash { return common.Hash{} },
		BlockNumber: header.Number,
		Time:        new(big.Int).SetUint64(header.Time),
		GasLimit:    header.GasLimit,
		Difficulty:  header.Difficulty,
	}
	txContext := vm.TxContext{
		Origin:   origin,
		GasPrice: new(big.Int),
	}
	return vm.NewEVM(context, txContext, statedb, statedb, c.config, vm.Config{})
}

// Deploys the default contract and runs every call which the node makes on it,
// so that the Go bindings can't drift from the contract.
func TestDefaultContractBindings(t *testing.T) {
	enabled := metrics.Enabled
	metrics.Enabled = true
	defer func() { metrics.Enabled = enabled }()

	operatorKey, err := crypto.GenerateKey()
	require.NoError(t, err)
	operator := crypto.PubkeyToAddress(operatorKey.PublicKey)

	const minGasPrice = 5000
	genesis := &params.AutonityContractGenesis{
		Bytecode:    acdefault.Bytecode(),
		ABI:         acdefault.ABI(),
		Operator:    operator,
		MinGasPrice: minGasPrice,
	}
	var validators []common.Address
	var enodes []string
	for i := 0; i < 4; i++ {
		key, err := crypto.GenerateKey()
		require.NoError(t, err)
		address := crypto.PubkeyToAddress(key.PublicKey)
		url := enode.NewV4(&key.PublicKey, []byte{127, 0, 0, 1}, 30303+i, 30303+i).String()
		validators = append(validators, address)
		enodes = append(enodes, url)
		genesis.Users = append(genesis.Users, params.User{Address: &address, Enode: url, Type: params.UserValidator, Stake: 100})
	}

	chain := &testChain{
		config: &params.ChainConfig{
			ChainID:                big.NewInt(1),
			HomesteadBlock:         big.NewInt(0),
			EIP150Block:            big.NewInt(0),
			EIP155Block:            big.NewInt(0),
			EIP158Block:            big.NewInt(0),
			ByzantiumBlock:         big.NewInt(0),
			ConstantinopleBlock:    big.NewInt(0),
			PetersburgBlock:        big.NewInt(0),
			IstanbulBlock:          big.NewInt(0),
			Tendermint:             &params.TendermintConfig{},
			AutonityContractConfig: genesis,
		},
		stored: map[string][]byte{},
	}
	statedb, err := state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
	require.NoError(t, err)

	header := func(number int64) *types.Header {
		return &types.Header{Number: big.NewInt(number), GasLimit: math.MaxUint64 / 2, Difficulty: big.NewInt(1)}
	}
	block := func(number int64) *types.Block { return types.NewBlockWithHeader(header(number)) }

	contractABI, err := abi.JSON(strings.NewReader(genesis.ABI))
	require.NoError(t, err)
	require.NoError(t, autonity.DeployContract(&contractABI, genesis, chain.EVM(header(0), autonity.Deployer, statedb)))

	contract, err := autonity.NewAutonityContract(chain, operator, minGasPrice, genesis.ABI, chain)
	require.NoError(t, err)

	whitelist, err := contract.GetWhitelist(block(2), statedb)
	require.NoError(t, err)
	assert.Len(t, whitelist.StrList, len(enodes))

	price, err := contract.GetMinimumGasPrice(block(2), statedb)
	require.NoError(t, err)
	assert.EqualValues(t, minGasPrice, price)

	committee, receipt, err := contract.FinalizeAndGetCommittee(nil, nil, header(2), statedb)
	require.NoError(t, err)
	require.NotNil(t, receipt)
	assert.Len(t, committee, len(validators))

	stored, err := contract.GetCommittee(header(2), statedb)
	require.NoError(t, err)
	assert.Equal(t, committee, stored)

	assert.Contains(t, validators, contract.GetProposerFromAC(header(2), statedb, 2, 0))

	require.NoError(t, contract.MeasureMetricsOfNetworkEconomic(header(2), statedb))
	stakeMetric := fmt.Sprintf(autonity.UserMetricIDTemplate, validators[0].String(), autonity.RoleValidator, "stake")
	assert.NotNil(t, metrics.DefaultRegistry.Get(stakeMetric), "the economic metrics were not recorded")

	// An upgrade reads the state and the new contract out of the old one.
	input, err := contractABI.Pack("upgradeContract", genesis.Bytecode, genesis.ABI, "v0.0.1")
	require.NoError(t, err)
	_, _, err = chain.EVM(header(3), operator, statedb).Call(vm.AccountRef(operator), autonity.ContractAddress, input, math.MaxUint64/2, new(big.Int), false)
	require.NoError(t, err)

	upgraded, _, err := contract.FinalizeAndGetCommittee(nil, nil, header(3), statedb)
	require.NoError(t, err)
	assert.Len(t, upgraded, len(validators))
	assert.Equal(t, genesis.ABI, string(chain.stored[autonity.ABISPEC]), "the contract was not upgraded")

	whitelist, err = contract.GetWhitelist(block(4), statedb)
	require.NoError(t, err)
	assert.Len(t, whitelist.StrList, len(enodes), "the upgrade lost the users")
}

// Without the contract the metrics call must report an error, which the node logs.
func TestMetricsErrorWithoutContract(t *testing.T) {
	chain := &testChain{config: &params.ChainConfig{ChainID: big.NewInt(1)}, stored: map[string][]byte{}}
	statedb, err := state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
	require.NoError(t, err)

	contract, err := autonity.NewAutonityContract(chain, common.Address{1}, 0, acdefault.ABI(), chain)
	require.NoError(t, err)

	header := &types.Header{Number: big.NewInt(2), GasLimit: math.MaxUint64 / 2, Difficulty: big.NewInt(1)}
	assert.Error(t, contract.MeasureMetricsOfNetworkEconomic(header, statedb))
}
