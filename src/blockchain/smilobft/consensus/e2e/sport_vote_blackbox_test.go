//go:build linux
// +build linux

package e2e

import (
	"context"
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethclient"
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

// blocksBy counts the blocks from..to of the chain whose coinbase is the address. A block without a vote has its proposer's own
// address as coinbase, and a block with a vote has the target of the vote: it is not the count of the blocks of a proposer.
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

// blocksProposedBy counts the blocks from..to which the address signed.
func blocksProposedBy(t *testing.T, n *node, who common.Address, from, to uint64) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client := ethclient.NewClient(n.client)
	count := 0
	for number := from; number <= to; number++ {
		header, err := client.HeaderByNumber(ctx, new(big.Int).SetUint64(number))
		require.NoError(t, err)
		extra, err := types.ExtractSportExtra(header)
		require.NoError(t, err)
		sealHash, err := rlp.EncodeToBytes(types.SportFilteredHeader(header, false))
		require.NoError(t, err)
		key, err := crypto.SigToPub(crypto.Keccak256(crypto.Keccak256(sealHash)), extra.Seal)
		require.NoError(t, err)
		if crypto.PubkeyToAddress(*key) == who {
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
	// the proposers are drawn: go on until D has signed a block, and at least 12 blocks in all
	start := snap.Number
	proposed := 0
	for height := start + 6; ; height += 6 {
		require.True(t, height <= start+120, "D signed no block in %d blocks", height-start)
		waitForBlock(t, nodes, height)
		snap = sportSnapshotOf(t, nodes[2])
		require.Len(t, snap.Fullnodes, 4, "D is still a validator with two votes against it (block %d)", snap.Number)
		proposed = blocksProposedBy(t, nodes[2], d, start, snap.Number)
		t.Logf("blocks %d..%d: %d signed by D, tally of D %+v", start, snap.Number, proposed, snap.Tally[d])
		if proposed > 0 && snap.Number >= start+12 {
			break
		}
	}
	require.Len(t, snap.Fullnodes, 4, "D is still a validator with two votes against it, after %d blocks of its own (block %d)", proposed, snap.Number)
	require.Equal(t, 2, snap.Tally[d].Votes, "the blocks of D are not votes")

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
