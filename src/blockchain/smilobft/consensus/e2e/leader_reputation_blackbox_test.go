//go:build linux
// +build linux

package e2e

import (
	"context"
	"encoding/json"
	"io/ioutil"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/jvals"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethclient"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

type reputationEngine struct {
	name  string
	slot  func(round uint64) uint64
	write func(t *testing.T, dir string, nodes []*node) string
	// round is the round of a header and whether it carries a TC
	round func(h *types.Header) (uint64, bool, error)
}

func jolteonRound(h *types.Header) (uint64, bool, error) {
	e, err := types.ExtractJolteonExtra(h)
	if err != nil {
		return 0, false, err
	}
	return e.Round, e.TC != nil, nil
}

func fastHotStuffRound(h *types.Header) (uint64, bool, error) {
	e, err := types.ExtractFastHotStuffExtra(h)
	if err != nil {
		return 0, false, err
	}
	return e.Round, e.TC != nil, nil
}

// monadView is the view of a MonadBFT header, and whether views were skipped before it (it is not the view after the one of its QC: a TC).
func monadView(h *types.Header) (uint64, bool, error) {
	e, err := types.ExtractMonadExtra(h)
	if err != nil {
		return 0, false, err
	}
	return e.BlockView, e.QC == nil || e.BlockView != e.QC.View+1, nil
}

var reputationEngines = []reputationEngine{
	{"jolteon", func(r uint64) uint64 { return r }, writeJolteonGenesis, jolteonRound},
	{"chainedhotstuff", func(r uint64) uint64 { return r / 2 }, writeChainedHotStuffGenesis, jolteonRound},
	{"fasthotstuff", func(r uint64) uint64 { return r }, writeFastHotStuffGenesis, fastHotStuffRound},
	{"monadbft", func(r uint64) uint64 { return r }, writeMonadGenesis, monadView},
}

// reputationWindow is the window of the leader reputation of the tests: three blocks for each of the four validators.
const reputationWindow = 12

// writeReputationGenesis is the genesis of the engine with the key "leader-reputation".
func writeReputationGenesis(t *testing.T, dir string, nodes []*node, e reputationEngine) string {
	path := e.write(t, dir, nodes)
	data, err := ioutil.ReadFile(path)
	require.NoError(t, err)
	var genesis map[string]interface{}
	require.NoError(t, json.Unmarshal(data, &genesis))
	genesis["config"].(map[string]interface{})[e.name].(map[string]interface{})["leader-reputation"] = map[string]interface{}{"window": reputationWindow}
	writeJSON(t, path, genesis)
	return path
}

func startReputation(t *testing.T, e reputationEngine) *network {
	nw := newNetwork(t)
	nw.startValidators(writeReputationGenesis(t, nw.dir, nw.nodes, e), "eth,net,web3,personal,"+e.name+",admin")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			url := enode.NewV4(&other.key.PublicKey, []byte{127, 0, 0, 1}, other.p2pPort, other.p2pPort).URLv4()
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", url))
		}
	}
	return nw
}

// checkReputationChain reads the blocks 1 to `blocks` of the node and checks that the author of each is the leader which the reputation
// draws for its round after its parent, from the headers alone, and that the rounds go up. It returns the share of blocks which came after a TC.
func checkReputationChain(t *testing.T, n *node, e reputationEngine, validators []common.Address, blocks int64) (tcShare float64, authors map[common.Address]int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	defer cancel()
	client := ethclient.NewClient(n.client)
	headers := map[common.Hash]*types.Header{}
	var list []*types.Header
	for number := int64(0); number <= blocks; number++ {
		h, err := client.HeaderByNumber(ctx, big.NewInt(number))
		require.NoError(t, err)
		headers[h.Hash()] = h
		list = append(list, h)
	}
	get := func(hash common.Hash, number uint64) *types.Header {
		if h := headers[hash]; h != nil && h.Number.Uint64() == number {
			return h
		}
		return nil
	}
	reader := jvals.NewRepReader(jvals.Reputation{Window: reputationWindow})
	var last uint64
	tcs := 0
	authors = map[common.Address]int{}
	for number := int64(1); number <= blocks; number++ {
		h := list[number]
		round, hasTC, err := e.round(h)
		require.NoError(t, err)
		require.Greater(t, round, last, "the rounds go up")
		last = round
		if hasTC {
			tcs++
		}
		want, ok := reader.Leader(list[number-1], common.Hash{1}, validators, e.slot(round), get)
		require.True(t, ok)
		require.Equal(t, want, h.Coinbase, "block %d: the leader of round %d", number, round)
		authors[h.Coinbase]++
	}
	return float64(tcs) / float64(blocks), authors
}

// A network of four validators with a leader reputation makes blocks, every block is by the leader which the headers draw, and the nodes
// share one chain. Then one validator is stopped: the chain goes on, and from the blocks after the window the stopped validator is not
// drawn often.
func TestLeaderReputationNetwork(t *testing.T) {
	for _, e := range reputationEngines {
		e := e
		t.Run(e.name, func(t *testing.T) {
			nw := startReputation(t, e)
			nodes := nw.nodes
			var validators []common.Address
			for _, n := range nodes {
				validators = append(validators, n.address)
			}
			waitForBlock(t, nodes, 3)
			checkTransactions(t, nodes)
			const first = 20
			waitForBlock(t, nodes, first)
			_, authors := checkReputationChain(t, nodes[0], e, validators, first)
			assert.Greater(t, len(authors), 1, "more than one author")
			// the same blocks everywhere
			ref := nodeHashes(t, nodes[0], first)
			for i, n := range nodes[1:] {
				require.Equal(t, ref, nodeHashes(t, n, first), "node %d", i+1)
			}
			// one validator stops: the one whose rounds would be drawn
			nw.stops[len(nodes)+len(nodes)-1]()
			alive := nodes[:3]
			head, err := blockNumber(alive[0].client)
			require.NoError(t, err)
			const more = 40
			waitForBlockWithin(t, alive, head+more, 240*time.Second)
			share, authors := checkReputationChain(t, alive[0], e, validators, int64(head+more))
			down := nodes[len(nodes)-1].address // the one which stopped: nw.stops[len(nodes)+3]
			t.Logf("%s: %d blocks, one validator down after block %d: %.0f%% of the blocks came after a TC, the validator which stopped authored %d, authors %v", e.name, head+more, head, share*100, authors[down], authors)
			// 12% and 5% of the blocks came after a TC when this was measured (twice, the same); the limit is above them, and below a share of
			// which one round in four of the validator which is down would give
			assert.Less(t, share, 0.2, "the validator which stopped leads rarely")
			requireNoEvidence(t, e.name, alive)
		})
	}
}

func nodeHashes(t *testing.T, n *node, blocks int64) []common.Hash {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	client := ethclient.NewClient(n.client)
	var out []common.Hash
	for number := int64(1); number <= blocks; number++ {
		h, err := client.HeaderByNumber(ctx, big.NewInt(number))
		require.NoError(t, err)
		out = append(out, h.Hash())
	}
	return out
}
