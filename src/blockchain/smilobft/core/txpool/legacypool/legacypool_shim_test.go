package legacypool

import (
	"math/big"
	"sync"

	"github.com/ethereum/go-ethereum/common"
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
	if err := pool.Init(new(big.Int).SetUint64(config.PriceLimit), chain.CurrentBlock(), makeAddressReserver()); err != nil {
		panic(err)
	}
	return pool
}

// The methods of the pool before it became a sub pool of the main pool, for the tests.

func (pool *LegacyPool) Stop() { pool.Close() }

func (pool *LegacyPool) AddLocal(tx *types.Transaction) error { return pool.addLocal(tx) }

func (pool *LegacyPool) AddLocals(txs []*types.Transaction) []error { return pool.addLocals(txs) }

func (pool *LegacyPool) AddRemote(tx *types.Transaction) error { return pool.addRemote(tx) }

func (pool *LegacyPool) AddRemotes(txs []*types.Transaction) []error { return pool.addRemotes(txs) }

func (pool *LegacyPool) AddRemotesSync(txs []*types.Transaction) []error {
	return pool.addRemotesSync(txs)
}

func (pool *LegacyPool) SetGasPrice(price *big.Int) { pool.SetGasTip(price) }

// makeAddressReserver gives a pool the address reservations of the main pool, for the tests: an address is
// reserved by one pool at a time.
func makeAddressReserver() txpool.AddressReserver {
	var (
		reserved = make(map[common.Address]struct{})
		lock     sync.Mutex
	)
	return func(addr common.Address, reserve bool) error {
		lock.Lock()
		defer lock.Unlock()

		_, exists := reserved[addr]
		if reserve {
			if exists {
				panic("already reserved")
			}
			reserved[addr] = struct{}{}
			return nil
		}
		if !exists {
			panic("not reserved")
		}
		delete(reserved, addr)
		return nil
	}
}
