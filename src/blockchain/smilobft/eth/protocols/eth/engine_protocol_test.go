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

// The name of the protocol, and its number of message codes, come from the consensus
// engine: the engines have message codes after the ones of `eth`, and a node of one engine
// does not talk to the node of another one. go-ethereum has "eth" and 17 here.
func TestProtocolsOfTheEngine(t *testing.T) {
	backend := newTestBackend(1)
	defer backend.close()

	// go-ethereum's engine of the test chain: "eth", the 17 codes of the protocol
	for _, protocol := range MakeProtocols(backend, 1, nil) {
		assert.Equal(t, "eth", protocol.Name)
		assert.Equal(t, uint64(17), protocol.Length, "version %d", protocol.Version)
	}

	// a chain with the engine of Tendermint: "tendermint", with no message code more than eth has: the consensus,
	// sync and accountability messages go over the consensus network (ACN) since Autonity 0.13.0
	db := rawdb.NewMemoryDatabase()
	(&core.Genesis{Config: params.TestChainConfig}).MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := core.NewBlockChain(db, nil, params.TestChainConfig, tendermintNamed{ethash.NewFaker()}, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	backend.chain = chain

	protocols := MakeProtocols(backend, 1, nil)
	require.Len(t, protocols, len(ProtocolVersions))
	for _, protocol := range protocols {
		assert.Equal(t, "tendermint", protocol.Name)
		assert.Equal(t, uint64(17), protocol.Length, "version %d", protocol.Version)
	}
	assert.Equal(t, "tendermint", nodeInfo(chain, 1).Consensus)
}
