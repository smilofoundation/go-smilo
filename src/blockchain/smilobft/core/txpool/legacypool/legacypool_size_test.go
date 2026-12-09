package legacypool

import (
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/event"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/params"
)

// A chain can raise the size limit of a transaction (Quorum), above the one of
// go-ethereum. The pool counts such a transaction in as many slots as it needs.
func TestTransactionCustomSizeLimit(t *testing.T) {
	config := *params.TestChainConfig
	config.CustomTransactionSizeLimit = 128

	statedb, err := state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
	require.NoError(t, err)
	pool := NewTxPool(testTxPoolConfig, &config, newTestBlockChain(10000000, statedb, new(event.Feed)))
	defer pool.Stop()

	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	account := crypto.PubkeyToAddress(key.PublicKey)
	pool.currentState.AddBalance(account, uint256.NewInt(1000000000), big.NewInt(0), tracing.BalanceChangeUnspecified)
	pool.currentState.SetSmiloPay(account, big.NewInt(1000000000))

	// above go-ethereum's 64KB, below the chain's 128KB
	require.NoError(t, pool.addRemoteSync(pricedDataTransaction(0, pool.currentMaxGas.Load(), big.NewInt(1), key, 100*1024)))
	assert.Equal(t, 4, pool.all.Slots())

	err = pool.addRemoteSync(pricedDataTransaction(1, pool.currentMaxGas.Load(), big.NewInt(1), key, 128*1024))
	assert.Equal(t, txpool.ErrOversizedData, err)
}
