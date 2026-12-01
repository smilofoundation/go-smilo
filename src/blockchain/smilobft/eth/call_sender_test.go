package eth

import (
	"context"
	"io/ioutil"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/accounts"
	"go-smilo/src/blockchain/smilobft/accounts/keystore"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/internal/ethapi"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
)

// eth_call without "from" runs as the zero address, not as the node's first
// account as it did before. The zero address has no funds or SmiloPay, and
// needs none.
func TestCallWithoutSender(t *testing.T) {
	// returns its caller: CALLER PUSH1 0 MSTORE PUSH1 32 PUSH1 0 RETURN
	contract := common.HexToAddress("0xc0de")
	db := rawdb.NewMemoryDatabase()
	gspec := &core.Genesis{
		Config: params.TestChainConfig,
		Alloc:  core.GenesisAlloc{contract: {Code: common.FromHex("0x3360005260206000f3"), Balance: common.Big0}},
	}
	gspec.MustCommit(db)
	chain, err := core.NewBlockChain(db, nil, gspec.Config, ethash.NewFaker(), vm.Config{}, nil)
	require.NoError(t, err)
	defer chain.Stop()

	dir, err := ioutil.TempDir("", "keystore")
	require.NoError(t, err)
	defer os.RemoveAll(dir)
	ks := keystore.NewKeyStore(dir, keystore.LightScryptN, keystore.LightScryptP)
	account, err := ks.NewAccount("password")
	require.NoError(t, err)
	manager := accounts.NewManager(&accounts.Config{}, ks)
	defer manager.Close()

	api := ethapi.NewPublicBlockChainAPI(&EthAPIBackend{eth: &Smilo{
		blockchain:     chain,
		chainConfig:    gspec.Config,
		chainDb:        db,
		accountManager: manager,
		config:         &Config{},
	}})
	latest := rpc.BlockNumberOrHashWithNumber(rpc.LatestBlockNumber)

	caller, err := api.Call(context.Background(), ethapi.CallArgs{To: &contract}, latest, nil)
	require.NoError(t, err)
	assert.Equal(t, common.Hash{}.Bytes(), []byte(caller))

	// a sender which is given is used
	caller, err = api.Call(context.Background(), ethapi.CallArgs{From: &account.Address, To: &contract}, latest, nil)
	require.NoError(t, err)
	assert.Equal(t, account.Address.Hash().Bytes(), []byte(caller))
}
