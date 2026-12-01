package eth

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"go-smilo/src/blockchain/smilobft/consensus"
)

// The protocol manager takes the number of message codes of a version from the
// consensus engine, and panics on a version the engine has none for. A new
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
		for _, version := range ProtocolVersions {
			assert.Contains(t, protocol.Versions, version, protocol.Name)
			// the engine's own codes come after eth's, in every version
			assert.Equal(t, protocol.Lengths[eth63], protocol.Lengths[version], "%s, version %d", protocol.Name, version)
		}
		assert.True(t, protocol.Lengths[eth65] > PooledTransactionsMsg, protocol.Name)
	}
}
