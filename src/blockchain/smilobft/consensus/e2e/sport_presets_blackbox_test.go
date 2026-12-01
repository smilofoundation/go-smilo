//go:build linux
// +build linux

package e2e

import (
	"fmt"
	"math/big"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// A network with the rules of --sport, and one with those of --testnet, produce
// blocks and process transactions. Only the validators and their balances are
// the test's own: the presets' keys are not here.
func TestSportPresetNetworks(t *testing.T) {
	for flag, preset := range map[string]func() *core.Genesis{
		"sport":   core.DefaultSportGenesisBlock,
		"testnet": core.DefaultTestnetGenesisBlock,
	} {
		preset := preset
		t.Run(flag, func(t *testing.T) {
			nw := newNetwork(t)
			nw.startValidators(writePresetGenesis(t, nw.dir, preset(), nw.nodes), "eth,net,web3,personal,smilobft,sport,admin")
			nodes := nw.nodes

			// Sport nodes don't find each other without discovery
			for i, n := range nodes {
				for _, other := range nodes[i+1:] {
					url := enode.NewV4(&other.key.PublicKey, []byte{127, 0, 0, 1}, other.p2pPort, other.p2pPort).URLv4()
					var added bool
					require.NoError(t, n.client.Call(&added, "admin_addPeer", url))
				}
			}

			waitForBlock(t, nodes, 3)
			checkTransactions(t, nodes)
		})
	}
}

// writePresetGenesis writes the preset's genesis, chain config included, with
// the test's validators instead of its own.
func writePresetGenesis(t *testing.T, dir string, genesis *core.Genesis, nodes []*node) string {
	extra := &types.SportExtra{Seal: []byte{}, CommittedSeal: [][]byte{}}
	genesis.Alloc = core.GenesisAlloc{}
	balance := new(big.Int).Lsh(big.NewInt(1), 124)
	for _, n := range nodes {
		extra.Fullnodes = append(extra.Fullnodes, n.address)
		genesis.Alloc[common.Address(n.address)] = core.GenesisAccount{Balance: balance}
	}
	payload, err := rlp.EncodeToBytes(&extra)
	require.NoError(t, err)
	genesis.ExtraData = common.FromHex(fmt.Sprintf("0x%064x%x", 0, payload))

	path := filepath.Join(dir, "genesis.json")
	writeJSON(t, path, genesis)
	return path
}
