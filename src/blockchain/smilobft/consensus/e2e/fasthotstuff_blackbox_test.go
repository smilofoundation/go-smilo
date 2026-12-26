//go:build linux
// +build linux

package e2e

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethclient"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// startFastHotStuff starts the validators of a FastHotStuff network on real processes and connects them: they have no discovery.
func startFastHotStuff(t *testing.T) *network {
	return startFastHotStuffAPI(t, "eth,net,web3,personal,fasthotstuff,admin")
}

// startFastHotStuffAPI is startFastHotStuff with the RPC APIs the test needs (the restart test adds miner).
func startFastHotStuffAPI(t *testing.T, rpcAPI string) *network {
	nw := newNetwork(t)
	nw.startValidators(writeFastHotStuffGenesis(t, nw.dir, nw.nodes), rpcAPI)
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			url := enode.NewV4(&other.key.PublicKey, []byte{127, 0, 0, 1}, other.p2pPort, other.p2pPort).URLv4()
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", url))
		}
	}
	return nw
}

// A FastHotStuff network of four validators produces blocks and processes public and private transactions. Every block is
// proposed by the leader of its round and carries the QC of its parent, and all nodes have the same chain.
func TestFastHotStuffNetwork(t *testing.T) {
	nw := startFastHotStuff(t)
	nodes := nw.nodes

	waitForBlock(t, nodes, 3)
	checkTransactions(t, nodes)
	const blocks = 15
	waitForBlock(t, nodes, blocks)
	checkFastHotStuffChain(t, nodes, blocks)

	for _, n := range nodes {
		var status struct {
			Validators  []common.Address
			Round       uint64
			HighQCRound uint64
			Committed   uint64
			Running     bool
		}
		require.NoError(t, n.client.Call(&status, "fasthotstuff_status"))
		require.Len(t, status.Validators, len(nodes))
		require.True(t, status.Running)
		require.GreaterOrEqual(t, status.Round, status.HighQCRound)
	}
	// the finalized block is behind the head by the blocks which the 2-chain rule has not committed yet
	var finalized struct{ Number *hexutil.Big }
	require.NoError(t, nodes[0].client.Call(&finalized, "eth_getBlockByNumber", "finalized", false))
	require.NotNil(t, finalized.Number, "the node has a finalized block")
	require.Greater(t, finalized.Number.ToInt().Int64(), int64(5))
	requireNoEvidence(t, "fasthotstuff", nodes) // a healthy chain: nobody signed two things, and every proposal held
}

// With one validator down (three of four are a quorum) the chain goes on, through the rounds which it would have led.
// With two down the quorum is gone and the chain stops: it does not make a block without a QC.
func TestFastHotStuffLivenessAndSafety(t *testing.T) {
	nw := startFastHotStuff(t)
	nodes := nw.nodes
	waitForBlock(t, nodes, 3)

	stopNode := func(i int) { nw.stops[len(nodes)+i]() } // after the vaults, in the order of the nodes
	stopNode(0)
	alive := nodes[1:]
	head, err := blockNumber(alive[0].client)
	require.NoError(t, err)
	waitForBlock(t, alive, head+5)
	requireNoEvidence(t, "fasthotstuff", alive) // the rounds of the stopped validator timed out, with AggQCs: nobody signed two things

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

// checkFastHotStuffChain checks the blocks 1 to `blocks` of every node: the same hashes, the proposer is the leader of the
// round, the QC of the parent holds, and the rounds go up.
func checkFastHotStuffChain(t *testing.T, nodes []*node, blocks int64) {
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
			require.Equal(t, types.FastHotStuffDigest, header.MixDigest)
			extra, err := types.ExtractFastHotStuffExtra(header)
			require.NoError(t, err)
			require.Greater(t, extra.Round, last, "the rounds go up")
			t.Logf("block %d: round %d, time %d, TC %v", number, extra.Round, header.Time, extra.TC != nil)
			last = extra.Round
			require.Equal(t, validators[extra.Round%uint64(len(validators))], header.Coinbase, "block %d: the leader of round %d", number, extra.Round)
			signer, err := types.FastHotStuffSigner(header)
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

func writeFastHotStuffGenesis(t *testing.T, dir string, nodes []*node) string {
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
			"fasthotstuff": map[string]interface{}{"validators": validators, "block-period": 1, "round-timeout": 1500},
		},
		"extraData":  fmt.Sprintf("0x%x", make([]byte, types.BFTExtraVanity)),
		"mixHash":    types.FastHotStuffDigest.Hex(),
		"difficulty": "0x1",
		"gasLimit":   "0x20000000",
		"alloc":      alloc,
	})
	return path
}

