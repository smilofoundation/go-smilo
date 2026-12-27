//go:build linux
// +build linux

package e2e

import (
	"fmt"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

func TestHotStuffValidatorVote(t *testing.T) {
	testValidatorVote(t, "hotstuff", writeHotStuffGenesisWithTimeout, false)
}

func TestQBFTValidatorVote(t *testing.T) {
	testValidatorVote(t, "qbft", writeQBFTGenesisWithTimeout, false)
}

// The same on a HotStuff chain which switches to BLS certificates at block 5: the fifth validator comes with the BLS key
// which its node reports.
func TestHotStuffBLSValidatorVote(t *testing.T) {
	testValidatorVote(t, "hotstuff", writeHotStuffGenesisWithTimeout, true)
}

// blsBlock is the first block with BLS certificates in the test with them.
const blsBlock = 5

// Five nodes of which four are validators. The validators vote the fifth in: it then makes blocks and the quorum is four
// of five, so the chain goes on with one of the old validators stopped. They vote it out again, and it makes no more.
func testValidatorVote(t *testing.T, engine string,
	writeGenesis func(*testing.T, string, []*node, int, ...func(map[string]interface{})) string, bls bool) {
	nw := newNetworkOf(t, 5)
	nodes := nw.nodes
	first, fifth := nodes[:4], nodes[4]
	genesis := writeGenesis(t, nw.dir, first, 2000, func(cfg map[string]interface{}) {
		cfg["validator-vote-block"] = 1
		if !bls {
			return
		}
		keys := map[string]params.BLSKey{}
		for _, n := range first {
			key, proof := blscert.Prove(big.NewInt(chainID), n.address, n.blsKey)
			keys[n.address.Hex()] = params.BLSKey{Key: key, Proof: proof}
		}
		cfg["bls-block"], cfg["bls-keys"] = blsBlock, keys
	})
	nw.startValidators(genesis, "eth,net,web3,personal,admin,"+engine)
	for i, n := range nodes {
		for _, other := range nodes[i+1:] {
			connectPeer(t, n, other)
		}
	}
	waitForBlock(t, nodes, 3)

	validatorsOf := func(n *node) []common.Address {
		var out []common.Address
		require.NoError(t, n.client.Call(&out, engine+"_getValidators", "latest"))
		return out
	}
	var key params.BLSKey
	if bls {
		waitForBlock(t, nodes, blsBlock+3)
		require.NoError(t, fifth.client.Call(&key, "hotstuff_blsKey"))
		require.Equal(t, types.HotStuffBLSDigest, headerOf(t, first[0], blsBlock).MixDigest)
		require.Equal(t, types.HotStuffDigest, headerOf(t, first[0], blsBlock-1).MixDigest)
	}
	propose := func(voters []*node, add bool) {
		for _, n := range voters {
			require.NoError(t, n.client.Call(nil, engine+"_discard", fifth.address))
			args := []interface{}{fifth.address, add}
			if bls && add {
				args = append(args, key.Key, key.Proof)
			}
			require.NoError(t, n.client.Call(nil, engine+"_propose", args...))
		}
	}
	setSize := func(size int) {
		eventually(t, 90*time.Second, fmt.Sprintf("%d validators", size), func() error {
			if got := len(validatorsOf(first[0])); got != size {
				return fmt.Errorf("%d validators", got)
			}
			return nil
		})
	}
	// the block after which a condition holds for some block of the node
	proposedBy := func(n *node, from uint64) {
		next := from
		eventually(t, 90*time.Second, "a block of the fifth node", func() error {
			head, err := blockNumber(n.client)
			if err != nil {
				return err
			}
			for ; next <= head; next++ {
				if headerOf(t, n, next).Coinbase == fifth.address {
					return nil
				}
			}
			return fmt.Errorf("none up to block %d", head)
		})
	}

	require.Len(t, validatorsOf(first[0]), 4)
	propose(first[:2], true)
	waitForBlockAfter(t, nodes, 6)
	require.Len(t, validatorsOf(first[0]), 4, "two of four validators added a fifth")

	propose(first[2:3], true)
	setSize(5)
	head, err := blockNumber(first[0].client)
	require.NoError(t, err)
	proposedBy(first[0], head)

	// four of five: with one of the first stopped the new validator is needed
	nw.stops[len(nodes)+1]() // after the vaults, in the order of the nodes
	alive := []*node{first[0], first[2], first[3], fifth}
	waitForBlockAfter(t, alive, 5)

	propose([]*node{first[0], first[2], first[3]}, false)
	setSize(4)
	head, err = blockNumber(first[0].client)
	require.NoError(t, err)
	// with four validators of which one is stopped three are a quorum: the chain goes on without the fifth
	waitForBlockAfter(t, alive, 9)
	last, err := blockNumber(first[0].client)
	require.NoError(t, err)
	// the first node can be a block ahead of the one which was voted out by now: wait until every node has the last block
	waitForBlockWithin(t, alive, last, 2*time.Minute)
	for number := head + 2; number <= last; number++ {
		header := headerOf(t, first[0], number)
		require.NotEqual(t, fifth.address, header.Coinbase, "block %d of a validator which was voted out", number)
		var signers []common.Address
		if bls {
			extra, err := types.ExtractBLSExtra(header)
			require.NoError(t, err)
			before, err := types.ReadHeaderValidators(headerOf(t, first[0], number-1))
			require.NoError(t, err)
			set, err := blscert.Signers(len(before.Validators), extra.Signers)
			require.NoError(t, err)
			require.GreaterOrEqual(t, len(set), 3, "block %d", number)
			for _, i := range set {
				signers = append(signers, before.Validators[i])
			}
		} else {
			signers, err = types.QBFTAddressesOfSeals(header)
			require.NoError(t, err)
		}
		require.NotContains(t, signers, fifth.address, "a seal of a validator which was voted out on block %d", number)
		require.Equal(t, header.Hash(), headerOf(t, fifth, number).Hash(), "the node which was voted out follows the chain")
	}
}

// waitForBlockAfter waits until every node has `more` blocks above the head of the first one now.
func waitForBlockAfter(t *testing.T, nodes []*node, more uint64) {
	t.Helper()
	head, err := blockNumber(nodes[0].client)
	require.NoError(t, err)
	waitForBlockWithin(t, nodes, head+more, 3*time.Minute)
}
