package core

import (
	"math/big"
	"net"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_070"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

// tendermintGenesis is configured like a genesis.json of a real network: nothing
// raises the contract code size limit as the test chain configs do.
func tendermintGenesis(t *testing.T, users ...params.User) *Genesis {
	zero := big.NewInt(0)
	return &Genesis{
		Difficulty: big.NewInt(1),
		GasLimit:   0x20000000,
		Config: &params.ChainConfig{
			ChainID:        big.NewInt(2017),
			HomesteadBlock: zero, EIP150Block: zero, EIP155Block: zero, EIP158Block: zero,
			ByzantiumBlock: zero, ConstantinopleBlock: zero, PetersburgBlock: zero, IstanbulBlock: zero,
			IsSmilo: true, IsGas: true,
			Tendermint:             &params.TendermintConfig{},
			AutonityContractConfig: &params.AutonityContractGenesis{Users: users},
		},
	}
}

func validator(t *testing.T) params.User {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	url := enode.NewV4(&key.PublicKey, net.ParseIP("127.0.0.1"), 30303, 30303).URLv4()
	return params.User{Enode: url, Type: params.UserValidator, Stake: 100}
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
	size := len(statedb.GetCode(autonity_tendermint_070.ContractAddress))
	require.True(t, size > params.MaxCodeSize, "the contract fits in the default limit now: %d bytes", size)
}

func TestGenesisRejectsAutonityUserWithoutEnode(t *testing.T) {
	address := common.HexToAddress("0x1234")
	genesis := tendermintGenesis(t, validator(t), params.User{Address: &address, Type: params.UserStakeHolder, Stake: 100})
	require.NoError(t, genesis.Config.AutonityContractConfig.Prepare(params.AutonityVersionTendermint))

	_, err := genesis.Commit(rawdb.NewMemoryDatabase())
	require.Error(t, err)
	require.Contains(t, err.Error(), "has no enode")
}

func TestGenesisRequiresIstanbulForAutonity(t *testing.T) {
	genesis := tendermintGenesis(t, validator(t))
	genesis.Config.IstanbulBlock = nil

	_, err := genesis.Commit(rawdb.NewMemoryDatabase())
	require.Error(t, err)
	require.Contains(t, err.Error(), "istanbulBlock")
}
