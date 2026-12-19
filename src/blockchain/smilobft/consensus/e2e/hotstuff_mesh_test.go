//go:build linux
// +build linux

package e2e

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

// Four validators which are connected in a line (each the peer of its neighbours only) decide every height in view zero,
// whoever leads it: the votes and the messages of the leader are passed on.
func TestHotStuffPartialMesh(t *testing.T) {
	nw := newNetwork(t)
	nw.startValidators(writeHotStuffGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,hotstuff,admin")
	nodes := nw.nodes
	for i := 1; i < len(nodes); i++ {
		connectPeer(t, nodes[i-1], nodes[i])
	}

	waitForBlock(t, nodes, 3)
	checkTransactions(t, nodes)
	head, err := blockNumber(nodes[0].client)
	require.NoError(t, err)
	// the first blocks are made while the validators connect: the check starts after them
	first, last := head+1, head+16
	waitForBlock(t, nodes, last)

	proposers := map[common.Address]bool{}
	for number := first; number <= last; number++ {
		header := headerOf(t, nodes[0], number)
		require.Equal(t, uint32(0), roundOf(t, header), "block %d needed another view", number)
		proposers[header.Coinbase] = true
		for _, n := range nodes[1:] {
			require.Equal(t, header.Hash(), headerOf(t, n, number).Hash())
		}
	}
	require.Len(t, proposers, len(nodes), "not every validator led a height")

	for i, n := range nodes {
		var peers []interface{}
		require.NoError(t, n.client.Call(&peers, "admin_peers"))
		want := 2
		if i == 0 || i == len(nodes)-1 {
			want = 1
		}
		require.Len(t, peers, want, "node %d: the network is not the line of the test", i)
	}
}
