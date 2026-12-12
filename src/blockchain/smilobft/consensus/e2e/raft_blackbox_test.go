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
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethclient"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// startRaft starts the validators of a Raft network on real processes and connects them: they have no discovery.
func startRaft(t *testing.T) *network {
	nw := newNetwork(t)
	nw.startValidators(writeRaftGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,raft,admin")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			url := enode.NewV4(&other.key.PublicKey, []byte{127, 0, 0, 1}, other.p2pPort, other.p2pPort).URLv4()
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", url))
		}
	}
	return nw
}

// A Raft network of four members produces blocks and processes public and private transactions. Every block is signed by
// a member, and all nodes have the same chain.
func TestRaftNetwork(t *testing.T) {
	nw := startRaft(t)
	nodes := nw.nodes

	waitForBlock(t, nodes, 3)
	// The transactions are made by the leader only. The private contract of the test has the gas price 0, which a
	// node does not take from the network (the limit of its pool): it reaches the leader only when it is sent to it.
	// So the node which sends is the leader, and the one it is private for is any other.
	checkTransactions(t, leaderFirst(t, nodes))
	const blocks = 15
	waitForBlock(t, nodes, blocks)
	checkRaftChain(t, nodes, blocks)

	// the RPC of the engine: one leader, the warning
	leaders := 0
	for _, n := range nodes {
		var role string
		require.NoError(t, n.client.Call(&role, "raft_role"))
		if role == "leader" {
			leaders++
		}
		var cluster struct {
			Warning string
			Members []common.Address
			Running bool
		}
		require.NoError(t, n.client.Call(&cluster, "raft_cluster"))
		require.Contains(t, cluster.Warning, "NOT Byzantine fault tolerant")
		require.Len(t, cluster.Members, len(nodes))
		require.True(t, cluster.Running)
	}
	require.Equal(t, 1, leaders, "one leader")
}

// With one member down (three of four are a quorum) the chain goes on. With two down the quorum is gone and the
// chain stops: the leader which is left cannot commit a block.
func TestRaftLivenessAndSafety(t *testing.T) {
	nw := startRaft(t)
	nodes := nw.nodes
	waitForBlock(t, nodes, 3)

	stopNode := func(i int) { nw.stops[len(nodes)+i]() } // after the vaults, in the order of the nodes
	stopNode(0)
	alive := nodes[1:]
	head, err := blockNumber(alive[0].client)
	require.NoError(t, err)
	// round changes take time when the proposer is the one which is gone: the timeout of a round is 2 s + 2^round s
	waitForBlock(t, alive, head+5)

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

// leaderFirst puts the leader of the cluster first in the list of nodes.
func leaderFirst(t *testing.T, nodes []*node) []*node {
	t.Helper()
	for i, n := range nodes {
		var role string
		require.NoError(t, n.client.Call(&role, "raft_role"))
		if role == "leader" {
			out := []*node{n}
			out = append(out, nodes[:i]...)
			return append(out, nodes[i+1:]...)
		}
	}
	t.Fatal("no leader")
	return nil
}

// checkRaftChain checks the blocks 1 to `blocks` of every node: the same hashes, signed by a member which is the coinbase.
func checkRaftChain(t *testing.T, nodes []*node, blocks int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	validators := map[common.Address]bool{}
	for _, n := range nodes {
		validators[n.address] = true
	}

	var reference []common.Hash
	signers := map[common.Address]int{}
	for i, n := range nodes {
		client := ethclient.NewClient(n.client)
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
			require.Equal(t, types.RaftDigest, header.MixDigest)
			signer, err := types.RaftSigner(header)
			require.NoError(t, err)
			require.True(t, validators[signer], "block %d is signed by %v", number, signer)
			require.Equal(t, signer, header.Coinbase, "the coinbase of block %d", number)
			require.Len(t, header.Extra, types.RaftExtraVanity+types.RaftExtraSeal)
			signers[signer]++
		}
	}
	t.Logf("blocks by the member which proposed them: %v", signers)
}

func writeRaftGenesis(t *testing.T, dir string, nodes []*node) string {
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
			"raft": map[string]interface{}{"members": validators, "block-period": 1, "tick-ms": 100, "election-ticks": 10},
		},
		"extraData":  fmt.Sprintf("0x%x", make([]byte, types.RaftExtraVanity+types.RaftExtraSeal)),
		"mixHash":    types.RaftDigest.Hex(),
		"difficulty": "0x1",
		"gasLimit":   "0x20000000",
		"alloc":      alloc,
	})
	return path
}
