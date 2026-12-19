package eth

import (
	"go-smilo/src/blockchain/smilobft/triedb"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// tendermintNamed is an engine which is called and counts like a Tendermint one.
type tendermintNamed struct{ consensus.Engine }

func (tendermintNamed) ProtocolOld() consensus.Protocol { return consensus.TendermintProtocol }

// Every engine speaks eth under the name "eth" and with the message codes of eth (17 in eth/68, 18 in eth/69): that is what a go-ethereum node
// shares with it, and the code offsets of snap after eth depend on the length. The engine only says how it is called
// in admin_nodeInfo, and an engine which gossips over p2p (Sport, SportDAO, Istanbul) has a capability of its own for it.
func TestProtocolsOfTheEngine(t *testing.T) {
	backend := newTestBackend(1)
	defer backend.close()

	// go-ethereum's engine of the test chain: "eth", the codes of the protocol
	for _, protocol := range MakeProtocols(backend, 1, nil)[:len(ProtocolVersions)] {
		assert.Equal(t, "eth", protocol.Name)
		assert.Equal(t, protocolLengths[protocol.Version], protocol.Length, "version %d", protocol.Version)
	}

	// a chain with the engine of Tendermint: "eth" as well, with no message code more than eth has: the consensus,
	// sync and accountability messages go over the consensus network (ACN) since Autonity 0.13.0
	db := rawdb.NewMemoryDatabase()
	(&core.Genesis{Config: params.TestChainConfig}).MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := core.NewBlockChain(db, nil, params.TestChainConfig, tendermintNamed{ethash.NewFaker()}, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	backend.chain = chain

	protocols := MakeProtocols(backend, 1, nil)
	require.Len(t, protocols, len(ProtocolVersions)+1) // and the receipts in parts, a capability of every node
	assert.Equal(t, partsProtocolName, protocols[len(ProtocolVersions)].Name)
	for _, protocol := range protocols[:len(ProtocolVersions)] {
		assert.Equal(t, "eth", protocol.Name)
		assert.Equal(t, protocolLengths[protocol.Version], protocol.Length, "version %d", protocol.Version)
	}
	assert.Equal(t, "tendermint", nodeInfo(chain, 1).Consensus)
}
