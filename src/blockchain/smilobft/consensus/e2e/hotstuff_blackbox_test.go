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

	hsCore "go-smilo/src/blockchain/smilobft/consensus/hotstuff/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethclient"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// startHotStuff starts the validators of a HotStuff network on real processes and connects them: they have no discovery.
func startHotStuff(t *testing.T) *network {
	nw := newNetwork(t)
	nw.startValidators(writeHotStuffGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,hotstuff,admin")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			url := enode.NewV4(&other.key.PublicKey, []byte{127, 0, 0, 1}, other.p2pPort, other.p2pPort).URLv4()
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", url))
		}
	}
	return nw
}

// A HotStuff network of four validators produces blocks and processes public and private transactions. Every block has the
// committed seals of a quorum of validators for its hash and the round written in it, and all nodes have the same chain.
func TestHotStuffNetwork(t *testing.T) {
	nw := startHotStuff(t)
	nodes := nw.nodes

	waitForBlock(t, nodes, 3)
	checkTransactions(t, nodes)
	const blocks = 15
	waitForBlock(t, nodes, blocks)
	checkHotStuffChain(t, nodes, blocks)

	// the engine API of the node
	var validators []common.Address
	require.NoError(t, nodes[0].client.Call(&validators, "hotstuff_getValidators", "latest"))
	require.Len(t, validators, len(nodes))
}

// With one validator down (three of four are a quorum) the chain goes on. With two down the quorum is gone and the
// chain stops: it does not make a block with fewer seals.
func TestHotStuffLivenessAndSafety(t *testing.T) {
	nw := startHotStuff(t)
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

// checkHotStuffChain checks the blocks 1 to `blocks` of every node: the same hashes, a quorum of valid seals of validators,
// the proposer is a validator, the validators in the extra data.
func checkHotStuffChain(t *testing.T, nodes []*node, blocks int64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	validators := map[common.Address]bool{}
	for _, n := range nodes {
		validators[n.address] = true
	}
	quorum := hsCore.QuorumSize(len(nodes))

	var reference []common.Hash
	rounds := map[uint32]int{}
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
			require.Equal(t, types.HotStuffDigest, header.MixDigest)
			require.True(t, validators[header.Coinbase], "block %d is proposed by %v", number, header.Coinbase)
			extra, err := types.ExtractQBFTExtra(header)
			require.NoError(t, err)
			require.Len(t, extra.Validators, len(nodes))
			require.Nil(t, extra.Vote)
			signers, err := types.QBFTAddressesOfSeals(header)
			require.NoError(t, err)
			require.GreaterOrEqual(t, len(signers), quorum, "block %d has %d seals", number, len(signers))
			seen := map[common.Address]bool{}
			for _, s := range signers {
				require.True(t, validators[s], "a seal of %v on block %d", s, number)
				require.False(t, seen[s], "a seal of %v twice on block %d", s, number)
				seen[s] = true
			}
			rounds[extra.Round]++
		}
	}
	t.Logf("blocks by the round which committed them: %v", rounds)
}

func writeHotStuffGenesis(t *testing.T, dir string, nodes []*node) string {
	return writeHotStuffGenesisWithTimeout(t, dir, nodes, 2000)
}

// writeHotStuffGenesisWithTimeout is the genesis with the timeout of the first view in milliseconds.
func writeHotStuffGenesisWithTimeout(t *testing.T, dir string, nodes []*node, timeout int, set ...func(map[string]interface{})) string {
	alloc := map[string]interface{}{}
	var validators []common.Address
	for _, n := range nodes {
		validators = append(validators, n.address)
		alloc[n.address.Hex()] = map[string]string{"balance": "0x100000000000000000000000000000000"}
	}
	header := &types.Header{}
	require.NoError(t, types.SetQBFTExtra(header, &types.QBFTExtra{Validators: validators, CommittedSeal: [][]byte{}}))

	engine := map[string]interface{}{"epoch": 30000, "policy": 0, "block-period": 1, "request-timeout": timeout}
	for _, s := range set {
		s(engine)
	}
	path := filepath.Join(dir, "genesis.json")
	writeJSON(t, path, map[string]interface{}{
		"config": map[string]interface{}{
			"chainId": chainID, "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
			"byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
			"isSmilo": true, "isGas": true, "isGasRefunded": true,
			"hotstuff": engine,
		},
		"extraData":  fmt.Sprintf("0x%x", header.Extra),
		"mixHash":    types.HotStuffDigest.Hex(),
		"difficulty": "0x1",
		"gasLimit":   "0x20000000",
		"alloc":      alloc,
	})
	return path
}
