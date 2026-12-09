package miner

import (
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// go-smilo's miner is an older design than go-ethereum's, which moved pending
// logs from the event bus to a feed. Nothing else would notice if ours stopped
// sending: subscriptions to pending logs would just stay silent.
func TestPendingLogs(t *testing.T) {
	engine := ethash.NewFaker()
	defer engine.Close()
	w, b := newTestWorker(t, ethashChainConfig, engine, 0)

	logs := make(chan []*types.Log, 1)
	sub := w.pendingLogsFeed.Subscribe(logs)
	defer sub.Unsubscribe()

	// creating this contract emits one log: PUSH1 0, PUSH1 0, LOG0, STOP
	tx, err := types.SignTx(types.NewContractCreation(1, big.NewInt(0), 100000, nil, common.FromHex("0x60006000a000")),
		types.HomesteadSigner{}, testBankKey)
	require.NoError(t, err)
	require.NoError(t, b.txPool.Add([]*txpool.Transaction{{Tx: tx}}, true, true)[0])

	select {
	case got := <-logs:
		require.Len(t, got, 1)
		assert.Equal(t, tx.Hash(), got[0].TxHash)
	case <-time.After(5 * time.Second):
		t.Fatal("no pending logs")
	}
}