// A validator which is stopped and started again goes on from its safety data, and a partition which leaves no side a quorum stops the chain
// and, healed, lets it go on (#212, the local network checks of the test plan: restart, partition and heal). In the 2 + 2 split no side has
// three of four, so no block is made; in a 1 + 3 split the three go on and the one comes back to the chain when it is connected again.
// Nobody signed two things in all this: no evidence.
func TestFastHotStuffRestartAndPartition(t *testing.T) {
	nw := startFastHotStuffAPI(t, "eth,net,web3,personal,fasthotstuff,admin,miner")
	nodes := nw.nodes
	waitForBlock(t, nodes, 6)

	cut := func(a, b *node) {
		var removed bool
		require.NoError(t, a.client.Call(&removed, "admin_removePeer", enodeOf(b)))
		require.NoError(t, b.client.Call(&removed, "admin_removePeer", enodeOf(a)))
	}
	join := func(a, b *node) {
		var added bool
		require.NoError(t, a.client.Call(&added, "admin_addPeer", enodeOf(b)))
	}
	heads := func(of []*node) []uint64 {
		out := make([]uint64, len(of))
		for i, n := range of {
			number, err := blockNumber(n.client)
			require.NoError(t, err)
			out[i] = number
		}
		return out
	}
	waitCut := func(sides [][]*node) {
		for si, side := range sides {
			for _, n := range side {
				n := n
				eventually(t, 30*time.Second, "the partition", func() error {
					var peers []struct{ ID string }
					if err := n.client.Call(&peers, "admin_peers"); err != nil {
						return err
					}
					for oi, other := range sides {
						if oi == si {
							continue
						}
						for _, o := range other {
							for _, p := range peers {
								if p.ID == enode.PubkeyToIDV4(&o.key.PublicKey).String() {
									// a dial which was on its way when the static node was removed can still connect: remove it again
									var removed bool
									_ = n.client.Call(&removed, "admin_removePeer", enodeOf(o))
									return fmt.Errorf("node %s is still a peer of %s of the other side", n.address.Hex(), o.address.Hex())
								}
							}
						}
					}
					return nil
				})
			}
		}
	}

	// 2 + 2: no side has a quorum: the chain stops on every node, and goes on when the sides are joined again
	sides := [][]*node{nodes[:2], nodes[2:]}
	for _, a := range sides[0] {
		for _, b := range sides[1] {
			cut(a, b)
		}
	}
	waitCut(sides)
	time.Sleep(6 * time.Second) // what was in flight
	frozen := heads(nodes)
	time.Sleep(20 * time.Second)
	for i, number := range heads(nodes) {
		require.Equal(t, frozen[i], number, "node %d made a block in a half without a quorum", i)
	}
	for _, a := range sides[0] {
		for _, b := range sides[1] {
			join(a, b)
		}
	}
	top := frozen[0]
	for _, f := range frozen {
		if f > top {
			top = f
		}
	}
	waitForBlockWithin(t, nodes, top+8, 3*time.Minute)

	// 1 + 3: the three have a quorum and go on; the one alone does not, and catches up when it is connected again
	alone := nodes[3]
	for _, other := range nodes[:3] {
		cut(alone, other)
	}
	waitCut([][]*node{{alone}, nodes[:3]})
	before, err := blockNumber(nodes[0].client)
	require.NoError(t, err)
	waitForBlockWithin(t, nodes[:3], before+6, 3*time.Minute)
	for _, other := range nodes[:3] {
		join(alone, other)
	}
	newHead, err := blockNumber(nodes[0].client)
	require.NoError(t, err)
	waitForBlockWithin(t, nodes, newHead+4, 3*time.Minute)

	// a restart of node 0: it goes on from its safety data and takes part again
	n := nodes[0]
	nw.nodeGeth, nw.nodeEnv = nil, nil
	n.gethArgs = slices.DeleteFunc(slices.Clone(n.gethArgs), func(a string) bool { return a == "--mine" })
	nw.restartGeth(0, nw.genesisFile)
	for _, other := range nodes[1:] {
		connectPeer(t, n, other)
	}
	eventually(t, 30*time.Second, "node 0 is connected again", func() error {
		var connected []interface{}
		if err := n.client.Call(&connected, "admin_peers"); err != nil {
			return err
		}
		if len(connected) < len(nodes)-1 {
			return errors.New("not yet")
		}
		return nil
	})
	require.NoError(t, n.client.Call(nil, "miner_start", 1))
	restartHead, err := blockNumber(nodes[1].client)
	require.NoError(t, err)
	waitForBlockWithin(t, nodes, restartHead+8, 3*time.Minute)

	checkFastHotStuffChain(t, nodes, int64(restartHead)+4)
	requireNoEvidence(t, "fasthotstuff", nodes) // a stop, a partition and a restart are no fault
}
