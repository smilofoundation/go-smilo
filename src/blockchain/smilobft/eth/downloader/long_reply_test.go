package downloader

import (
	"testing"
	"time"

	"go-smilo/src/blockchain/smilobft/eth/protocols/eth"
)

// A request of receipts which says that its reply takes long (the receipts of a block which fits no message, fetched in
// parts) is waited for: the sync does not time it out, which would drop a peer asked for two headers or fewer.
func TestSnapSyncWaitsForLongReceipts(t *testing.T) {
	tester := newTester(t)
	defer tester.terminate()
	tester.downloader.peers.rates.OverrideTTLLimit = 100 * time.Millisecond

	chain := testChainBase.shorten(100)
	peer := tester.newPeer("peer", eth.ETH68, chain.blocks[1:])
	peer.longReceipts = 500 * time.Millisecond

	done := make(chan error, 1)
	go func() { done <- tester.sync("peer", nil, SnapSync) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("sync failed: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the sync does not end")
	}
	assertOwnChain(t, tester, len(chain.blocks))
}
