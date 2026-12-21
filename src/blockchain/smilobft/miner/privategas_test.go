package miner

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/event"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/private"
)

// A private transaction takes its whole gas limit from the block, as a public one (#294): the miner takes of
// the private transactions which wait only as many as the gas of the block holds, and leaves the others for the
// next block. The public transactions take what is left.
func TestPrivateTransactionsTakeTheirGasLimitFromTheBlock(t *testing.T) {
	saved := private.VaultInstance
	defer func() { private.VaultInstance = saved }()
	private.VaultInstance = stubVault(nil) // no payload to run: the point is the gas of the block

	env, chain, gp, _ := newReceiptWork(t)
	env.gasPool = gp
	env.signer = types.LatestSigner(env.chainConfig)
	limit := env.header.GasLimit
	signer := types.LatestSigner(env.chainConfig)

	privateTx := func(i int, gas uint64) *types.Transaction {
		key, _ := env.keys(i)
		tx, err := types.SignTx(types.NewTransaction(0, common.Address{0xaa}, new(big.Int), gas, new(big.Int), make([]byte, 64)), types.QuorumPrivateTxSigner{}, key)
		require.NoError(t, err)
		require.True(t, tx.IsPrivate())
		return tx
	}
	key3, sender3 := env.keys(3)
	public, err := types.SignTx(types.NewTransaction(0, common.Address{0xbb}, new(big.Int), 21_000, big.NewInt(1), nil), signer, key3)
	require.NoError(t, err)

	three := []*types.Transaction{privateTx(0, limit*6/10), privateTx(1, limit*6/10), privateTx(2, limit*6/10)}
	pending := map[common.Address][]*types.Transaction{sender3: {public}}
	for i, tx := range three {
		_, from := env.keys(i)
		pending[from] = []*types.Transaction{tx}
	}
	env.commitTransactions(new(event.Feed), types.NewTransactionsByPriceAndNonce(signer, pending, nil), chain, common.Address{})

	var private, other int
	for _, tx := range env.txs {
		if tx.IsPrivate() {
			private++
		} else {
			other++
		}
	}
	require.Equal(t, 1, private, "the limits of two of 60% are more than the block")
	require.Equal(t, 1, other, "the public transaction is in the block (its price puts it first; what is left of the pool is checked below)")
	require.Equal(t, limit-limit*6/10-21_000, gp.Gas(), "the pool keeps the limit of the private transaction")
	require.Equal(t, uint64(21_000), env.header.GasUsed, "the gas used is the public gas only")
}
