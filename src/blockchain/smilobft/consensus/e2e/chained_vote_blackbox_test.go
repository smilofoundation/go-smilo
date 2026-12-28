//go:build linux
// +build linux

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethclient"
	"go-smilo/src/blockchain/smilobft/params"
)

// votingEngines are the engines whose validators change by votes: the chained ones, Fast-HotStuff and MonadBFT.
var votingEngines = append(append([]chainedBLSEngine{}, chainedBLSEngines...),
	chainedBLSEngine{"fasthotstuff", "fasthotstuff", func(v []common.Address, round uint64) common.Address { return v[round%uint64(len(v))] }, writeFastHotStuffGenesis},
	chainedBLSEngine{"monadbft", "monadbft", func(v []common.Address, view uint64) common.Address { return v[view%uint64(len(v))] }, writeMonadGenesis})

// votesOfHeader is the part of the extra data of a header which the validator votes use: the round (the view of the QC in MonadBFT), the
// vote, the checkpoint, and whether the header has a QC.
func votesOfHeader(engine string, h *types.Header) (round uint64, vote *types.ValidatorVote, checkpoint *types.JolteonCheckpoint, hasQC bool, err error) {
	if engine == "monadbft" {
		e, err := types.ExtractMonadExtra(h)
		if err != nil {
			return 0, nil, nil, false, err
		}
		v := e.VotesView()
		return v.Round, v.Vote, v.Checkpoint, e.QC != nil, nil
	}
	e, err := types.ExtractJolteonExtra(h) // the vote fields are the same in the extra of Fast-HotStuff
	if err != nil {
		return 0, nil, nil, false, err
	}
	return e.Round, e.Vote, e.Checkpoint, e.QC != nil, nil
}

// The validators of the chained engines and of Fast-HotStuff change by votes (validator-vote-block, epoch): with signatures and with
// BLS certificates.
func TestChainedValidatorVotes(t *testing.T) {
	for _, e := range votingEngines {
		for _, bls := range []bool{false, true} {
			e, bls := e, bls
			name := e.name
			if bls {
				name += "-bls"
			}
			t.Run(name, func(t *testing.T) { testChainedValidatorVotes(t, e, bls) })
		}
	}
}

