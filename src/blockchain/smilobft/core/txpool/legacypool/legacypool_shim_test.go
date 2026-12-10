package legacypool

import (
	"math/big"

	"go-smilo/src/blockchain/smilobft/core/txpool"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// NewTxPool creates and starts the pool of a test. The tests give the chain configuration of the pool apart from
// the one of the chain (which is the testnet configuration, as it was before the pool took it from the chain).
func NewTxPool(config Config, chainconfig *params.ChainConfig, chain BlockChain) *LegacyPool {
	pool := New(config, chain)
	pool.chainconfig = chainconfig
	pool.signer = txPoolSigner(chainconfig)
	pool.locals = newAccountSet(pool.signer)
	for _, addr := range pool.config.Locals {
		pool.locals.add(addr)
	}
	if err := pool.Init(config.PriceLimit, chain.CurrentBlock(), newReserver()); err != nil {
		panic(err)
	}
	return pool
}

// The methods of the pool before it became a sub pool of the main pool, for the tests.

func (pool *LegacyPool) Stop() { pool.Close() }

func (pool *LegacyPool) AddLocal(tx *types.Transaction) error { return pool.addLocal(tx) }

func (pool *LegacyPool) AddLocals(txs []*types.Transaction) []error { return pool.addLocals(txs) }

// The remote adds of the tests wait for the reorganization of the pool, as the tests of go-ethereum do (addRemoteSync):
// without the wait, the next call sees a pool whose promotions and evictions have not run, and under load a test fails
// with "txpool is full" (TestTransactionPoolUnderpricingDynamicFee).
func (pool *LegacyPool) AddRemote(tx *types.Transaction) error { return pool.addRemoteSync(tx) }

func (pool *LegacyPool) AddRemotes(txs []*types.Transaction) []error { return pool.addRemotesSync(txs) }

func (pool *LegacyPool) AddRemotesSync(txs []*types.Transaction) []error {
	return pool.addRemotesSync(txs)
}

func (pool *LegacyPool) SetGasPrice(price *big.Int) { pool.SetGasTip(price) }

// newReserver gives a pool the address reservations of the main pool, for the tests: an address is reserved by one
// pool at a time.
func newReserver() txpool.Reserver {
	return txpool.NewReservationTracker().NewHandle(42)
}
