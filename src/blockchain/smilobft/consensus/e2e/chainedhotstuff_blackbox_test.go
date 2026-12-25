//go:build linux
// +build linux

package e2e

import (
	"context"
	"fmt"
	"math/big"
	"path/filepath"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethclient"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// startChainedHotStuff starts the validators of a chained HotStuff network on real processes and connects them: they have no discovery.
func startChainedHotStuff(t *testing.T) *network {
	nw := newNetwork(t)
	nw.startValidators(writeChainedHotStuffGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,chainedhotstuff,admin")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			url := enode.NewV4(&other.key.PublicKey, []byte{127, 0, 0, 1}, other.p2pPort, other.p2pPort).URLv4()
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", url))
		}
	}
	return nw
}

// A chained HotStuff network of four validators produces blocks and processes public and private transactions. Every block is
// proposed by the leader of its round and carries the QC of its parent, and all nodes have the same chain.
func TestChainedHotStuffNetwork(t *testing.T) {
	nw := startChainedHotStuff(t)
	nodes := nw.nodes

	waitForBlock(t, nodes, 3)
	checkTransactions(t, nodes)
	const blocks = 15
	waitForBlock(t, nodes, blocks)
	checkChainedHotStuffChain(t, nodes, blocks)

	for _, n := range nodes {
		var status struct {
			Validators  []common.Address
			Round       uint64
			HighQCRound uint64
			Committed   uint64
			Running     bool
		}
		require.NoError(t, n.client.Call(&status, "chainedhotstuff_status"))
		require.Len(t, status.Validators, len(nodes))
		require.True(t, status.Running)
		require.GreaterOrEqual(t, status.Round, status.HighQCRound)
	}
	// the finalized block is behind the head by the blocks which the 3-chain rule has not committed yet
	var finalized struct{ Number *hexutil.Big }
	require.NoError(t, nodes[0].client.Call(&finalized, "eth_getBlockByNumber", "finalized", false))
	require.NotNil(t, finalized.Number, "the node has a finalized block")
	require.Greater(t, finalized.Number.ToInt().Int64(), int64(5))
}

// With one validator down (three of four are a quorum) the chain goes on, through the rounds which it would have led.
// With two down the quorum is gone and the chain stops: it does not make a block without a QC.
func TestChainedHotStuffLivenessAndSafety(t *testing.T) {
	nw := startChainedHotStuff(t)
	nodes := nw.nodes
	waitForBlock(t, nodes, 3)

	stopNode := func(i int) { nw.stops[len(nodes)+i]() } // after the vaults, in the order of the nodes
	stopNode(0)
	alive := nodes[1:]
	head, err := blockNumber(alive[0].client)
	require.NoError(t, err)
	waitForBlock(t, alive, head+5)
	// ... and commits them: three rounds in a row need two rounds for each leader
	finalized := func() int64 {
		var block struct{ Number *hexutil.Big }
		require.NoError(t, alive[0].client.Call(&block, "eth_getBlockByNumber", "finalized", false))
		require.NotNil(t, block.Number)
		return block.Number.ToInt().Int64()
	}
	before := finalized()
	waitForBlock(t, alive, head+12)
	requireNoEvidence(t, "chainedhotstuff", alive) // the rounds of the stopped validator timed out: nobody signed two things
	require.Greater(t, finalized(), before, "no block is committed with a validator down")

	stopNode(1)
	alive = nodes[2:]
	time.Sleep(3 * time.Second) // what was in flight
	frozen, err := blockNumber(alive[0].client)
	require.NoError(t, err)
	time.Sleep(20 * time.Second)
	for i, n := range alive {
		number, err := blockNumber(n.client)
		require.NoError(t, err)
		require.LessOrEqual(t, number, frozen+1, "node %d made blocks without a quorum", i+2)
	}
}

// checkChainedHotStuffChain checks the blocks 1 to `blocks` of every node: the same hashes, the proposer is the leader of the
// round, the QC of the parent holds, and the rounds go up.
func checkChainedHotStuffChain(t *testing.T, nodes []*node, blocks int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var validators []common.Address
	for _, n := range nodes {
		validators = append(validators, n.address)
	}
	var reference []common.Hash
	var last uint64
	for i, n := range nodes {
		client := ethclient.NewClient(n.client)
		if i != 0 {
			last = 0
		}
		for number := int64(1); number <= blocks; number++ {
			header, err := client.HeaderByNumber(ctx, big.NewInt(number))
			require.NoError(t, err)
			if i == 0 {
				reference = append(reference, header.Hash())
			}
			require.Equal(t, reference[number-1], header.Hash(), "block %d of node %d", number, i)
			if i != 0 {
				continue
			}
			require.Equal(t, types.ChainedHotStuffDigest, header.MixDigest)
			extra, err := types.ExtractJolteonExtra(header)
			require.NoError(t, err)
			require.Greater(t, extra.Round, last, "the rounds go up")
			t.Logf("block %d: round %d, time %d, TC %v", number, extra.Round, header.Time, extra.TC != nil)
			last = extra.Round
			require.Equal(t, types.ChainedHotStuffLeader(validators, extra.Round), header.Coinbase, "block %d: the leader of round %d", number, extra.Round)
			signer, err := types.JolteonSigner(header)
			require.NoError(t, err)
			require.Equal(t, header.Coinbase, signer)
			require.Equal(t, header.ParentHash, extra.QC.Hash)
			if number > 1 {
				require.NoError(t, extra.QC.Verify(validators), "the QC of block %d", number)
			}
			require.Equal(t, int64(1), header.Difficulty.Int64())
		}
	}
	t.Logf("the last round of the chain: %d for %d blocks", last, blocks)
}

func writeChainedHotStuffGenesis(t *testing.T, dir string, nodes []*node) string {
	alloc := map[string]interface{}{}
	var validators []common.Address
	for _, n := range nodes {
		validators = append(validators, n.address)
		alloc[n.address.Hex()] = map[string]string{"balance": "0x100000000000000000000000000000000"}
	}
	path := filepath.Join(dir, "genesis.json")
	writeJSON(t, path, map[string]interface{}{
		"config": map[string]interface{}{
			"chainId": chainID, "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
			"byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
			"isSmilo": true, "isGas": true, "isGasRefunded": true,
			"chainedhotstuff": map[string]interface{}{"validators": validators, "block-period": 1, "round-timeout": 1500},
		},
		"extraData":  fmt.Sprintf("0x%x", make([]byte, types.BFTExtraVanity)),
		"mixHash":    types.ChainedHotStuffDigest.Hex(),
		"difficulty": "0x1",
		"gasLimit":   "0x20000000",
		"alloc":      alloc,
	})
	return path
}
