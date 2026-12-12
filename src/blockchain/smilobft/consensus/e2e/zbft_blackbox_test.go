//go:build linux
// +build linux

package e2e

import (
	"context"
	"fmt"
	"math/big"
	"net"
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

// startZBFT starts the validators of a ZBFT network on real processes: the committee is the one of the genesis, the nodes
// find each other through the consensus network (ACN) and the enodes of the genesis, and peer on the eth network too.
func startZBFT(t *testing.T) *network {
	nw := newNetwork(t)
	nw.startValidators(writeZBFTGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,zbft,admin")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			url := enode.NewV4(&other.key.PublicKey, []byte{127, 0, 0, 1}, other.p2pPort, other.p2pPort).URLv4()
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", url))
		}
	}
	return nw
}

// A ZBFT network of four validators produces blocks and processes public and private transactions; all nodes have the same
// chain, every block is proposed by a member of the committee, and the blocks have the ZBFT digest.
func TestZBFTNetwork(t *testing.T) {
	nw := startZBFT(t)
	nodes := nw.nodes

	waitForBlock(t, nodes, 3)
	checkTransactions(t, nodes)
	const blocks = 40 // past the first epoch boundary (the epoch period of the genesis is 30)
	waitForBlock(t, nodes, blocks)
	checkZBFTChain(t, nodes, blocks)
}

// With one validator down (three of four are a quorum) the chain goes on. With two down the quorum is gone and the chain
// stops: it does not make a block without a quorum.
func TestZBFTLivenessAndSafety(t *testing.T) {
	nw := startZBFT(t)
	nodes := nw.nodes
	waitForBlock(t, nodes, 3)

	stopNode := func(i int) { nw.stops[len(nodes)+i]() } // after the blackbox processes, in the order of the nodes
	stopNode(0)
	alive := nodes[1:]
	head, err := blockNumber(alive[0].client)
	require.NoError(t, err)
	waitForBlock(t, alive, head+5)

	stopNode(1)
	alive = nodes[2:]
	time.Sleep(5 * time.Second) // what was in flight
	frozen, err := blockNumber(alive[0].client)
	require.NoError(t, err)
	time.Sleep(25 * time.Second)
	for i, n := range alive {
		number, err := blockNumber(n.client)
		require.NoError(t, err)
		require.LessOrEqual(t, number, frozen+1, "node %d made blocks without a quorum", i+2)
	}
}

// checkZBFTChain checks the blocks 1 to `blocks` of every node: the same hashes, the digest, the proposer is in the
// committee, and the epoch of the genesis and of the first epoch boundary.
func checkZBFTChain(t *testing.T, nodes []*node, blocks int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	committee := map[common.Address]bool{}
	for _, n := range nodes {
		committee[n.address] = true
	}
	var reference []common.Hash
	for i, n := range nodes {
		client := ethclient.NewClient(n.client)
		for number := int64(0); number <= blocks; number++ {
			header, err := client.HeaderByNumber(ctx, big.NewInt(number))
			require.NoError(t, err)
			if i == 0 {
				reference = append(reference, header.Hash())
			}
			require.Equal(t, reference[number], header.Hash(), "block %d of node %d", number, i)
			if i != 0 {
				continue
			}
			require.Equal(t, types.ZBFTDigest, header.MixDigest, "block %d", number)
			require.Equal(t, int64(1), header.Difficulty.Int64())
			if number == 0 {
				require.NotNil(t, header.Epoch, "the genesis block has the epoch")
				require.Equal(t, len(nodes), header.Epoch.Committee.Len())
				continue
			}
			require.True(t, committee[header.Coinbase], "block %d: the proposer %s is not in the committee", number, header.Coinbase)
			if number == 30 {
				require.NotNil(t, header.Epoch, "block 30 ends the first epoch: it has the next one")
				require.Equal(t, uint64(0), header.Epoch.PreviousEpochBlock.Uint64(), "the previous epoch head of the second epoch is the genesis")
				require.Equal(t, uint64(60), header.Epoch.NextEpochBlock.Uint64())
			}
		}
	}
}

func writeZBFTGenesis(t *testing.T, dir string, nodes []*node) string {
	alloc := map[string]interface{}{}
	var committee []map[string]interface{}
	for _, n := range nodes {
		// the enode has the endpoint of the consensus network (acn) too
		url := enode.AppendConsensusEndpoint("127.0.0.1", fmt.Sprint(n.acnPort),
			enode.NewV4(&n.key.PublicKey, net.ParseIP("127.0.0.1"), n.p2pPort, n.p2pPort).URLv4())
		committee = append(committee, map[string]interface{}{
			"address": n.address.Hex(), "consensusKey": hexutil.Encode(n.blsKey.PublicKey().Marshal()), "enode": url,
		})
		alloc[n.address.Hex()] = map[string]string{"balance": "0x100000000000000000000000000000000"}
	}
	path := filepath.Join(dir, "genesis.json")
	writeJSON(t, path, map[string]interface{}{
		"config": map[string]interface{}{
			"chainId": chainID, "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
			"byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
			"isSmilo": true, "isGas": true, "isGasRefunded": true,
			"zbft": map[string]interface{}{"block-period": 1, "epoch-period": 30, "committee": committee},
		},
		"difficulty": "0x1",
		"gasLimit":   "0x20000000",
		"alloc":      alloc,
	})
	return path
}
