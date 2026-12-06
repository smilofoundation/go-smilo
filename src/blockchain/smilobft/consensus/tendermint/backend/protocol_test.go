package backend

import (
	"testing"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
)

// p2p refuses to send a message code outside of the registered protocol length, and
// the send errors of consensus messages are not checked: they would just get lost.
// The consensus messages have their own network (ACN): the eth protocol of a Tendermint chain is the eth protocol.
func TestTendermintAddsNoMessageToEth(t *testing.T) {
	b := &Backend{}
	protocol := b.ProtocolOld()

	for _, version := range protocol.Versions {
		require.Equal(t, consensus.EthProtocol.Lengths[version], protocol.Lengths[version])
	}
	// the codes of the consensus network are above the codes of the eth messages
	require.True(t, message.ProposeNetworkMsg > consensus.EthProtocol.Lengths[protocol.Versions[0]]-1)
	require.Equal(t, message.AccountabilityNetworkMsg, message.SyncNetworkMsg+1)
}
