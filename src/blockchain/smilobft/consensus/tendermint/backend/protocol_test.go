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
	// the codes of the consensus network are above the codes of eth/68. They are on the capability "acn", not on
	// eth, so the code 0x11 of the block range update of eth/69 does not meet them.
	require.True(t, message.ProposeNetworkMsg > consensus.EthProtocol.Lengths[68]-1)
	require.Equal(t, message.AccountabilityNetworkMsg, message.SyncNetworkMsg+1)
}
