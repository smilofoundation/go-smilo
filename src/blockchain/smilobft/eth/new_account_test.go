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
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/internal/ethapi"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
)

// Value sent to an address which does not exist yet. eth_call and
// eth_estimateGas failed with "insufficient balance for transfer" from at least
// v1.9.7.0 to v1.9.13.0, and so did tracing a block which had such a transfer:
// both checked it against the sender's balance in the private state.
func TestValueToNewAccount(t *testing.T) {
	var (
		key, _  = crypto.GenerateKey()
		sender  = crypto.PubkeyToAddress(key.PublicKey)
		fresh   = common.HexToAddress("0xf7e5")
		fresh2  = common.HexToAddress("0xf7e6")
		db      = rawdb.NewMemoryDatabase()
		gspec   = &core.Genesis{Config: params.TestChainConfig, Alloc: core.GenesisAlloc{sender: {Balance: big.NewInt(1000000)}}}
		genesis = gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
		signer  = types.NewEIP155Signer(gspec.Config.ChainID)
		txs     []*types.Transaction
	)
	blocks, _ := core.GenerateChain(gspec.Config, genesis, ethash.NewFaker(), db, 1, func(_ int, block *core.BlockGen) {
		for i, to := range []common.Address{fresh, fresh2} {
			tx, err := types.SignTx(types.NewTransaction(uint64(i), to, big.NewInt(1), params.TxGas, new(big.Int), nil), signer, key)
			require.NoError(t, err)
			block.AddTx(tx)
			txs = append(txs, tx)
		}
	})
	chain, err := core.NewBlockChain(db, nil, gspec.Config, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	_, err = chain.InsertChain(blocks)
	require.NoError(t, err)

	smilo := &Smilo{blockchain: chain, chainConfig: gspec.Config, chainDb: db, config: &Config{}, engine: ethash.NewFaker()}
	backend := &EthAPIBackend{eth: smilo}
	latest := rpc.BlockNumberOrHashWithNumber(rpc.LatestBlockNumber)
	nobody := common.HexToAddress("0x0b0d")
	args := ethapi.CallArgs{From: &sender, To: &nobody, Value: (*hexutil.Big)(big.NewInt(1))}

	_, err = ethapi.NewBlockChainAPI(backend).Call(context.Background(), args, &latest, nil, nil)
	assert.NoError(t, err, "eth_call")
	gas, err := ethapi.DoEstimateGas(context.Background(), backend, args, latest, nil, 0)
	assert.NoError(t, err, "eth_estimateGas")
	assert.Equal(t, hexutil.Uint64(params.TxGas), gas)

	debug := NewDebugAPI(gspec.Config, smilo)
	results, err := debug.TraceBlockByNumber(context.Background(), rpc.BlockNumber(1), nil)
	require.NoError(t, err, "debug_traceBlockByNumber")
	require.Len(t, results, 2)
	for i, result := range results {
		assert.Empty(t, result.Error, "transaction %d", i)
	}
	// replays the first transfer to get to the second
	_, err = debug.TraceTransaction(context.Background(), txs[1].Hash(), nil)
	assert.NoError(t, err, "debug_traceTransaction")
}
