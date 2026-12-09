package legacypool

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// EIP-3860: from the Shanghai fork on the pool refuses a creation with init code of more than
// params.MaxInitCodeSize bytes. Before the fork it does not look at the size.
func TestShanghaiInitCodeSize(t *testing.T) {
	zero := uint64(0)
	config := *params.TestChainConfig
	config.ShanghaiTime = &zero
	config.LondonBlock = new(big.Int) // the timestamp forks need London
	// the size limit of a transaction (32 KB by default) is smaller than the init code limit (48 KB)
	config.CustomTransactionSizeLimit = 128

	pool, key := setupTxPoolWithConfig(&config)
	defer pool.Stop()
	if !pool.shanghai.Load() {
		t.Fatal("the pool of a chain with Shanghai at time 0 must know it")
	}
	testAddBalance(pool, crypto.PubkeyToAddress(key.PublicKey), big.NewInt(1000000000000000000))

	creation := func(size int) *types.Transaction {
		tx, _ := types.SignTx(types.NewContractCreation(0, big.NewInt(0), 10_000_000, big.NewInt(1), make([]byte, size)), types.HomesteadSigner{}, key)
		return tx
	}
	if err := pool.validateTxBasics(creation(params.MaxInitCodeSize+1), true); !errors.Is(err, core.ErrMaxInitCodeSizeExceeded) {
		t.Fatalf("init code above the limit: got %v, want ErrMaxInitCodeSizeExceeded", err)
	}
	if err := pool.validateTxBasics(creation(params.MaxInitCodeSize), true); errors.Is(err, core.ErrMaxInitCodeSizeExceeded) {
		t.Fatalf("init code at the limit must not be refused for its size: %v", err)
	}

	// no Shanghai fork: the same transaction is not refused for its init code
	oldConfig := *params.TestChainConfig
	oldConfig.CustomTransactionSizeLimit = 128
	old, oldKey := setupTxPoolWithConfig(&oldConfig)
	defer old.Stop()
	if old.shanghai.Load() {
		t.Fatal("a chain without the Shanghai fork must not be shanghai")
	}
	testAddBalance(old, crypto.PubkeyToAddress(oldKey.PublicKey), big.NewInt(1000000000000000000))
	tx, _ := types.SignTx(types.NewContractCreation(0, big.NewInt(0), 10_000_000, big.NewInt(1), make([]byte, params.MaxInitCodeSize+1)), types.HomesteadSigner{}, oldKey)
	if err := old.validateTxBasics(tx, true); errors.Is(err, core.ErrMaxInitCodeSizeExceeded) {
		t.Fatalf("before the fork the size of the init code is not checked: %v", err)
	}
}
