package autonity_tendermint_0101_test

import (
	"math"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/cmn/acdefault/generated"
	autonity "go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0101"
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
	operatorKey, err := crypto.GenerateKey()
	require.NoError(t, err)
	operator := crypto.PubkeyToAddress(operatorKey.PublicKey)

	const minBaseFee = 5000
	genesis := &params.AutonityContractGenesis{
		Operator:         operator,
		Treasury:         common.Address{0x77},
		MinBaseFee:       minBaseFee,
		EpochPeriod:      3,
		UnbondingPeriod:  60,
		BlockPeriod:      1,
		MaxCommitteeSize: 10,
		DelegationRate:   1000,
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
		genesis.Validators = append(genesis.Validators, &params.Validator{Enode: url, BondedStake: big.NewInt(100), Treasury: address})
	}
	require.NoError(t, genesis.Prepare(params.AutonityVersionTendermint))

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

	contract, err := autonity.NewAutonityContract(chain, operator, minBaseFee, genesis.ABI, chain)
	require.NoError(t, err)

	whitelist, err := contract.GetWhitelist(block(2), statedb)
	require.NoError(t, err)
	assert.Len(t, whitelist.StrList, len(enodes), "the enodes of the committee are the whitelist")

	price, err := contract.GetMinimumBaseFee(header(2), statedb)
	require.NoError(t, err)
	assert.EqualValues(t, minBaseFee, price)

	committee, receipt, err := contract.FinalizeAndGetCommittee(nil, nil, header(2), statedb)
	require.NoError(t, err)
	require.NotNil(t, receipt)
	assert.Len(t, committee, len(validators))

	stored, err := contract.GetCommittee(header(2), statedb)
	require.NoError(t, err)
	assert.Equal(t, committee, stored)

	assert.Contains(t, validators, contract.GetProposerFromAC(header(2), statedb, 2, 0))

	// An upgrade: the operator fills the buffer and completes it, the protocol reads the new contract out of
	// the old one at the end of the block (finalize), and the validators stay.
	upgradeBytecode := common.Hex2Bytes(generated.UpgradeTestBytecode)
	input, err := contractABI.Pack("upgradeContract", upgradeBytecode, generated.UpgradeTestAbi)
	require.NoError(t, err)
	_, _, err = chain.EVM(header(3), operator, statedb).Call(vm.AccountRef(operator), autonity.ContractAddress, input, math.MaxUint64/2, new(big.Int), false)
	require.NoError(t, err)
	input, err = contractABI.Pack("completeContractUpgrade")
	require.NoError(t, err)
	_, _, err = chain.EVM(header(3), operator, statedb).Call(vm.AccountRef(operator), autonity.ContractAddress, input, math.MaxUint64/2, new(big.Int), false)
	require.NoError(t, err)

	upgraded, _, err := contract.FinalizeAndGetCommittee(nil, nil, header(3), statedb)
	require.NoError(t, err)
	assert.Len(t, upgraded, len(validators))
	assert.Equal(t, generated.UpgradeTestAbi, string(chain.stored[autonity.ABISPEC]), "the contract was not upgraded")

	whitelist, err = contract.GetWhitelist(block(4), statedb)
	require.NoError(t, err)
	assert.Len(t, whitelist.StrList, len(enodes), "the upgrade lost the validators")
}
