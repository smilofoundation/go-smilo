package autonity_tendermint_0130_test

import (
	"go-smilo/src/blockchain/smilobft/triedb"
	"math"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	autonity "go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0130"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/params/generated"
)

// evm gives the protocol contracts an EVM for a header, as the node does.
func evm(config *params.ChainConfig) autonity.EVMProvider {
	return func(header *types.Header, origin common.Address, statedb vm.StateDB) *vm.EVM {
		if header == nil { // the genesis
			header = &types.Header{Number: new(big.Int), GasLimit: math.MaxUint64 / 2, Difficulty: big.NewInt(1)}
		}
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
		return vm.NewEVM(context, txContext, statedb, statedb, config, vm.Config{})
	}
}

// testConfig is the chain config of the tests: the test chain of params (four validators of the test keys) with a
// random operator, a Tendermint chain (the protocol contracts are larger than what EIP-170 allows elsewhere).
func testConfig(t *testing.T) *params.ChainConfig {
	operatorKey, err := crypto.GenerateKey()
	require.NoError(t, err)
	config := *params.TestTendermintChainConfig
	genesis := *params.TestTendermintChainConfig.AutonityContractConfig
	genesis.Operator = crypto.PubkeyToAddress(operatorKey.PublicKey)
	config.AutonityContractConfig = &genesis
	config.Tendermint = &params.TendermintConfig{}
	config.HomesteadBlock, config.EIP150Block, config.EIP155Block, config.EIP158Block = big.NewInt(0), big.NewInt(0), big.NewInt(0), big.NewInt(0)
	config.ByzantiumBlock, config.ConstantinopleBlock, config.PetersburgBlock, config.IstanbulBlock = big.NewInt(0), big.NewInt(0), big.NewInt(0), big.NewInt(0)
	return &config
}

// genesisBonds gives every validator of the config its stake in Newton, bonded to itself.
func genesisBonds(config *params.ChainConfig, stake int64) autonity.GenesisBonds {
	var bonds autonity.GenesisBonds
	for _, validator := range config.AutonityContractConfig.Validators {
		bonds = append(bonds, autonity.GenesisBond{
			Staker:        *validator.NodeAddress,
			NewtonBalance: big.NewInt(stake),
			Bonds:         []autonity.Delegation{{Validator: *validator.NodeAddress, Amount: big.NewInt(stake)}},
		})
	}
	return bonds
}

// deployGenesis runs the genesis sequence of the config on a new state: the ten protocol contracts are deployed, the
// stake of the validators is minted and bonded.
func deployGenesis(t *testing.T, config *params.ChainConfig, bonds autonity.GenesisBonds) (ethdb.Database, *state.StateDB, autonity.EVMProvider) {
	db := rawdb.NewMemoryDatabase()
	statedb, err := state.New(common.Hash{}, state.NewDatabase(triedb.NewDatabase(db, nil), nil))
	require.NoError(t, err)
	provider := evm(config)
	require.NoError(t, autonity.ExecuteGenesisSequence(config, bonds, provider(nil, params.DeployerAddress, statedb)))
	return db, statedb, provider
}

