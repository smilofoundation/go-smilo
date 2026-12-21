package legacypool

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/event"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// A private transaction has no gas price, so the minimum tip of a miner is not for it: one which came from a peer is
// for the miner like any other. Without that only the node it was sent to could ever put it in a block. A public
// transaction below the minimum is left out, and so is what follows it of its sender.
func TestPendingKeepsPrivateTransactionsOfPeers(t *testing.T) {
	pool, key := setupSmiloTxPool()
	defer pool.Close()
	from := crypto.PubkeyToAddress(key.PublicKey)
	testAddBalance(pool, from, big.NewInt(1_000_000_000_000))

	private, err := types.SignTx(types.NewTransaction(0, common.Address{1}, new(big.Int), 100000, new(big.Int), []byte{1}), types.HomesteadSigner{}, key)
	if err != nil {
		t.Fatal(err)
	}
	private.SetPrivate()
	cheap := pricedTransaction(1, 100000, big.NewInt(1), key)
	for i, err := range pool.Add([]*types.Transaction{private, cheap}, false, true) {
		if err != nil {
			t.Fatal(i, err)
		}
	}
	pending := pool.Pending(txpool.PendingFilter{MinTip: uint256.NewInt(1_000_000)})[from]
	if len(pending) != 1 || pending[0].Hash != private.Hash() {
		t.Fatalf("%d transactions for the miner, want the private one", len(pending))
	}
}

// Raising the minimum tip drops the cheap public transactions of peers and keeps their private ones.
func TestSetGasTipKeepsPrivateTransactionsOfPeers(t *testing.T) {
	pool, key := setupSmiloTxPool()
	defer pool.Close()
	from := crypto.PubkeyToAddress(key.PublicKey)
	testAddBalance(pool, from, big.NewInt(1_000_000_000_000))

	private, err := types.SignTx(types.NewTransaction(0, common.Address{1}, new(big.Int), 100000, new(big.Int), []byte{1}), types.HomesteadSigner{}, key)
	if err != nil {
		t.Fatal(err)
	}
	private.SetPrivate()
	cheap := pricedTransaction(1, 100000, big.NewInt(1), key)
	for i, err := range pool.Add([]*types.Transaction{private, cheap}, false, true) {
		if err != nil {
			t.Fatal(i, err)
		}
	}
	pool.SetGasTip(big.NewInt(1_000_000))
	if pool.Get(private.Hash()) == nil {
		t.Fatal("the private transaction was dropped")
	}
	if pool.Get(cheap.Hash()) != nil {
		t.Fatal("the cheap public transaction was kept")
	}
	if err := validateTxPoolInternals(pool); err != nil {
		t.Fatal(err)
	}
}

// On a chain which is not Smilo nothing is private, whatever the value of the signature says: the
// minimum tip is for every transaction. (It had chain ID 1 for the V of 37: the V of a transaction of chain 1 is a public
// signature now (#297), so the V of a private transaction is made with the Homestead signer and SetPrivate.)
func TestMinTipIsForEveryTransactionWithoutSmilo(t *testing.T) {
	config := *params.TestChainConfig
	db := rawdb.NewMemoryDatabase()
	statedb, _ := state.New(common.Hash{}, state.NewDatabase(triedb.NewDatabase(db, nil), nil))
	pool := NewTxPool(testTxPoolConfig, &config, newTestBlockChain(1000000, statedb, new(event.Feed)))
	defer pool.Close()
	key, _ := crypto.GenerateKey()

	free, err := types.SignTx(types.NewTransaction(0, common.Address{1}, new(big.Int), 100000, new(big.Int), []byte{1}), types.HomesteadSigner{}, key)
	if err != nil {
		t.Fatal(err)
	}
	free.SetPrivate()
	if !free.IsPrivate() || config.IsSmilo {
		t.Fatal("the transaction has the V of a private one, on a chain which is not Smilo")
	}
	if err := pool.Add([]*types.Transaction{free}, false, true)[0]; err != nil {
		t.Fatal(err)
	}
	if pending := pool.Pending(txpool.PendingFilter{MinTip: uint256.NewInt(1_000_000)}); len(pending) != 0 {
		t.Fatalf("%d senders for the miner, want none", len(pending))
	}
	pool.SetGasTip(big.NewInt(1_000_000))
	if pool.Get(free.Hash()) != nil {
		t.Fatal("it was kept below the minimum tip")
	}
}

// A full pool with a base fee drops a private transaction first and takes no new one: it pays nothing,
// while a public transaction below the base fee pays when the base fee falls.
func TestFullPoolKeepsPayingTransactionsOverPrivateOnes(t *testing.T) {
	config := *params.SmiloTestChainConfig
	config.LondonBlock = big.NewInt(0)
	db := rawdb.NewMemoryDatabase()
	statedb, _ := state.New(common.Hash{}, state.NewDatabase(triedb.NewDatabase(db, nil), nil))
	poolConfig := testTxPoolConfig
	poolConfig.GlobalSlots, poolConfig.GlobalQueue = 2, 2
	pool := NewTxPool(poolConfig, &config, newTestBlockChain(1000000, statedb, new(event.Feed)))
	defer pool.Close()

	private := func() *types.Transaction {
		key, _ := crypto.GenerateKey()
		tx, err := types.SignTx(types.NewTransaction(0, common.Address{1}, new(big.Int), 100000, new(big.Int), []byte{1}), types.HomesteadSigner{}, key)
		if err != nil {
			t.Fatal(err)
		}
		tx.SetPrivate()
		return tx
	}
	public := func() *types.Transaction {
		key, _ := crypto.GenerateKey()
		testAddBalance(pool, crypto.PubkeyToAddress(key.PublicKey), big.NewInt(1_000_000_000_000))
		return pricedTransaction(0, 100000, big.NewInt(10), key)
	}
	pool.priced.SetBaseFee(big.NewInt(1000))

	// the pool takes a private transaction and drops it for a public one
	first := private()
	paying := []*types.Transaction{public(), public(), public()}
	for i, err := range pool.Add(append([]*types.Transaction{first}, paying...), false, true) {
		if err != nil {
			t.Fatal(i, err)
		}
	}
	last := public()
	if err := pool.Add([]*types.Transaction{last}, false, true)[0]; err != nil {
		t.Fatal(err)
	}
	if pool.Get(first.Hash()) != nil {
		t.Fatal("the private transaction was kept over a paying one")
	}
	if err := pool.Add([]*types.Transaction{private()}, false, true)[0]; err != txpool.ErrUnderpriced {
		t.Fatalf("a private transaction for a full pool: %v", err)
	}
	for i, tx := range append(paying, last) {
		if pool.Get(tx.Hash()) == nil {
			t.Fatalf("public transaction %d was dropped", i)
		}
	}
}
