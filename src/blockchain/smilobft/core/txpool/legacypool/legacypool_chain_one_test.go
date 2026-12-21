package legacypool

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/event"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// chainOneBlockChain is the chain of a pool of an Ethereum chain with ID 1 (not Smilo).
type chainOneBlockChain struct {
	*testBlockChain
	config *params.ChainConfig
}

func (c chainOneBlockChain) Config() *params.ChainConfig { return c.config }

// The V of an EIP-155 legacy transaction of chain ID 1 is 37 or 38, the V of a private transaction of a Smilo chain. A pool
// of chain ID 1 reads it as a public one (#297): the sender is the key which signed, the gas price is the price of
// the transaction (a private one has none: it was refused with a price, and admitted without it under the sender of
// nobody), and the transaction has to pay.
func TestThePoolOfChainIDOneTakesLegacyTransactionsAsPublic(t *testing.T) {
	config := *params.MergedTestChainConfig
	config.IsSmilo, config.NoSmiloPay = false, true
	db := rawdb.NewMemoryDatabase()
	statedb, _ := state.New(common.Hash{}, state.NewDatabase(triedb.NewDatabase(db, nil), nil))
	pool := NewTxPool(testTxPoolConfig, &config, chainOneBlockChain{newTestBlockChain(10_000_000, statedb, new(event.Feed)), &config})
	defer pool.Stop()

	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	from := crypto.PubkeyToAddress(key.PublicKey)
	testAddBalance(pool, from, big.NewInt(1e18))
	signer := types.LatestSigner(&config)
	price := new(big.Int).Mul(big.NewInt(100), big.NewInt(params.GWei))

	seen := map[uint64]bool{}
	// until both parities of v are seen (the key is random)
	var sent uint64
	for sent < 64 && (sent < 4 || len(seen) < 2) {
		nonce := sent
		sent++
		tx, err := types.SignTx(types.NewTransaction(nonce, common.Address{1}, big.NewInt(1), 21000, price, nil), signer, key)
		require.NoError(t, err)
		v, _, _ := tx.RawSignatureValues()
		require.True(t, v.Uint64() == 37 || v.Uint64() == 38)
		seen[v.Uint64()] = true
		require.NoError(t, pool.addRemoteSync(tx), "nonce %d", nonce)
		sender, err := types.Sender(pool.signer, tx)
		require.NoError(t, err)
		require.Equal(t, from, sender)
	}
	require.Len(t, seen, 2, "both parities of v were tried")
	pending, queued := pool.Stats()
	require.Equal(t, int(sent), pending)
	require.Zero(t, queued)
	require.Len(t, pool.Pending(txpool.PendingFilter{})[from], int(sent))
	require.NoError(t, validateTxPoolInternals(pool))

	// a transaction with no gas price is not free there: it is below the price the pool asks, it pays nothing
	free, err := types.SignTx(types.NewTransaction(sent, common.Address{1}, big.NewInt(1), 21000, new(big.Int), nil), signer, key)
	require.NoError(t, err)
	require.Equal(t, txpool.ErrTxGasPriceTooLow, pool.addRemoteSync(free))
}

// With Prague the pool asks a transaction for the gas of the floor of its data (EIP-7623); a private transaction has the hash of
// its payload as data and no floor. A transaction of chain ID 1 has the V of a private one, and it has the floor (#297).
func TestThePoolOfChainIDOneAsksTheFloorOfTheData(t *testing.T) {
	config := *params.MergedTestChainConfig
	config.IsSmilo, config.NoSmiloPay = false, true
	zero := uint64(0)
	config.PragueTime = &zero
	db := rawdb.NewMemoryDatabase()
	statedb, _ := state.New(common.Hash{}, state.NewDatabase(triedb.NewDatabase(db, nil), nil))
	pool := NewTxPool(testTxPoolConfig, &config, chainOneBlockChain{newTestBlockChain(10_000_000, statedb, new(event.Feed)), &config})
	defer pool.Stop()
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	testAddBalance(pool, crypto.PubkeyToAddress(key.PublicKey), big.NewInt(1e18))
	data := make([]byte, 1000)
	for i := range data {
		data[i] = 1
	}
	price := new(big.Int).Mul(big.NewInt(100), big.NewInt(params.GWei))
	// intrinsic gas is 37000, the floor 61000
	for nonce := uint64(0); nonce < 12; nonce++ {
		tx, err := types.SignTx(types.NewTransaction(nonce, common.Address{1}, big.NewInt(0), 50_000, price, data), types.LatestSigner(&config), key)
		require.NoError(t, err)
		v, _, _ := tx.RawSignatureValues()
		require.True(t, v.Uint64() == 37 || v.Uint64() == 38)
		require.True(t, errors.Is(pool.addRemoteSync(tx), core.ErrFloorDataGas), "nonce %d", nonce)
	}
}
