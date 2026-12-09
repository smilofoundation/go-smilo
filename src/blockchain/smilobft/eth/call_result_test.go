package eth

import (
	"context"
	"go-smilo/src/blockchain/smilobft/triedb"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/internal/ethapi"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
)

// resultBackend is a chain of five empty blocks with a funded account and a
// contract which reverts with the data it is called with.
func resultBackend(t *testing.T) (*EthAPIBackend, *core.BlockChain, common.Address, common.Address) {
	var (
		reverter = common.HexToAddress("0x4e4e")
		holder   = common.HexToAddress("0xf00d")
		db       = rawdb.NewMemoryDatabase()
		gspec    = &core.Genesis{
			Config: params.TestChainConfig,
			Alloc: core.GenesisAlloc{
				// CALLDATACOPY all to memory, REVERT with it
				reverter: {Code: common.FromHex("0x366000600037366000fd"), Balance: common.Big0},
				holder:   {Balance: big.NewInt(1000000000000000000)},
			},
		}
		genesis = gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	)
	blocks, _ := core.GenerateChain(gspec.Config, genesis, ethash.NewFaker(), db, 5, nil)
	chain, err := core.NewBlockChain(db, nil, gspec.Config, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	_, err = chain.InsertChain(blocks)
	require.NoError(t, err)
	backend := &EthAPIBackend{eth: &Smilo{blockchain: chain, chainConfig: gspec.Config, chainDb: db, config: &Config{}, engine: ethash.NewFaker()}}
	return backend, chain, holder, reverter
}

// A reverted eth_call and estimate say so, with the reason and its bytes.
// go-ethereum 1.9.14 alone returns an empty result and no error.
func TestRevertReason(t *testing.T) {
	backend, chain, holder, reverter := resultBackend(t)
	defer chain.Stop()
	latest := rpc.BlockNumberOrHashWithNumber(rpc.LatestBlockNumber)

	// Error("no"), as Solidity encodes it
	data := hexutil.Bytes(append(crypto.Keccak256([]byte("Error(string)"))[:4], common.FromHex(
		"0x0000000000000000000000000000000000000000000000000000000000000020"+
			"0000000000000000000000000000000000000000000000000000000000000002"+
			"6e6f000000000000000000000000000000000000000000000000000000000000")...))
	args := ethapi.CallArgs{From: &holder, To: &reverter, Data: &data}

	_, err := ethapi.NewBlockChainAPI(backend).Call(context.Background(), args, &latest, nil, nil)
	require.Error(t, err)
	assert.Equal(t, "execution reverted: no", err.Error())
	withData, ok := err.(rpc.DataError)
	require.True(t, ok, "%T has no data", err)
	assert.Equal(t, hexutil.Encode(data), withData.ErrorData())

	_, err = ethapi.DoEstimateGas(context.Background(), backend, args, latest, nil, 0)
	require.Error(t, err)
	assert.Equal(t, "execution reverted: no", err.Error())
}

// Gas takes SmiloPay as well as balance. With a gas price, an estimate must stay
// within the SmiloPay of the sender, or it fails although the transaction would
// not.
func TestEstimateWithinSmiloPay(t *testing.T) {
	backend, chain, holder, _ := resultBackend(t)
	defer chain.Stop()
	latest := rpc.BlockNumberOrHashWithNumber(rpc.LatestBlockNumber)

	statedb, _, err := chain.State()
	require.NoError(t, err)
	smiloPay := statedb.GetSmiloPay(holder, chain.CurrentBlock().Number)
	// SmiloPay for 100000 gas, balance for far more than a block holds
	price := new(big.Int).Div(smiloPay, big.NewInt(100000))
	require.True(t, price.Sign() > 0, "no SmiloPay: %v", smiloPay)
	require.True(t, chain.CurrentBlock().GasLimit > 100000)

	to := common.HexToAddress("0xaa")
	// with a value it can't be private: no room is added for a payload hash
	value := (*hexutil.Big)(big.NewInt(1))
	gas, err := ethapi.DoEstimateGas(context.Background(), backend, ethapi.CallArgs{From: &holder, To: &to, Value: value, GasPrice: (*hexutil.Big)(price)}, latest, nil, 0)
	require.NoError(t, err)
	assert.Equal(t, hexutil.Uint64(params.TxGas), gas)

	// too little SmiloPay for any transaction is still an error
	tooDear := (*hexutil.Big)(new(big.Int).Div(smiloPay, big.NewInt(1000)))
	_, err = ethapi.DoEstimateGas(context.Background(), backend, ethapi.CallArgs{From: &holder, To: &to, GasPrice: tooDear}, latest, nil, 0)
	require.Error(t, err)
}
