package e2e

import (
	"fmt"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"
)

// A new node of a ZBFT chain takes the chain of the peers it meets. The chain does not stop a fork signed by old keys (a long range attack: the
// keys of an old committee are no longer at stake): the defence is a block the operator trusts, `--eth.requiredblocks <number>=<hash>`. A node
// which has it asks each peer for that block when it connects, and drops a peer which answers with another hash. This test shows what it does
// and what it does not, on real processes: a node with a wrong hash gets no peer and stays at the genesis, a node with the right hash syncs,
// and a node whose required block is above the head of its peer (the peer answers with nothing: "not yet synced") is let through, which is
// the limit of the flag.
func TestZBFTRequiredBlockProtectsANewNode(t *testing.T) {
	nw, _ := startTermNetworkWith(t, 90, false, nil)
	waitForBlock(t, nw.nodes, 30)
	var raw map[string]interface{}
	require.NoError(t, nw.nodes[0].client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(20), false))
	right := common.HexToHash(raw["hash"].(string))
	wrong := common.HexToHash("0xbad0bad0bad0bad0bad0bad0bad0bad0bad0bad0bad0bad0bad0bad0bad0bad0")

	peerCount := func(n *node) int {
		var peers []interface{}
		require.NoError(t, n.client.Call(&peers, "admin_peers"))
		return len(peers)
	}
	connect := func(n *node) {
		var added bool
		require.NoError(t, n.client.Call(&added, "admin_addPeer", enodeOf(nw.nodes[0])))
	}

	// a wrong hash for a block the peer has: the peer is dropped, the node stays at the genesis
	bad := startRelayWith(t, nw, nw.genesisFile, "required-wrong", "eth,net,web3,admin", "--eth.requiredblocks", fmt.Sprintf("20=%s", wrong.Hex()))
	connect(bad)
	// a node with the right hash syncs the chain
	good := startRelayWith(t, nw, nw.genesisFile, "required-right", "eth,net,web3,admin", "--eth.requiredblocks", fmt.Sprintf("20=%s", right.Hex()))
	connect(good)
	head, err := blockNumber(nw.nodes[0].client)
	require.NoError(t, err)
	waitForBlock(t, []*node{good}, head)
	// the node with the wrong hash: nothing came in, and it has no peer (the challenge answer is a few milliseconds after the connection: give
	// it time to be dropped, and to have synced if it were not)
	time.Sleep(20 * time.Second)
	got, err := blockNumber(bad.client)
	require.NoError(t, err)
	require.Zero(t, got, "the node whose required block is wrong stays at the genesis")
	require.Zero(t, peerCount(bad), "and keeps no peer")
	require.Greater(t, peerCount(good), 0, "the node with the right hash keeps its peer")

	// the control: the same node without the flag syncs the same chain (so the node with the wrong hash above stayed at the genesis because of
	// the flag and for no other reason)
	none := startRelayWith(t, nw, nw.genesisFile, "required-none", "eth,net,web3,admin")
	connect(none)
	head, err = blockNumber(nw.nodes[0].client)
	require.NoError(t, err)
	waitForBlock(t, []*node{none}, head)

	// the limit: a required block above the head of the peer is no mismatch, the peer is let through and the node syncs the chain of that peer
	far := startRelayWith(t, nw, nw.genesisFile, "required-far", "eth,net,web3,admin", "--eth.requiredblocks", fmt.Sprintf("100000=%s", wrong.Hex()))
	connect(far)
	head, err = blockNumber(nw.nodes[0].client)
	require.NoError(t, err)
	waitForBlock(t, []*node{far}, head)
}
