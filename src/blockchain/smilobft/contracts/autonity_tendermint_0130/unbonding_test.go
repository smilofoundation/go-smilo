package autonity_tendermint_0130_test

import (
	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0130/bindings"
	"math"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	autonity "go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0130"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// deployedContracts is a chain of the four validators of the test config (10000 Newton each, as the genesis of the
// validators says), with the contracts of the
// genesis deployed.
type deployedContracts struct {
	t               *testing.T
	contracts       *autonity.ProtocolContracts
	contractABI     *abi.ABI
	statedb         *state.StateDB
	addresses       []common.Address
	unbondingPeriod int64
	epochPeriod     int64
	operator        common.Address
	provider        func(header *types.Header, origin common.Address, statedb vm.StateDB) *vm.EVM
}

func newDeployedContracts(t *testing.T) *deployedContracts {
	config := testConfig(t)
	genesis := config.AutonityContractConfig
	genesis.UnbondingPeriod = 60
	var addresses []common.Address
	for _, validator := range genesis.Validators {
		addresses = append(addresses, *validator.NodeAddress)
	}
	db, statedb, provider := deployGenesis(t, config, nil)
	contracts, err := autonity.NewProtocolContracts(config, db, provider, nil)
	require.NoError(t, err)

	return &deployedContracts{t: t, contracts: contracts, contractABI: contracts.ABI(), statedb: statedb, addresses: addresses,
		unbondingPeriod: int64(genesis.UnbondingPeriod), epochPeriod: int64(genesis.EpochPeriod), operator: genesis.Operator, provider: provider}
}

func (d *deployedContracts) header(number int64) *types.Header {
	return &types.Header{Number: big.NewInt(number), GasLimit: math.MaxUint64 / 2, Difficulty: big.NewInt(1)}
}

// call runs a function of the Autonity contract as an account, in a block, and fails the test if it reverts.
func (d *deployedContracts) call(number int64, from common.Address, method string, args ...interface{}) []byte {
	d.t.Helper()
	input, err := d.contractABI.Pack(method, args...)
	require.NoError(d.t, err)
	out, _, err := d.provider(d.header(number), from, d.statedb).Call(vm.AccountRef(from), params.AutonityContractAddress, input, math.MaxUint64/2, new(uint256.Int), false)
	require.NoError(d.t, err, method)
	return out
}

func (d *deployedContracts) newton(number int64, account common.Address) *big.Int {
	d.t.Helper()
	var balance *big.Int
	require.NoError(d.t, d.contractABI.Unpack(&balance, "balanceOf", d.call(number, account, "balanceOf", account)))
	return balance
}

func (d *deployedContracts) validator(number int64, address common.Address) bindings.IAutonityValidator {
	d.t.Helper()
	var v bindings.IAutonityValidator
	require.NoError(d.t, d.contractABI.Unpack(&v, "getValidator", d.call(number, address, "getValidator", address)))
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
	stake := new(big.Int).Set(params.TestAutonityContractConfig.Validators[0].BondedStake)
	stakeOf := func(number int64) bindings.IAutonityValidator { return d.validator(number, validator) }

	// the genesis finalizes its initialization: the validators are bonded, their account holds nothing
	_, _, _, err := contracts.FinalizeAndGetCommittee(header(1), statedb)
	require.NoError(t, err)
	require.Equal(t, 0, big.NewInt(0).Cmp(newton(1, validator)), "all the Newton of the validator is bonded")
	require.Equal(t, 0, stake.Cmp(stakeOf(1).BondedStake))

	call(2, validator, "unbond", validator, big.NewInt(40))
	released := int64(0)
	for number := int64(2); number < 2+3*unbondingPeriod; number++ {
		_, _, _, err := contracts.FinalizeAndGetCommittee(header(number), statedb)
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
	left := new(big.Int).Sub(stake, big.NewInt(40))
	require.Equal(t, 0, left.Cmp(v.BondedStake), "bonded stake %v", v.BondedStake)
	require.Equal(t, 0, left.Cmp(v.SelfBondedStake), "self bonded stake %v", v.SelfBondedStake)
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
	_, _, _, err := d.contracts.FinalizeAndGetCommittee(d.header(1), d.statedb)
	require.NoError(t, err)

	// the delegator has 40 Newton, minted by the operator, and bonds them to the validator which is active
	d.call(2, d.operator, "mint", delegator, big.NewInt(40))
	require.Equal(t, 0, big.NewInt(40).Cmp(d.newton(2, delegator)))
	d.call(2, delegator, "bond", validator, big.NewInt(40))
	require.Zero(t, d.newton(2, delegator).Sign(), "the Newton is held by the bonding request")

	// the treasury of the validator pauses it before the end of the epoch
	d.call(2, validator, "pauseValidator", validator)

	for number := int64(2); number < d.epochPeriod+2; number++ {
		_, _, _, err := d.contracts.FinalizeAndGetCommittee(d.header(number), d.statedb)
		require.NoError(t, err)
	}
	require.Equal(t, 0, big.NewInt(40).Cmp(d.newton(d.epochPeriod+2, delegator)), "the refused bonding gives the Newton back")
	require.Equal(t, 0, params.TestAutonityContractConfig.Validators[0].BondedStake.Cmp(d.validator(d.epochPeriod+2, validator).BondedStake), "the stake of the validator did not grow")
}
