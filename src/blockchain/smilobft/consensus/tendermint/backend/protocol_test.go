package backend

import (
	"testing"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus"
)

// p2p refuses to send a message code outside of the registered protocol length, and
// the send errors of consensus messages are not checked: they would just get lost.
func TestProtocolCoversConsensusMessages(t *testing.T) {
	b := &Backend{}
	protocol := b.ProtocolOld()
	_, extraCodes := b.Protocol()

	for _, version := range protocol.Versions {
		length := protocol.Lengths[version]
		require.Equal(t, consensus.EthProtocol.Lengths[version]+extraCodes, length)
		require.True(t, length > tendermintMsg, "consensus message code is not registered")
		require.True(t, length > tendermintSyncMsg, "sync message code is not registered")
	}
}
