package protocol

import (
	"errors"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/forkid"
	"go-smilo/src/blockchain/smilobft/p2p"
)

// Two nodes of the consensus network talk only when they agree on the network, the genesis block and the version
// of the protocol: the committee members of another chain must not be taken as peers.
func TestHandshake(t *testing.T) {
	genesis := common.Hash{1}
	other := common.Hash{2}
	accept := func(forkid.ID) error { return nil }

	tests := []struct {
		name                   string
		localNetwork, remote   uint64
		localGenesis, remoteGn common.Hash
		localVersion, remoteV  uint
		want                   error
	}{
		{"same chain", 1, 1, genesis, genesis, ACNv1, ACNv1, nil},
		{"another network", 1, 2, genesis, genesis, ACNv1, ACNv1, errNetworkIDMismatch},
		{"another genesis", 1, 1, genesis, other, ACNv1, ACNv1, errGenesisMismatch},
		{"another version", 1, 1, genesis, genesis, ACNv1, ACNv1 + 1, errProtocolVersionMismatch},
	}
	for _, test := range tests {
		test := test
		t.Run(test.name, func(t *testing.T) {
			local, remote := p2p.MsgPipe()
			defer local.Close()
			defer remote.Close()
			localPeer := &Peer{rw: local, version: test.localVersion}
			remotePeer := &Peer{rw: remote, version: test.remoteV}

			errc := make(chan error, 2)
			go func() { errc <- localPeer.Handshake(test.localNetwork, test.localGenesis, forkid.ID{}, accept) }()
			go func() { errc <- remotePeer.Handshake(test.remote, test.remoteGn, forkid.ID{}, accept) }()

			var failures []error
			for i := 0; i < 2; i++ {
				if err := <-errc; err != nil {
					failures = append(failures, err)
				}
			}
			if test.want == nil {
				require.Empty(t, failures)
				return
			}
			require.NotEmpty(t, failures, "the handshake of different chains passed")
			for _, err := range failures {
				require.True(t, errors.Is(err, test.want), "got %v, want %v", err, test.want)
			}
		})
	}
}
