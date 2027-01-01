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

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/consensus/jcert"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethclient"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

type chainedBLSEngine struct {
	name   string // the genesis key and the RPC namespace
	label  string // the label of the domain of the signatures
	leader func(validators []common.Address, round uint64) common.Address
	genesi func(t *testing.T, dir string, nodes []*node) string
}

var chainedBLSEngines = []chainedBLSEngine{
	{"chainedhotstuff", "chainedhotstuff", types.ChainedHotStuffLeader, writeChainedHotStuffGenesis},
	{"jolteon", "jolteon", func(v []common.Address, round uint64) common.Address { return v[round%uint64(len(v))] }, writeJolteonGenesis},
}

// startChainedBLS starts four validators of the engine on real processes with the "bls-keys" of the genesis: the QC and the TC
// of every block are aggregates.
func startChainedBLS(t *testing.T, e chainedBLSEngine) (*network, map[common.Address]params.BLSKey) {
	nw := newNetwork(t)
	path := e.genesi(t, nw.dir, nw.nodes)
	data, err := ioutil.ReadFile(path)
	require.NoError(t, err)
	var genesis map[string]interface{}
	require.NoError(t, json.Unmarshal(data, &genesis))
	keys := map[string]params.BLSKey{}
	bls := map[common.Address]params.BLSKey{}
	for _, n := range nw.nodes {
		key, proof := blscert.Prove(big.NewInt(chainID), n.address, n.blsKey)
		keys[n.address.Hex()] = params.BLSKey{Key: key, Proof: proof}
		bls[n.address] = params.BLSKey{Key: key, Proof: proof}
	}
	genesis["config"].(map[string]interface{})[e.name].(map[string]interface{})["bls-keys"] = keys
	writeJSON(t, path, genesis)
	nw.startValidators(path, "eth,net,web3,personal,"+e.name+",admin")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			url := enode.NewV4(&other.key.PublicKey, []byte{127, 0, 0, 1}, other.p2pPort, other.p2pPort).URLv4()
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", url))
		}
	}
	return nw, bls
}

// checkBLSChain checks the blocks 2 to `blocks` of every node: the same chain, the QC of the parent is one aggregate which
// holds, a TC is made of groups which hold, and no certificate has a signature of the other form. It returns the number of
// blocks proposed after a TC.
func checkChainedBLSChain(t *testing.T, e chainedBLSEngine, all, nodes []*node, bls map[common.Address]params.BLSKey, from, blocks int64) (withTC int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var validators []common.Address
	for _, n := range all {
		validators = append(validators, n.address)
	}
	var reference []common.Hash
	for i, n := range nodes {
		client := ethclient.NewClient(n.client)
		genesis, err := client.HeaderByNumber(ctx, big.NewInt(0))
		require.NoError(t, err)
		certs, err := jcert.New(validators, genesis.Hash(), e.label, big.NewInt(chainID), bls, common.Address{}, nil)
		require.NoError(t, err)
		require.True(t, certs.BLS())
		var last uint64
		for number := from; number <= blocks; number++ {
			header, err := client.HeaderByNumber(ctx, big.NewInt(number))
			require.NoError(t, err)
			if i == 0 {
				reference = append(reference, header.Hash())
			}
			require.Equal(t, reference[number-from], header.Hash(), "block %d of node %d", number, i)
			extra, err := types.ExtractJolteonExtra(header)
			require.NoError(t, err)
			require.Greater(t, extra.Round, last, "the rounds go up")
			last = extra.Round
			require.Equal(t, e.leader(validators, extra.Round), header.Coinbase, "block %d: the leader of round %d", number, extra.Round)
			signer, err := types.JolteonSigner(header)
			require.NoError(t, err)
			require.Equal(t, header.Coinbase, signer, "the proposer seal stays a signature of the validator")
			require.Equal(t, header.ParentHash, extra.QC.Hash)
			if number > 1 {
				require.Empty(t, extra.QC.Sigs, "block %d: signatures in the QC of a chain of aggregates", number)
				require.NoError(t, certs.VerifyQC(extra.QC), "the QC of block %d", number)
				if i == 0 {
					t.Logf("block %d: round %d, QC of %d bytes of aggregate and %d of signers", number, extra.Round, len(extra.QC.Agg), len(extra.QC.Signers))
				}
			}
			if extra.TC != nil {
				require.Empty(t, extra.TC.Entries)
				require.NoError(t, certs.VerifyTC(extra.TC), "the TC of block %d", number)
				if i == 0 {
					withTC++
				}
			}
		}
	}
	return withTC
}

// A network of four validators with BLS certificates makes blocks, takes public and private transactions, and shows its BLS key on
// the RPC which is the one of the genesis. With one validator down (a quorum of three) the chain goes on through TCs of groups; with
// two down it stops.
func TestChainedBLSNetwork(t *testing.T) {
	for _, e := range chainedBLSEngines {
		e := e
		t.Run(e.name, func(t *testing.T) {
			nw, bls := startChainedBLS(t, e)
			nodes := nw.nodes
			waitForBlock(t, nodes, 3)
			checkTransactions(t, nodes)
			waitForBlock(t, nodes, 15)
			checkChainedBLSChain(t, e, nodes, nodes, bls, 1, 15)

			for _, n := range nodes {
				var key struct {
					Address common.Address
					Key     string
					Proof   string
				}
				require.NoError(t, n.client.Call(&key, e.name+"_blsKey"))
				assert.Equal(t, n.address, key.Address)
				assert.Equal(t, "0x"+common.Bytes2Hex(bls[n.address].Key), key.Key)
				assert.Equal(t, "0x"+common.Bytes2Hex(bls[n.address].Proof), key.Proof)
			}

			stopNode := func(i int) { nw.stops[len(nodes)+i]() }
			stopNode(0)
			alive := nodes[1:]
			head, err := blockNumber(alive[0].client)
			require.NoError(t, err)
			started := time.Now()
			// the rounds of the validator which is down wait for their timers, one after the other: 76 s (fasthotstuff) and 48-60 s (jolteon,
			// chainedhotstuff) on a quiet machine, so the 90 s of waitForBlock were not enough on a loaded one (docs/flakes.md)
			waitForBlockWithin(t, alive, head+12, 5*time.Minute)
			t.Logf("12 blocks with one validator down took %v", time.Since(started).Round(time.Second))
			withTC := checkChainedBLSChain(t, e, nodes, alive, bls, int64(head)+1, int64(head)+12)
			require.Greater(t, withTC, 0, "the rounds of the validator which is down went by a TC")
			requireNoEvidence(t, e.name, alive)

			stopNode(1)
			alive = nodes[2:]
			time.Sleep(3 * time.Second)
			frozen, err := blockNumber(alive[0].client)
			require.NoError(t, err)
			time.Sleep(20 * time.Second)
			for i, n := range alive {
				number, err := blockNumber(n.client)
				require.NoError(t, err)
				require.LessOrEqual(t, number, frozen+1, "node %d made blocks without a quorum", i+2)
			}
		})
	}
}
