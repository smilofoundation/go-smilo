package e2e

import (
	"encoding/json"
	"path/filepath"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// A validator which has dropped the bodies, the receipts and the transaction index of the old blocks (what a node which prunes its history
// keeps: the headers and the state of its head) goes on with the chain. The tree has no tool which prunes a node, so the test does what one
// does to the database of a stopped node: it deletes those records for every block but the last 20 and the genesis, and starts the node again.
// What is shown, on real processes: the node imports and verifies new blocks, takes part in the rounds (a block of the next heights is proposed
// by its key), and the chain stays one chain; the old blocks are gone from it (its RPC has no body for them) and still there on a node which
// did not prune.
func TestZBFTPrunedNodeFollowsTheChain(t *testing.T) {
	nw, terms := startTermNetworkWith(t, 900, false, nil)
	waitForBlockWithin(t, nw.nodes, 100, 4*time.Minute)
	const victim = 3
	head, err := blockNumber(nw.nodes[0].client)
	require.NoError(t, err)

	nw.stopNode(victim)
	dir := filepath.Join(nw.nodes[victim].dir, "geth", "chaindata")
	db, err := rawdb.NewLevelDBDatabaseWithFreezer(dir, 16, 16, filepath.Join(dir, "ancient", "chain"), "", false)
	require.NoError(t, err)
	last := rawdb.ReadHeadBlockHash(db)
	headNumber, found := rawdb.ReadHeaderNumber(db, last)
	require.True(t, found, "the head block of the node has a number")
	require.GreaterOrEqual(t, headNumber, uint64(80), "the node had the blocks before it stopped")
	var dropped int
	for number := uint64(1); number+20 < headNumber; number++ {
		hash := rawdb.ReadCanonicalHash(db, number)
		require.NotEqual(t, common.Hash{}, hash, "block %d", number)
		if body := rawdb.ReadBody(db, hash, number); body != nil {
			rawdb.DeleteTxLookupEntries(db, txHashesOf(body))
		}
		rawdb.DeleteBody(db, hash, number)
		rawdb.DeleteReceipts(db, hash, number)
		dropped++
	}
	require.Greater(t, dropped, 50)
	require.Nil(t, rawdb.ReadBody(db, rawdb.ReadCanonicalHash(db, 5), 5), "the body is gone")
	require.NoError(t, closeDB(db))

	nw.startNode(victim, nw.nodes)
	waitForBlockWithin(t, nw.nodes, head+40, 4*time.Minute)

	// the old blocks: no body on the pruned node, a body on the others
	var raw json.RawMessage
	require.NoError(t, nw.nodes[victim].client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(5), true))
	require.Equal(t, "null", string(raw), "the pruned node has no block 5 to give")
	require.NoError(t, nw.nodes[0].client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(5), true))
	require.NotEqual(t, "null", string(raw))

	// it follows: one chain on all four nodes (the headers are all there), and its key proposes after the restart
	// (the old blocks can not be compared: a block with no body is not served by the RPC of the pruned node, which is what was shown above)
	// from 15 blocks under the head the node had when it stopped (the bodies were deleted up to 21 under it)
	for number := headNumber - 15; number <= head+30; number++ {
		var want common.Hash
		for i, n := range nw.nodes {
			var raw json.RawMessage
			require.NoError(t, n.client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(number), false))
			require.NotEqual(t, "null", string(raw), "block %d on node %d", number, i)
			var header types.Header
			require.NoError(t, json.Unmarshal(raw, &header))
			if i == 0 {
				want = header.Hash()
			}
			require.Equal(t, want, header.Hash(), "block %d of node %d", number, i)
		}
	}
	sealOf := crypto.PubkeyToAddress(terms[victim].seal.PublicKey)
	proposed := 0
	for number := head + 1; number <= head+40; number++ {
		var raw json.RawMessage
		require.NoError(t, nw.nodes[victim].client.Call(&raw, "eth_getBlockByNumber", hexutil.EncodeUint64(number), false))
		var header types.Header
		require.NoError(t, json.Unmarshal(raw, &header))
		signer, err := types.ECRecover(&header)
		require.NoError(t, err)
		if signer == sealOf {
			proposed++
		}
	}
	require.Greater(t, proposed, 0, "the pruned node proposed none of the 40 blocks after its restart")
	eventually(t, time.Minute, "the pruned node is at the head of the others", func() error {
		a, err := blockNumber(nw.nodes[0].client)
		if err != nil {
			return err
		}
		b, err := blockNumber(nw.nodes[victim].client)
		if err != nil {
			return err
		}
		if a > b+3 {
			return errBehind{a, b}
		}
		return nil
	})
}

type errBehind struct{ head, node uint64 }

func (e errBehind) Error() string { return "the node is behind" }

func txHashesOf(body *types.Body) []common.Hash {
	hashes := make([]common.Hash, 0, len(body.Transactions))
	for _, tx := range body.Transactions {
		hashes = append(hashes, tx.Hash())
	}
	return hashes
}

func closeDB(db interface{ Close() error }) error { return db.Close() }
