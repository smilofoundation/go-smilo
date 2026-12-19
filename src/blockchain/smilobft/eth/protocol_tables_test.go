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
func TestPoWProtocolHasNoETH69(t *testing.T) {
	// the sync of a chain of proof of work needs the total difficulty of the status, which eth/69 has not
	assert.False(t, consensus.PoWProtocol.HasVersion(eth.ETH69))
	for _, v := range consensus.PoWProtocol.Versions {
		assert.Contains(t, consensus.PoWProtocol.Lengths, v)
	}
	assert.Equal(t, uint64(eth.ReceiptsMsg+1), consensus.PoWProtocol.Lengths[eth.ETH68])
}

func TestEveryEngineHasEveryVersion(t *testing.T) {
	for _, protocol := range []consensus.Protocol{
		consensus.CliqueProtocol,
		consensus.EthProtocol,
		consensus.IstanbulProtocol,
		consensus.QBFTProtocol,
		consensus.HotStuffProtocol,
		consensus.RaftProtocol,
		consensus.JolteonProtocol,
		consensus.ChainedHotStuffProtocol,
		consensus.MonadBFTProtocol,
		consensus.FastHotStuffProtocol,
		consensus.ZBFTProtocol,
		consensus.TendermintProtocol,
		consensus.SportProtocol,
		consensus.SportDAOProtocol,
	} {
		for _, version := range eth.ProtocolVersions {
			assert.Contains(t, protocol.Versions, version, protocol.Name)
			// no code more than eth has: 17 in eth/68, 18 in eth/69 (the block range update)
		}
		assert.Equal(t, uint64(eth.ReceiptsMsg+1), protocol.Lengths[eth.ETH68], protocol.Name)
		assert.Equal(t, uint64(eth.BlockRangeUpdateMsg+1), protocol.Lengths[eth.ETH69], protocol.Name)
	}
}
