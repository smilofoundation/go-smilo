package autonity_tendermint_0130_test

import (
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"math"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	autonity "go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0130"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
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

// Deploys the contracts of the genesis (Autonity, Accountability, Oracle and the ASM ones) and runs every
// call which the node makes on the Autonity contract, so that the Go bindings can't drift from the contract.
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
	var validators, oracleAddresses []common.Address
	var enodes []string
	for i := 0; i < 4; i++ {
		key, err := crypto.GenerateKey()
		require.NoError(t, err)
		address := crypto.PubkeyToAddress(key.PublicKey)
		oracleKey, err := crypto.GenerateKey()
		require.NoError(t, err)
		oracleAddress := crypto.PubkeyToAddress(oracleKey.PublicKey)
		oracleAddresses = append(oracleAddresses, oracleAddress)
		url := enode.NewV4(&key.PublicKey, []byte{127, 0, 0, 1}, 30303+i, 30303+i).String()
		consensusKey, err := blst.RandKey()
		require.NoError(t, err)
		validators = append(validators, address)
		enodes = append(enodes, url)
		genesis.Validators = append(genesis.Validators, &params.Validator{Enode: url, BondedStake: big.NewInt(100), Treasury: address, OracleAddress: oracleAddress, ConsensusKey: consensusKey.PublicKey().Marshal()})
	}
	require.NoError(t, genesis.Prepare(params.AutonityVersionTendermint))

	config := &params.ChainConfig{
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
		AccountabilityConfig:   &params.TestAccountabilityConfig,
	}
	db := rawdb.NewMemoryDatabase()
	statedb, err := state.New(common.Hash{}, state.NewDatabase(db), nil)
	require.NoError(t, err)

	header := func(number int64) *types.Header {
		return &types.Header{Number: big.NewInt(number), GasLimit: math.MaxUint64 / 2, Difficulty: big.NewInt(1)}
	}
	block := func(number int64) *types.Block { return types.NewBlockWithHeader(header(number)) }

	provider := evm(config)
	genesisContracts, err := autonity.NewGenesisEVMContract(func(statedb vm.StateDB) *vm.EVM {
		return provider(nil, params.DeployerAddress, statedb)
	}, statedb, db, config)
	require.NoError(t, err)
	require.NoError(t, autonity.DeployContracts(config, nil, genesisContracts))

	contracts, err := autonity.NewProtocolContracts(config, db, provider, nil)
	require.NoError(t, err)
	contractABI := contracts.ABI()

	for name, address := range map[string]common.Address{
		"autonity": params.AutonityContractAddress, "accountability": params.AccountabilityContractAddress,
		"oracle": params.OracleContractAddress, "acu": params.ACUContractAddress,
		"supply control": params.SupplyControlContractAddress, "stabilization": params.StabilizationContractAddress,
		// 0.14.0: the inflation controller and the two vesting contracts (the upgrade manager came with 0.13.0)
		"upgrade manager": params.UpgradeManagerContractAddress, "inflation controller": params.InflationControllerContractAddress,
		"stakable vesting": params.StakableVestingContractAddress, "non stakable vesting": params.NonStakableVestingContractAddress,
	} {
		assert.NotEmpty(t, statedb.GetCode(address), "the %s contract is deployed at genesis", name)
	}

	// the voters of the oracle are the oracle addresses of the validators and nothing else: upstream's list started
	// with as many zero addresses as there are validators
	votersInput, err := generated.OracleAbi.Pack("getVoters")
	require.NoError(t, err)
	votersOutput, _, err := provider(header(1), operator, statedb).Call(vm.AccountRef(operator), params.OracleContractAddress, votersInput, math.MaxUint64/2, new(big.Int), false)
	require.NoError(t, err)
	var voters []common.Address
	require.NoError(t, generated.OracleAbi.Unpack(&voters, "getVoters", votersOutput))
	assert.ElementsMatch(t, oracleAddresses, voters, "the voters of the oracle")

	whitelist, err := contracts.ValidatorEnodes(statedb, header(2))
	require.NoError(t, err)
	assert.Len(t, whitelist.StrList, len(enodes), "the enodes of the validators are the whitelist")

	price, err := contracts.MinimumBaseFee(header(2), statedb)
	require.NoError(t, err)
	assert.EqualValues(t, minBaseFee, price)

	committee, receipt, err := contracts.FinalizeAndGetCommittee(header(2), statedb)
	require.NoError(t, err)
	require.NotNil(t, receipt)
	assert.Len(t, committee, len(validators))

	h := header(2)
	h.Committee = committee
	assert.Contains(t, validators, contracts.Proposer(h, statedb, 3, 0))

	// An upgrade: the operator fills the buffer and completes it, the protocol reads the new contract out of
	// the old one at the end of the block (finalize), and the validators stay.
	input, err := contractABI.Pack("upgradeContract", generated.AutonityUpgradeTestBytecode, generated.AutonityUpgradeTestAbiJSON)
	require.NoError(t, err)
	_, _, err = provider(header(3), operator, statedb).Call(vm.AccountRef(operator), params.AutonityContractAddress, input, math.MaxUint64/2, new(big.Int), false)
	require.NoError(t, err)
	input, err = contractABI.Pack("completeContractUpgrade")
	require.NoError(t, err)
	_, _, err = provider(header(3), operator, statedb).Call(vm.AccountRef(operator), params.AutonityContractAddress, input, math.MaxUint64/2, new(big.Int), false)
	require.NoError(t, err)

	upgraded, _, err := contracts.FinalizeAndGetCommittee(header(3), statedb)
	require.NoError(t, err)
	assert.Len(t, upgraded, len(validators))
	stored, err := rawdb.GetKeyValue(db, autonity.AutonityABIKey)
	require.NoError(t, err)
	assert.Equal(t, generated.AutonityUpgradeTestAbiJSON, string(stored), "the contract was not upgraded")

	whitelist, err = contracts.ValidatorEnodes(statedb, header(4))
	require.NoError(t, err)
	assert.Len(t, whitelist.StrList, len(enodes), "the upgrade lost the validators")
	_ = block
}
