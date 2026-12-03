package eth

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/eth/protocols/eth"
)

// The eth protocol takes the number of message codes of a version from the
// consensus engine (eth.MakeProtocols), and panics on a version the engine has none for. A new
// version of the eth protocol has to reach every engine's table.
func TestEveryEngineHasEveryVersion(t *testing.T) {
	for _, protocol := range []consensus.Protocol{
		consensus.CliqueProtocol,
		consensus.EthProtocol,
		consensus.IstanbulProtocol,
		consensus.TendermintProtocol,
		consensus.SportProtocol,
		consensus.SportDAOProtocol,
	} {
		for _, version := range eth.ProtocolVersions {
			assert.Contains(t, protocol.Versions, version, protocol.Name)
			// the engine's own codes come after eth's, in every version
			assert.Equal(t, protocol.Lengths[eth.ETH64], protocol.Lengths[version], "%s, version %d", protocol.Name, version)
		}
		assert.True(t, protocol.Lengths[eth.ETH65] > eth.PooledTransactionsMsg, protocol.Name)
	}
}
