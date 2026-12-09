package eth

import (
	"context"
	"go-smilo/src/blockchain/smilobft/triedb"
	"io/ioutil"
	"math/big"
	"os"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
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
// account as it did before. A call is not given funds or SmiloPay: at the
// default gas price of zero it needs none, with a gas price it needs both.
func TestCallWithoutSender(t *testing.T) {
	// returns its caller: CALLER PUSH1 0 MSTORE PUSH1 32 PUSH1 0 RETURN
	contract := common.HexToAddress("0xc0de")
	// returns the balance of its caller
	balance := common.HexToAddress("0xba1a")
	db := rawdb.NewMemoryDatabase()
	gspec := &core.Genesis{
		Config: params.TestChainConfig,
		Alloc: core.GenesisAlloc{
			contract: {Code: common.FromHex("0x3360005260206000f3"), Balance: common.Big0},
			balance:  {Code: common.FromHex("0x333160005260206000f3"), Balance: common.Big0},
		},
	}
	gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := core.NewBlockChain(db, nil, gspec.Config, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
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

	api := ethapi.NewBlockChainAPI(&EthAPIBackend{eth: &Smilo{
		blockchain:     chain,
		chainConfig:    gspec.Config,
		chainDb:        db,
		accountManager: manager,
		config:         &Config{},
		engine:         ethash.NewFaker(),
	}})
	latest := rpc.BlockNumberOrHashWithNumber(rpc.LatestBlockNumber)

	caller, err := api.Call(context.Background(), ethapi.CallArgs{To: &contract}, &latest, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, common.Hash{}.Bytes(), []byte(caller))

	// a sender which is given is used
	caller, err = api.Call(context.Background(), ethapi.CallArgs{From: &account.Address, To: &contract}, &latest, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, common.BytesToHash(account.Address[:]).Bytes(), []byte(caller))

	// the caller's balance is what it is
	got, err := api.Call(context.Background(), ethapi.CallArgs{From: &account.Address, To: &balance}, &latest, nil, nil)
	require.NoError(t, err)
	assert.Equal(t, common.Hash{}.Bytes(), []byte(got))

	// and a gas price has to be paid for
	_, err = api.Call(context.Background(), ethapi.CallArgs{From: &account.Address, To: &contract, GasPrice: (*hexutil.Big)(big.NewInt(1))}, &latest, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "insufficient")
}
