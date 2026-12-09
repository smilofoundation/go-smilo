package legacypool

import (
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/event"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/params"
)

// configuredChain is a test chain with its own chain config.
type configuredChain struct {
	*testBlockChain
	config *params.ChainConfig
}

func (c configuredChain) Config() *params.ChainConfig { return c.config }

func poolWithConfig(config *params.ChainConfig) (*LegacyPool, *state.StateDB) {
	statedb, _ := state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
	chain := configuredChain{newTestBlockChain(1000000, statedb, new(event.Feed)), config}
	return NewTxPool(testTxPoolConfig, config, chain), statedb
}

// Execution requires SmiloPay on every chain, so does the pool, also on chains
// with an Autonity Contract.
func TestPoolChecksSmiloPayOnAutonityChains(t *testing.T) {
	config := *params.TestChainConfig
	config.Tendermint = &params.TendermintConfig{}
	pool, statedb := poolWithConfig(&config)
	defer pool.Stop()

	key, _ := crypto.GenerateKey()
	from := crypto.PubkeyToAddress(key.PublicKey)
	statedb.AddBalance(from, uint256.NewInt(1000000000), big.NewInt(0), tracing.BalanceChangeUnspecified)

	tx := pricedTransaction(0, 100000, big.NewInt(1), key)
	require.Equal(t, core.ErrInsufficientSmiloPay, pool.AddRemote(tx))

	statedb.SetSmiloPay(from, big.NewInt(100000))
	require.NoError(t, pool.AddRemote(tx))
}

// A chain which doesn't charge gas takes transactions without a gas price.
func TestPoolWithoutGas(t *testing.T) {
	config := *params.TestChainConfig
	config.IsGas = false
	pool, statedb := poolWithConfig(&config)
	defer pool.Stop()

	key, _ := crypto.GenerateKey()
	statedb.AddBalance(crypto.PubkeyToAddress(key.PublicKey), uint256.NewInt(1000), big.NewInt(0), tracing.BalanceChangeUnspecified)

	require.Equal(t, core.ErrInvalidGasPrice, pool.AddRemote(pricedTransaction(0, 100000, big.NewInt(1), key)))
	require.NoError(t, pool.AddRemote(pricedTransaction(0, 100000, big.NewInt(0), key)))
}