// Deploys the contracts of the genesis (the ten protocol contracts of Autonity 1.1.1) and runs every call which the
// node makes on the Autonity contract, so that the Go bindings can't drift from the contract.
func TestDefaultContractBindings(t *testing.T) {
	config := testConfig(t)
	genesis := config.AutonityContractConfig
	operator := genesis.Operator
	var validators, oracleAddresses []common.Address
	for _, validator := range genesis.Validators {
		validators = append(validators, *validator.NodeAddress)
		oracleAddresses = append(oracleAddresses, validator.OracleAddress)
	}

	db, statedb, provider := deployGenesis(t, config, genesisBonds(config, 100))
	header := func(number int64) *types.Header {
		return &types.Header{Number: big.NewInt(number), GasLimit: math.MaxUint64 / 2, Difficulty: big.NewInt(1)}
	}

	contracts, err := autonity.NewProtocolContracts(config, db, provider, nil)
	require.NoError(t, err)
	contractABI := contracts.ABI()

	// every protocol contract is deployed at its address (a missing deployment fails here)
	deployed := map[string]common.Address{
		"autonity": params.AutonityContractAddress, "accountability": params.AccountabilityContractAddress,
		"oracle": params.OracleContractAddress, "acu": params.ACUContractAddress,
		"supply control": params.SupplyControlContractAddress, "stabilization": params.StabilizationContractAddress,
		"upgrade manager": params.UpgradeManagerContractAddress, "inflation controller": params.InflationControllerContractAddress,
		"omission accountability": params.OmissionAccountabilityContractAddress, "auctioneer": params.AuctioneerContractAddress,
	}
	require.Len(t, deployed, len(params.ProtocolContracts), "the test lists every protocol contract")
	for name, address := range deployed {
		assert.NotEmpty(t, statedb.GetCode(address), "the %s contract is deployed at genesis", name)
	}

	// the voters of the oracle are the oracle addresses of the validators and nothing else: upstream's list started
	// with as many zero addresses as there are validators
	votersInput, err := generated.OracleAbi.Pack("getVoters")
	require.NoError(t, err)
	votersOutput, _, err := provider(header(1), operator, statedb).Call(vm.AccountRef(operator), params.OracleContractAddress, votersInput, math.MaxUint64/2, new(uint256.Int), false)
	require.NoError(t, err)
	var voters []common.Address
	require.NoError(t, generated.OracleAbi.Unpack(&voters, "getVoters", votersOutput))
	assert.ElementsMatch(t, oracleAddresses, voters, "the voters of the oracle")

	whitelist, err := contracts.ValidatorEnodes(statedb, header(2))
	require.NoError(t, err)
	assert.Len(t, whitelist.StrList, len(validators), "the enodes of the validators are the whitelist")

	clientConfig, err := contracts.CallGetClientConfig(statedb, header(2))
	require.NoError(t, err)
	assert.EqualValues(t, genesis.MinBaseFee, clientConfig.Eip1559.MinBaseFee.Uint64())
	assert.EqualValues(t, genesis.EpochPeriod, clientConfig.EpochPeriod.Uint64())

	_, epoch, _, err := contracts.FinalizeAndGetCommittee(header(2), statedb)
	require.NoError(t, err)
	require.Nil(t, epoch, "block 2 does not end an epoch")
	epochInfo, err := contracts.CallEpochByHeight(statedb, header(2), big.NewInt(3))
	require.NoError(t, err)
	assert.Equal(t, len(validators), epochInfo.Committee.Len())
	for _, member := range epochInfo.Committee.Members {
		assert.Contains(t, validators, member.Address)
		assert.NotNil(t, member.ConsensusKey)
	}
	assert.Contains(t, validators, contracts.Proposer(epochInfo.Committee, statedb, 3, 0))

	// An upgrade: the operator fills the buffer and completes it, the protocol reads the new contract out of
	// the old one at the end of the block (finalize), and the validators stay.
	input, err := contractABI.Pack("upgradeContract", generated.AutonityUpgradeTestBytecode, generated.AutonityUpgradeTestAbiJSON)
	require.NoError(t, err)
	_, _, err = provider(header(3), operator, statedb).Call(vm.AccountRef(operator), params.AutonityContractAddress, input, math.MaxUint64/2, new(uint256.Int), false)
	require.NoError(t, err)
	input, err = contractABI.Pack("completeContractUpgrade")
	require.NoError(t, err)
	_, _, err = provider(header(3), operator, statedb).Call(vm.AccountRef(operator), params.AutonityContractAddress, input, math.MaxUint64/2, new(uint256.Int), false)
	require.NoError(t, err)

	_, _, _, err = contracts.FinalizeAndGetCommittee(header(3), statedb)
	require.NoError(t, err)
	stored, err := rawdb.GetKeyValue(db, autonity.AbiKey)
	require.NoError(t, err)
	assert.Equal(t, generated.AutonityUpgradeTestAbiJSON, string(stored), "the contract was not upgraded")

	whitelist, err = contracts.ValidatorEnodes(statedb, header(4))
	require.NoError(t, err)
	assert.Len(t, whitelist.StrList, len(validators), "the upgrade lost the validators")
}
