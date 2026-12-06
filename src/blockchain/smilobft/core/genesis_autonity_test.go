package core

import (
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"math/big"
	"net"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

// tendermintGenesis is configured like a genesis.json of a real network: nothing
// raises the contract code size limit as the test chain configs do.
func tendermintGenesis(t *testing.T, validators ...*params.Validator) *Genesis {
	zero := big.NewInt(0)
	return &Genesis{
		Difficulty: big.NewInt(1),
		GasLimit:   0x20000000,
		Config: &params.ChainConfig{
			ChainID:        big.NewInt(2017),
			HomesteadBlock: zero, EIP150Block: zero, EIP155Block: zero, EIP158Block: zero,
			ByzantiumBlock: zero, ConstantinopleBlock: zero, PetersburgBlock: zero, IstanbulBlock: zero,
			IsSmilo: true, IsGas: true,
			Tendermint: &params.TendermintConfig{},
			AutonityContractConfig: &params.AutonityContractGenesis{
				MaxCommitteeSize: 21, EpochPeriod: 30, UnbondingPeriod: 60, BlockPeriod: 1,
				Validators: validators,
			},
		},
	}
}

func validator(t *testing.T) *params.Validator {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	url := enode.NewV4(&key.PublicKey, net.ParseIP("127.0.0.1"), 30303, 30303).URLv4()
	consensusKey, err := blst.RandKey()
	require.NoError(t, err)
	address := crypto.PubkeyToAddress(key.PublicKey)
	return &params.Validator{Enode: url, Treasury: address, OracleAddress: address, BondedStake: big.NewInt(100),
		ConsensusKey: consensusKey.PublicKey().Marshal()}
}

func TestGenesisDeploysAutonityContractWithDefaultCodeSize(t *testing.T) {
	genesis := tendermintGenesis(t, validator(t))
	require.NoError(t, genesis.Config.AutonityContractConfig.Prepare(params.AutonityVersionTendermint))
	require.NoError(t, genesis.SetBFT())

	db := rawdb.NewMemoryDatabase()
	block, err := genesis.Commit(db)
	require.NoError(t, err)

	statedb, err := state.New(block.Root(), state.NewDatabase(db), nil)
	require.NoError(t, err)
	size := len(statedb.GetCode(params.AutonityContractAddress))
	require.True(t, size > params.MaxCodeSize, "the contract fits in the default limit now: %d bytes", size)
}

// The whitelist of block 1 is the one written by the genesis. With a Tendermint chain of the
// delegated proof of stake contract the validators are the only members: an empty whitelist
// dropped every peer of a new chain right after its first block (the live two validator tests
// stalled).
func TestGenesisWhitelistHasTheValidators(t *testing.T) {
	first, second := validator(t), validator(t)
	genesis := tendermintGenesis(t, first, second)
	require.NoError(t, genesis.Config.AutonityContractConfig.Prepare(params.AutonityVersionTendermint))
	require.NoError(t, genesis.SetBFT())

	db := rawdb.NewMemoryDatabase()
	_, err := genesis.Commit(db)
	require.NoError(t, err)

	list := rawdb.ReadEnodeWhitelist(db, false).List
	require.Len(t, list, 2)
	want := map[enode.ID]bool{}
	for _, v := range []*params.Validator{first, second} {
		n, err := enode.ParseV4(v.Enode)
		require.NoError(t, err)
		want[n.ID()] = true
	}
	for _, n := range list {
		require.True(t, want[n.ID()], "unexpected enode %v", n)
	}
}

func TestGenesisRejectsAutonityValidatorWithoutEnode(t *testing.T) {
	noEnode := validator(t)
	noEnode.Enode = ""
	genesis := tendermintGenesis(t, validator(t), noEnode)
	err := genesis.Config.AutonityContractConfig.Prepare(params.AutonityVersionTendermint)
	require.Error(t, err)
	require.Contains(t, err.Error(), "enode must be specified")
}

func TestGenesisRequiresIstanbulForAutonity(t *testing.T) {
	genesis := tendermintGenesis(t, validator(t))
	genesis.Config.IstanbulBlock = nil

	_, err := genesis.Commit(rawdb.NewMemoryDatabase())
	require.Error(t, err)
	require.Contains(t, err.Error(), "istanbulBlock")
}

// The chain config of a Tendermint genesis is stored with the genesis block and read when the node starts: if it can not
// be read the node does not know its chain (it started as another one, and its genesis of 0.14.0 had a negative number
// which the config could not read back).
func TestChainConfigOfATendermintGenesisIsReadBack(t *testing.T) {
	genesis := tendermintGenesis(t, validator(t))
	require.NoError(t, genesis.Config.AutonityContractConfig.Prepare(params.AutonityVersionTendermint))
	require.NoError(t, genesis.SetBFT())

	db := rawdb.NewMemoryDatabase()
	block, err := genesis.Commit(db)
	require.NoError(t, err)

	stored := rawdb.ReadChainConfig(db, block.Hash())
	require.NotNil(t, stored, "the stored chain config does not parse")
	require.NotNil(t, stored.Tendermint)
	require.NotNil(t, stored.InflationContractConfig)
	require.Equal(t, 0, (*big.Int)(params.DefaultInflationControllerGenesis.InflationCurveConvexity).Cmp((*big.Int)(stored.InflationContractConfig.InflationCurveConvexity)))
}
