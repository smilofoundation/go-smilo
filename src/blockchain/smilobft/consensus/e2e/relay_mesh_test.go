//go:build linux
// +build linux

package e2e

import (
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// setRelay turns on the key "relay" in the section of the engine of a genesis file.
func setRelay(t *testing.T, path, engine string) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var genesis map[string]interface{}
	require.NoError(t, json.Unmarshal(data, &genesis))
	config := genesis["config"].(map[string]interface{})
	section, ok := config[engine].(map[string]interface{})
	require.True(t, ok, "no section %q in the genesis", engine)
	section["relay"] = true
	out, err := json.Marshal(genesis)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, out, 0o644))
}

// Four validators of each chained engine, connected in a line (each the peer of its neighbours only) with the key "relay" in the
// genesis make blocks, process public and private transactions and hold one chain: the votes, the timeouts and the proposals are
// passed on through the validators between.
func TestChainedFamilyPartialMesh(t *testing.T) {
	for _, e := range []struct {
		name, api string
		write     func(*testing.T, string, []*node) string
		check     func(*testing.T, []*node, int64)
	}{
		{"chainedhotstuff", "chainedhotstuff", writeChainedHotStuffGenesis, checkChainedHotStuffChain},
		{"jolteon", "jolteon", writeJolteonGenesis, checkJolteonChain},
		{"fasthotstuff", "fasthotstuff", writeFastHotStuffGenesis, checkFastHotStuffChain},
		{"monadbft", "monadbft", writeMonadGenesis, checkMonadChain},
	} {
		e := e
		t.Run(e.name, func(t *testing.T) {
			nw := newNetwork(t)
			path := e.write(t, nw.dir, nw.nodes)
			setRelay(t, path, e.name)
			nw.startValidators(path, "eth,net,web3,personal,"+e.api+",admin")
			nodes := nw.nodes
			for i := 1; i < len(nodes); i++ {
				connectPeer(t, nodes[i-1], nodes[i])
			}
			waitForBlock(t, nodes, 3)
			checkTransactions(t, nodes)
			const blocks = 15
			waitForBlock(t, nodes, blocks)
			e.check(t, nodes, blocks)

			for i, n := range nodes {
				var peers []interface{}
				require.NoError(t, n.client.Call(&peers, "admin_peers"))
				want := 2
				if i == 0 || i == len(nodes)-1 {
					want = 1
				}
				require.Len(t, peers, want, "node %d: the network is not the line of the test", i)
			}
		})
	}
}

// The same line without the key does not decide: the key is what makes the difference (checked on one engine).
func TestChainedFamilyLineWithoutRelayStops(t *testing.T) {
	nw := newNetwork(t)
	nw.startValidators(writeJolteonGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,jolteon,admin")
	nodes := nw.nodes
	for i := 1; i < len(nodes); i++ {
		connectPeer(t, nodes[i-1], nodes[i])
	}
	time.Sleep(25 * time.Second)
	for i, n := range nodes {
		number, err := blockNumber(n.client)
		require.NoError(t, err)
		require.LessOrEqual(t, number, uint64(2), "node %d made blocks on a line without the key", i)
	}
}
