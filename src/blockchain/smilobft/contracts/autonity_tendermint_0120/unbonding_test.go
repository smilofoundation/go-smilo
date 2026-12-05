package autonity_tendermint_0120_test

import (
	"math"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	autonity "go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0120"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

// A validator unbonds a part of its own stake: when the unbonding period is over, the Newton is back in its account and
// the stake of the validator is what is left (Autonity 0.12.1 fixed the unbonding of the stake of a validator itself,
// and of a delegator: before, what was unbonded was lost or counted twice).
func TestSelfUnbondingGivesTheStakeBack(t *testing.T) {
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
		genesis.Validators = append(genesis.Validators, &params.Validator{Enode: url, BondedStake: big.NewInt(100), Treasury: address, OracleAddress: address})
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
	genesisContracts, err := autonity.NewGenesisEVMContract(func(statedb *state.StateDB) *vm.EVM {
		return provider(nil, autonity.DeployerAddress, statedb)
	}, statedb, db, config)
	require.NoError(t, err)
	require.NoError(t, autonity.DeployContracts(config, nil, genesisContracts))
	contracts, err := autonity.NewProtocolContracts(config, db, provider, nil)
	require.NoError(t, err)
	contractABI := contracts.ABI()

	header := func(number int64) *types.Header {
		return &types.Header{Number: big.NewInt(number), GasLimit: math.MaxUint64 / 2, Difficulty: big.NewInt(1)}
	}
	call := func(number int64, from common.Address, method string, args ...interface{}) []byte {
		input, err := contractABI.Pack(method, args...)
		require.NoError(t, err)
		out, _, err := provider(header(number), from, statedb).Call(vm.AccountRef(from), autonity.AutonityContractAddress, input, math.MaxUint64/2, new(big.Int), false)
		require.NoError(t, err, method)
		return out
	}
	newton := func(number int64, account common.Address) *big.Int {
		out := call(number, account, "balanceOf", account)
		var balance *big.Int
		require.NoError(t, contractABI.Unpack(&balance, "balanceOf", out))
		return balance
	}
	validator := addresses[0]
	stakeOf := func(number int64) autonity.AutonityValidator {
		v, err := contracts.Validator(statedb, header(number), validator)
		require.NoError(t, err)
		return v
	}

	// the genesis finalizes its initialization: the validators are bonded, their account holds nothing
	_, _, err = contracts.FinalizeAndGetCommittee(header(1), statedb)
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
