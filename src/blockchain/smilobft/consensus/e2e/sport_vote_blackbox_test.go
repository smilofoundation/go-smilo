//go:build linux
// +build linux

package e2e

import (
	"fmt"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// sportSnapshot is what smilobft_getSnapshot says of the validators and of the votes which are not decided yet.
type sportSnapshot struct {
	Number    uint64                   `json:"number"`
	Fullnodes []common.Address         `json:"fullnodes"`
	Tally     map[common.Address]tally `json:"tally"`
}

type tally struct {
	Authorize bool
	Votes     int
}

func sportSnapshotOf(t *testing.T, n *node) sportSnapshot {
	t.Helper()
	var snap sportSnapshot
	require.NoError(t, n.client.Call(&snap, "smilobft_getSnapshot", nil))
	return snap
}

func connectSport(t *testing.T, nodes []*node) {
	for i, n := range nodes {
		for _, other := range nodes[i+1:] {
			url := enode.NewV4(&other.key.PublicKey, []byte{127, 0, 0, 1}, other.p2pPort, other.p2pPort).URLv4()
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", url))
		}
	}
}

// blocksBy counts the blocks from..to of the chain whose coinbase is the address (a block without a vote has its proposer's own
// address as coinbase).
func blocksBy(t *testing.T, n *node, who common.Address, from, to uint64) int {
	t.Helper()
	count := 0
	for number := from; number <= to; number++ {
		var block struct {
			Miner common.Address `json:"miner"`
		}
		require.NoError(t, n.client.Call(&block, "eth_getBlockByNumber", hexutil.Uint64(number), false))
		if block.Miner == who {
			count++
		}
	}
	return count
}

// A validator which proposes blocks without a vote does not vote itself out (#300). The coinbase of its block is its own address,
// and the nonce of a block without a vote is the same as the nonce of a vote to drop: every block was read as a vote to drop the
// proposer. A chain of one validator ended with its first block.
func TestSportAValidatorDoesNotVoteItselfOut(t *testing.T) {
	nw := newNetworkOf(t, 1)
	nw.startValidators(writeSportGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,smilobft,sport,admin")
	nodes := nw.nodes
	waitForBlock(t, nodes, 12)

	snap := sportSnapshotOf(t, nodes[0])
	require.Equal(t, []common.Address{nodes[0].address}, snap.Fullnodes, "the only validator is still a validator at block %d", snap.Number)
	require.Empty(t, snap.Tally, "nothing is voted on")
	require.Equal(t, 12, blocksBy(t, nodes[0], nodes[0].address, 1, 12), "all blocks are the validator's, with its own address as coinbase")
}

// The threshold of a drop vote is the votes of others. Of four validators two vote to drop D while D proposes blocks without a vote:
// D stays (two of four is not more than half), and the third vote removes it. Before, the blocks of D were a third vote for its own
// removal and two votes were enough.
func TestSportADropVoteNeedsTheVotesOfOthers(t *testing.T) {
	nw := newNetwork(t)
	nw.startValidators(writeSportGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,smilobft,sport,admin")
	nodes := nw.nodes
	connectSport(t, nodes)
	waitForBlock(t, nodes, 3)
	d := nodes[3].address

	for _, i := range []int{0, 1} {
		require.NoError(t, nodes[i].client.Call(nil, "smilobft_propose", d, false))
	}
	// the votes are in the headers of the blocks of nodes 0 and 1, and D proposes in between
	var snap sportSnapshot
	eventually(t, 120*time.Second, "two votes against D in the tally", func() error {
		snap = sportSnapshotOf(t, nodes[2])
		if snap.Tally[d].Votes < 2 {
			return fmt.Errorf("the tally of D is %+v at block %d", snap.Tally[d], snap.Number)
		}
		return nil
	})
	start := snap.Number
	waitForBlock(t, nodes, start+12)
	snap = sportSnapshotOf(t, nodes[2])
	require.Len(t, snap.Fullnodes, 4, "D is still a validator with two votes against it, at block %d", snap.Number)
	require.Equal(t, 2, snap.Tally[d].Votes, "the blocks of D are not votes")
	require.True(t, blocksBy(t, nodes[2], d, start, snap.Number) > 0, "D proposed blocks in the window")

	// the third vote removes it
	require.NoError(t, nodes[2].client.Call(nil, "smilobft_propose", d, false))
	eventually(t, 120*time.Second, "D is removed", func() error {
		snap = sportSnapshotOf(t, nodes[0])
		if len(snap.Fullnodes) != 3 {
			return fmt.Errorf("%d validators at block %d", len(snap.Fullnodes), snap.Number)
		}
		return nil
	})
	require.NotContains(t, snap.Fullnodes, d)
	height := snap.Number
	waitForBlock(t, nodes[:3], height+6)
}
