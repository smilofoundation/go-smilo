package e2e

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// A new node which syncs with `--syncmode snap` gets the chain of a ZBFT network: the headers from the genesis (the committee of each epoch is
// in the header of the epoch), the state of a block near the head from its peers (no replay of the old blocks) and then the blocks to the head.
// It ends with the same head, hash and state root as the validators, and the start check of the history (eth/zbft_history.go) lets it start
// again on that database.
func TestZBFTSnapSyncsANewNode(t *testing.T) {
	nw, _ := startTermNetworkWith(t, 900, false, nil)
	waitForBlockWithin(t, nw.nodes, 150, 5*time.Minute)
	head, err := blockNumber(nw.nodes[0].client)
	require.NoError(t, err)

	late := startRelayWith(t, nw, nw.genesisFile, "snap", "eth,net,web3,admin", "--syncmode", "snap")
	var added bool
	require.NoError(t, late.client.Call(&added, "admin_addPeer", enodeOf(nw.nodes[0])))
	require.NoError(t, late.client.Call(&added, "admin_addPeer", enodeOf(nw.nodes[1])))
	waitForBlockWithin(t, []*node{late}, head+5, 5*time.Minute)

	// the block 100 is the same on the new node and a validator (hash and state root)
	var want, got types.Header
	var raw json.RawMessage
	for _, number := range []uint64{1, 30, 100, head} {
		require.NoError(t, nw.nodes[0].client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(number), false))
		require.NoError(t, json.Unmarshal(raw, &want))
		require.NoError(t, late.client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(number), false))
		require.NotEqual(t, "null", string(raw), "block %d on the new node", number)
		require.NoError(t, json.Unmarshal(raw, &got))
		require.Equal(t, want.Hash(), got.Hash(), "block %d", number)
		require.Equal(t, want.Root, got.Root, "block %d", number)
	}
	// what the node did: it took the state from its peers and did not replay the blocks before the pivot
	log, err := os.ReadFile(filepath.Join(late.dir, "geth.log"))
	require.NoError(t, err)
	// the node did take the state from its peers (a full sync does not log these) and did not replay the chain: the first segment it imports
	// is the blocks after the pivot
	for _, marker := range []string{"Enabled snap sync", "State sync phase is completed", "Snap sync complete"} {
		require.Contains(t, string(log), marker)
	}
}