// Five nodes of which four are validators. Three of the four vote the fifth in (at the next checkpoint, an epoch of 8 blocks): the
// certificates need a quorum of the old four and of the five until the checkpoint is committed, and the fifth makes blocks. With one
// of the old four stopped the quorum of five is four, so the chain goes on only if the fifth takes part. They vote it out again
// (the quorum of the four is three), and it makes no more blocks. The stopped one is the first: the votes for a block go to the
// leader of the next round, so the blocks of the validator before a stopped one are never certified, and here that is the fifth,
// which is no one of the three which have to vote.
func testChainedValidatorVotes(t *testing.T, e chainedBLSEngine, bls bool) {
	nw := newNetworkOf(t, 5)
	nodes := nw.nodes
	first, fifth := nodes[:4], nodes[4]
	path := e.genesi(t, nw.dir, first)
	data, err := ioutil.ReadFile(path)
	require.NoError(t, err)
	var genesis map[string]interface{}
	require.NoError(t, json.Unmarshal(data, &genesis))
	cfg := genesis["config"].(map[string]interface{})[e.name].(map[string]interface{})
	cfg["validator-vote-block"], cfg["epoch"] = 1, 8
	if bls {
		keys := map[string]params.BLSKey{}
		for _, n := range first {
			key, proof := blscert.Prove(big.NewInt(chainID), n.address, n.blsKey)
			keys[n.address.Hex()] = params.BLSKey{Key: key, Proof: proof}
		}
		cfg["bls-keys"] = keys
	}
	writeJSON(t, path, genesis)
	nw.startValidators(path, "eth,net,web3,personal,admin,"+e.name)
	for i, n := range nodes {
		for _, other := range nodes[i+1:] {
			connectPeer(t, n, other)
		}
	}
	waitForBlock(t, nodes, 3)

	validatorsOf := func(n *node) []common.Address {
		var out []common.Address
		require.NoError(t, n.client.Call(&out, e.name+"_getValidators", "latest"))
		return out
	}
	var key params.BLSKey
	if bls {
		require.NoError(t, fifth.client.Call(&key, e.name+"_blsKey"))
	}
	propose := func(voters []*node, add bool) {
		for _, n := range voters {
			require.NoError(t, n.client.Call(nil, e.name+"_discard", fifth.address))
			args := []interface{}{fifth.address, add}
			if bls && add {
				args = append(args, key.Key, key.Proof)
			}
			require.NoError(t, n.client.Call(nil, e.name+"_propose", args...))
		}
	}
	// dump says what the nodes know of the votes: the tally, what they propose, and the votes in the last headers
	dump := func(of []*node) {
		for i, n := range of {
			var votes json.RawMessage
			var proposals map[common.Address]bool
			var status json.RawMessage
			_ = n.client.Call(&votes, e.name+"_getVotes", "latest")
			_ = n.client.Call(&proposals, e.name+"_proposals")
			_ = n.client.Call(&status, e.name+"_status")
			t.Logf("node %d: votes %s proposals %v status %s", i, votes, proposals, status)
		}
		head, err := blockNumber(of[0].client)
		if err != nil {
			return
		}
		for number := head - 12; number <= head; number++ {
			h := headerOf(t, of[0], number)
			round, vote, checkpoint, _, err := votesOfHeader(e.name, h)
			if err != nil {
				continue
			}
			t.Logf("block %d: round %d by %s vote %+v checkpoint %+v", number, round, h.Coinbase.Hex()[:8], vote, checkpoint)
		}
	}
	view := first[0] // the node which is asked
	setSize := func(size int) {
		start := time.Now()
		dumped := false
		eventually(t, 2*time.Minute, fmt.Sprintf("%d validators", size), func() error {
			got := len(validatorsOf(view))
			if got != size && !dumped && time.Since(start) > 100*time.Second {
				dumped = true
				dump([]*node{first[1], first[2], first[3], fifth})
			}
			if got != size {
				return fmt.Errorf("%d validators", got)
			}
			return nil
		})
	}
	proposedBy := func(n *node, from uint64) {
		next := from
		eventually(t, 2*time.Minute, "a block of the fifth node", func() error {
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
	waitForBlockAfter(t, nodes, 12)
	require.Len(t, validatorsOf(first[0]), 4, "two of four validators added a fifth")

	propose(first[2:3], true)
	setSize(5)
	head, err := blockNumber(first[0].client)
	require.NoError(t, err)
	proposedBy(first[0], head)
	waitForBlockAfter(t, nodes, 6)
	for _, n := range nodes {
		require.ElementsMatch(t, validatorsOf(first[0]), validatorsOf(n), "every node has the same validators")
	}

	// four of five: with one of the first stopped the new validator is needed for every certificate. In MonadBFT the validator after the
	// stopped one never makes a block (its view comes after the TC of the stopped one's, and a quorum of four of five is every validator
	// which is up: the same with the five validators of the genesis, see TestSilentValidatorOfFive), so the stopped one is the one before the
	// fifth, which has no vote to put in a block.
	stopped := 0
	if e.name == "monadbft" {
		stopped = 3
	}
	nw.stops[len(nodes)+stopped]() // after the vaults, in the order of the nodes
	var running []*node
	for i, n := range first {
		if i != stopped {
			running = append(running, n)
		}
	}
	view = running[0]
	alive := append(append([]*node{}, running...), fifth)
	waitForBlockAfter(t, alive, 12)

	propose(running, false)
	setSize(4)
	head, err = blockNumber(view.client)
	require.NoError(t, err)
	// four validators of which one is stopped: three are a quorum, and the chain goes on without the fifth
	waitForBlockAfter(t, alive, 20)
	last, err := blockNumber(view.client)
	require.NoError(t, err)
	waitForBlockWithin(t, alive, last, 2*time.Minute) // the node which was voted out follows the chain, a block behind
	for number := head + 20; number <= last; number++ {
		header := headerOf(t, view, number)
		require.NotEqual(t, fifth.address, header.Coinbase, "block %d of a validator which was voted out", number)
		_, _, _, hasQC, err := votesOfHeader(e.name, header)
		require.NoError(t, err)
		require.True(t, hasQC)
		// The node which was voted out is a follower: its sync imports a batch of blocks up to the tip, and the engine sets the head back
		// to the block of the highest QC a few milliseconds later (the log of the node says "Shorten chain" every batch). A block of the
		// last two may be canonical on its node for that time only, so it is read until it stays, as on the nodes of the validators.
		eventually(t, 2*time.Minute, fmt.Sprintf("block %d on the node which was voted out", number), func() error {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			theirs, err := ethclient.NewClient(fifth.client).HeaderByNumber(ctx, new(big.Int).SetUint64(number))
			if err != nil {
				return err
			}
			if theirs.Hash() != header.Hash() {
				return fmt.Errorf("block %d is %s on the node which was voted out and %s on the others", number, theirs.Hash().Hex(), header.Hash().Hex())
			}
			return nil
		})
	}
	requireNoEvidence(t, e.name, alive) // validators were added and dropped, a validator was down: nobody signed two things
}
