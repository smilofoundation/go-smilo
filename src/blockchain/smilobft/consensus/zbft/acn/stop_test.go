package acn

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/acn/protocol"
)

// A peer which connects while the consensus network stops must not add itself to the wait group Stop is waiting on
// (the node panicked with "WaitGroup is reused before previous Wait has returned" on shutdown, in one run of 11 of a
// live test on a loaded machine): it is refused, before it touches the chain.
func TestPeerOfAStoppedNetworkIsRefused(t *testing.T) {
	acn := &ACN{peers: newPeerSet()}
	require.NoError(t, acn.Stop())

	peer, _ := newTestPeer(t)
	// the chain is nil: a peer which went on would dereference it
	err := acn.runConsensusPeer(peer, func(*protocol.Peer) error { t.Fatal("the handler of a refused peer ran"); return nil })
	require.Equal(t, errACNStopped, err)
	require.False(t, acn.startRunner())
}

// Peers which connect all the while Stop runs: none of them panics, Stop returns, and every peer is refused or ran
// until it was closed. The misuse of the wait group is found by the race detector (`go test -race`); the test above
// fails without it.
func TestPeersConnectingWhileTheNetworkStops(t *testing.T) {
	for round := 0; round < 200; round++ {
		acn := &ACN{peers: newPeerSet()}
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				// accounted for by the wait group of the ACN, as a connected peer is
				if acn.startRunner() {
					acn.wg.Done()
				}
			}()
		}
		require.NoError(t, acn.Stop())
		wg.Wait()
	}
}
