package core

import (
	"github.com/ethereum/go-ethereum/common/math"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/triedb"
	"math/big"
	"net"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethdb"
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
	block, err := genesis.Commit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	require.NoError(t, err)

	statedb, err := state.New(block.Root(), state.NewDatabase(triedb.NewDatabase(db, nil), nil))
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
	_, err := genesis.Commit(db, triedb.NewDatabase(db, triedb.HashDefaults))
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

	_, err := genesis.Commit(rawdb.NewMemoryDatabase(), triedb.NewDatabase(rawdb.NewMemoryDatabase(), nil))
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
	block, err := genesis.Commit(db, triedb.NewDatabase(db, nil))
	require.NoError(t, err)

	stored := rawdb.ReadChainConfig(db, block.Hash())
	require.NotNil(t, stored, "the stored chain config does not parse")
	require.NotNil(t, stored.Tendermint)
	require.NotNil(t, stored.InflationContractConfig)
	require.Equal(t, 0, (*big.Int)(params.DefaultInflationControllerGenesis.InflationCurveConvexity).Cmp((*big.Int)(stored.InflationContractConfig.InflationCurveConvexity)))
}

// The genesis sequence compares what the contract minted and bonded with `tokenMint` and `tokenBond` when the genesis
// gives them (Autonity 1.1.1), and with nothing when it does not: a genesis of an earlier release has neither.
func TestGenesisChecksTheTokenAllocationWhenItIsGiven(t *testing.T) {
	commit := func(mint, bond *big.Int) error {
		genesis := tendermintGenesis(t, validator(t))
		config := genesis.Config.AutonityContractConfig
		if mint != nil {
			config.TokenMint = (*math.HexOrDecimal256)(mint)
		}
		if bond != nil {
			config.TokenBond = (*math.HexOrDecimal256)(bond)
		}
		require.NoError(t, config.Prepare(params.AutonityVersionTendermint))
		require.NoError(t, genesis.SetBFT())
		_, err := genesis.Commit(rawdb.NewMemoryDatabase(), triedb.NewDatabase(rawdb.NewMemoryDatabase(), nil))
		return err
	}
	require.NoError(t, commit(nil, nil), "nothing is checked when the genesis gives nothing")
	require.NoError(t, commit(big.NewInt(100), big.NewInt(100)), "the amounts of the validator")
	require.Error(t, commit(big.NewInt(99), nil), "a wrong amount minted")
	require.Error(t, commit(nil, big.NewInt(101)), "a wrong amount bonded")
	require.Error(t, commit(big.NewInt(0), big.NewInt(0)), "zero is a value which is checked")
}

// A rewind to the genesis block can find its state gone: the node recommits it from the genesis allocation which it
// stored (go-ethereum 1.10.17). The state of a Tendermint chain holds the contracts which the genesis deploys, and the
// allocation does not: the state has to be built again from the header, the chain config and the allocation, and it has to
// be the state of the stored block.
func TestCommitGenesisStateBuildsTheGenesisStateAgain(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	holder := crypto.PubkeyToAddress(key.PublicKey)

	tendermint := tendermintGenesis(t, validator(t))
	tendermint.Alloc = GenesisAlloc{holder: {Balance: big.NewInt(1_000)}}
	require.NoError(t, tendermint.Config.AutonityContractConfig.Prepare(params.AutonityVersionTendermint))
	require.NoError(t, tendermint.SetBFT())

	plain := &Genesis{
		Config:     params.TestChainConfig,
		Difficulty: big.NewInt(1),
		GasLimit:   params.GenesisGasLimit,
		Alloc: GenesisAlloc{
			holder:                           {Balance: big.NewInt(1_000)},
			common.HexToAddress("0x2222222"): {Balance: big.NewInt(2_000)},
		},
	}

	// what is left of a database when a rewind removed the state: the header, the chain config and the allocation
	remains := func(genesis *Genesis) (ethdb.Database, common.Hash, *types.Block) {
		full := rawdb.NewMemoryDatabase()
		block, err := genesis.Commit(full, triedb.NewDatabase(full, triedb.HashDefaults))
		require.NoError(t, err)
		db := rawdb.NewMemoryDatabase()
		rawdb.WriteHeader(db, block.Header())
		rawdb.WriteChainConfig(db, block.Hash(), genesis.Config)
		rawdb.WriteGenesisStateSpec(db, block.Hash(), rawdb.ReadGenesisStateSpec(full, block.Hash()))
		_, err = state.New(block.Root(), state.NewDatabase(triedb.NewDatabase(db, nil), nil))
		require.Error(t, err, "the state is not in the database before it is committed again")
		return db, block.Hash(), block
	}

	t.Run("a Tendermint genesis gets its contracts back", func(t *testing.T) {
		db, hash, block := remains(tendermint)
		require.NoError(t, CommitGenesisState(db, triedb.NewDatabase(db, nil), hash))
		statedb, err := state.New(block.Root(), state.NewDatabase(triedb.NewDatabase(db, nil), nil))
		require.NoError(t, err)
		require.NotEmpty(t, statedb.GetCode(params.AutonityContractAddress), "the Autonity contract is not deployed again")
		require.Equal(t, uint256.NewInt(1_000), statedb.GetBalance(holder))
	})

	t.Run("a plain genesis gets its accounts back", func(t *testing.T) {
		db, hash, block := remains(plain)
		require.NoError(t, CommitGenesisState(db, triedb.NewDatabase(db, nil), hash))
		statedb, err := state.New(block.Root(), state.NewDatabase(triedb.NewDatabase(db, nil), nil))
		require.NoError(t, err)
		require.Equal(t, uint256.NewInt(2_000), statedb.GetBalance(common.HexToAddress("0x2222222")))
	})

	t.Run("an allocation which does not give the stored root is refused", func(t *testing.T) {
		db, hash, _ := remains(plain)
		other := GenesisAlloc{holder: {Balance: big.NewInt(1)}}
		require.NoError(t, writeAlloc(&other, db, hash))
		err := CommitGenesisState(db, triedb.NewDatabase(db, nil), hash)
		require.Error(t, err)
		require.Contains(t, err.Error(), "root")
	})

	t.Run("nothing is stored for a private network: it cannot be recovered", func(t *testing.T) {
		db := rawdb.NewMemoryDatabase()
		require.Error(t, CommitGenesisState(db, triedb.NewDatabase(db, nil), common.HexToHash("0xdead")))
	})
}
