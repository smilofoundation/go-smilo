package autonity_tendermint_0130_test

import (
	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"math"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	autonity "go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0130"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

// deployedContracts is a chain of four validators of 100 Newton each, with the contracts of the genesis deployed.
type deployedContracts struct {
	t               *testing.T
	contracts       *autonity.ProtocolContracts
	contractABI     *abi.ABI
	statedb         *state.StateDB
	addresses       []common.Address
	unbondingPeriod int64
	operator        common.Address
	provider        func(header *types.Header, origin common.Address, statedb vm.StateDB) *vm.EVM
}

func newDeployedContracts(t *testing.T) *deployedContracts {
	const unbondingPeriod = 60
	genesis := &params.AutonityContractGenesis{
		Operator: common.Address{0x66}, Treasury: common.Address{0x77},
		MinBaseFee: 5000, EpochPeriod: 3, UnbondingPeriod: unbondingPeriod, BlockPeriod: 1, MaxCommitteeSize: 10, DelegationRate: 1000,
	}
	var addresses []common.Address
	for i := 0; i < 4; i++ {
		key, err := crypto.GenerateKey()
		require.NoError(t, err)
		address := crypto.PubkeyToAddress(key.PublicKey)
		addresses = append(addresses, address)
		url := enode.NewV4(&key.PublicKey, []byte{127, 0, 0, 1}, 30303+i, 30303+i).String()
		consensusKey, err := blst.RandKey()
		require.NoError(t, err)
		genesis.Validators = append(genesis.Validators, &params.Validator{Enode: url, BondedStake: big.NewInt(100), Treasury: address, OracleAddress: address, ConsensusKey: consensusKey.PublicKey().Marshal()})
	}
	require.NoError(t, genesis.Prepare(params.AutonityVersionTendermint))
	config := &params.ChainConfig{
		ChainID: big.NewInt(1), HomesteadBlock: big.NewInt(0), EIP150Block: big.NewInt(0), EIP155Block: big.NewInt(0),
		EIP158Block: big.NewInt(0), ByzantiumBlock: big.NewInt(0), ConstantinopleBlock: big.NewInt(0),
		PetersburgBlock: big.NewInt(0), IstanbulBlock: big.NewInt(0), Tendermint: &params.TendermintConfig{},
		AutonityContractConfig: genesis, AccountabilityConfig: &params.TestAccountabilityConfig,
	}
	db := rawdb.NewMemoryDatabase()
	statedb, err := state.New(common.Hash{}, state.NewDatabase(db), nil)
	require.NoError(t, err)
	provider := evm(config)
	genesisContracts, err := autonity.NewGenesisEVMContract(func(statedb vm.StateDB) *vm.EVM {
		return provider(nil, params.DeployerAddress, statedb)
	}, statedb, db, config)
	require.NoError(t, err)
	require.NoError(t, autonity.DeployContracts(config, nil, genesisContracts))
	contracts, err := autonity.NewProtocolContracts(config, db, provider, nil)
	require.NoError(t, err)
	contractABI := contracts.ABI()

	return &deployedContracts{t: t, contracts: contracts, contractABI: contractABI, statedb: statedb, addresses: addresses,
		unbondingPeriod: unbondingPeriod, operator: genesis.Operator, provider: provider}
}

func (d *deployedContracts) header(number int64) *types.Header {
	return &types.Header{Number: big.NewInt(number), GasLimit: math.MaxUint64 / 2, Difficulty: big.NewInt(1)}
}

// call runs a function of the Autonity contract as an account, in a block, and fails the test if it reverts.
func (d *deployedContracts) call(number int64, from common.Address, method string, args ...interface{}) []byte {
	d.t.Helper()
	input, err := d.contractABI.Pack(method, args...)
	require.NoError(d.t, err)
	out, _, err := d.provider(d.header(number), from, d.statedb).Call(vm.AccountRef(from), params.AutonityContractAddress, input, math.MaxUint64/2, new(big.Int), false)
	require.NoError(d.t, err, method)
	return out
}

func (d *deployedContracts) newton(number int64, account common.Address) *big.Int {
	d.t.Helper()
	var balance *big.Int
	require.NoError(d.t, d.contractABI.Unpack(&balance, "balanceOf", d.call(number, account, "balanceOf", account)))
	return balance
}

func (d *deployedContracts) validator(number int64, address common.Address) autonity.AutonityValidator {
	d.t.Helper()
	v, err := d.contracts.Validator(d.statedb, d.header(number), address)
	require.NoError(d.t, err)
	return v
}

// A validator unbonds a part of its own stake: when the unbonding period is over, the Newton is back in its account and
// the stake of the validator is what is left (Autonity 0.12.1 fixed the unbonding of the stake of a validator itself,
// and of a delegator: before, what was unbonded was lost or counted twice).
func TestSelfUnbondingGivesTheStakeBack(t *testing.T) {
	d := newDeployedContracts(t)
	contracts, statedb, addresses, unbondingPeriod := d.contracts, d.statedb, d.addresses, d.unbondingPeriod
	header, call, newton := d.header, d.call, d.newton
	validator := addresses[0]
	stakeOf := func(number int64) autonity.AutonityValidator { return d.validator(number, validator) }

	// the genesis finalizes its initialization: the validators are bonded, their account holds nothing
	_, _, err := contracts.FinalizeAndGetCommittee(header(1), statedb)
	require.NoError(t, err)
	require.Equal(t, 0, big.NewInt(0).Cmp(newton(1, validator)), "all the Newton of the validator is bonded")
	require.Equal(t, 0, big.NewInt(100).Cmp(stakeOf(1).BondedStake))

	call(2, validator, "unbond", validator, big.NewInt(40))
	released := int64(0)
	for number := int64(2); number < 2+3*unbondingPeriod; number++ {
		_, _, err := contracts.FinalizeAndGetCommittee(header(number), statedb)
		require.NoError(t, err)
		if newton(number, validator).Sign() > 0 {
			released = number
			break
		}
	}
	require.NotZero(t, released, "the unbonded stake never came back")
	require.True(t, released >= 2+unbondingPeriod, "the stake came back at block %d, before the unbonding period", released)
	require.Equal(t, 0, big.NewInt(40).Cmp(newton(released, validator)), "the Newton of the account")
	v := stakeOf(released)
	require.Equal(t, 0, big.NewInt(60).Cmp(v.BondedStake), "bonded stake %v", v.BondedStake)
	require.Equal(t, 0, big.NewInt(60).Cmp(v.SelfBondedStake), "self bonded stake %v", v.SelfBondedStake)
	require.Zero(t, v.SelfUnbondingStake.Sign(), "nothing is left to unbond: %v", v.SelfUnbondingStake)
	require.Zero(t, v.SelfUnbondingStakeLocked.Sign(), "nothing is locked: %v", v.SelfUnbondingStakeLocked)
}

// Bonding is applied at the end of an epoch. A bonding which was asked while the validator was active is refused
// when the validator is not active any more when the epoch ends (it was paused here; a jailed or jailbound validator
// takes the same branch of the contract, Autonity 0.13.0 fixed what it did before): the stake of the validator stays
// what it was and the Newton goes back to the account which bonded it.
func TestBondingToAValidatorWhichIsNotActiveAnyMoreIsRefused(t *testing.T) {
	d := newDeployedContracts(t)
	validator, delegator := d.addresses[0], d.addresses[1]
	_, _, err := d.contracts.FinalizeAndGetCommittee(d.header(1), d.statedb)
	require.NoError(t, err)

	// the delegator has 40 Newton, minted by the operator, and bonds them to the validator which is active
	d.call(2, d.operator, "mint", delegator, big.NewInt(40))
	require.Equal(t, 0, big.NewInt(40).Cmp(d.newton(2, delegator)))
	d.call(2, delegator, "bond", validator, big.NewInt(40))
	require.Zero(t, d.newton(2, delegator).Sign(), "the Newton is held by the bonding request")

	// the treasury of the validator pauses it before the end of the epoch
	d.call(2, validator, "pauseValidator", validator)

	for number := int64(2); number < 10; number++ {
		_, _, err := d.contracts.FinalizeAndGetCommittee(d.header(number), d.statedb)
		require.NoError(t, err)
	}
	require.Equal(t, 0, big.NewInt(40).Cmp(d.newton(10, delegator)), "the refused bonding gives the Newton back")
	require.Equal(t, 0, big.NewInt(100).Cmp(d.validator(10, validator).BondedStake), "the stake of the validator did not grow")
}
