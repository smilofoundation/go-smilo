package legacypool

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/types"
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
