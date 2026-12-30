//go:build linux
// +build linux

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"math/big"
	"os/exec"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/consensus/monadcert"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethclient"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

// startMonadBLS starts four validators of MonadBFT on real processes with the "bls-keys" of the genesis: the QC of every block is an
// aggregate.
func startMonadBLS(t *testing.T) (*network, map[common.Address]params.BLSKey) {
	nw := newNetwork(t)
	path := writeMonadGenesis(t, nw.dir, nw.nodes)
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
	genesis["config"].(map[string]interface{})["monadbft"].(map[string]interface{})["bls-keys"] = keys
	writeJSON(t, path, genesis)
	nw.startValidators(path, "eth,net,web3,personal,monadbft,admin")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			url := enode.NewV4(&other.key.PublicKey, []byte{127, 0, 0, 1}, other.p2pPort, other.p2pPort).URLv4()
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", url))
		}
	}
	return nw, bls
}

// checkMonadBLSChain checks the blocks from..blocks of every node of `nodes`: the same chain, the QC of the parent is one aggregate which
// holds (against the keys of the genesis, checked here and not by the node), the proposer seal stays a signature of the validator, and no
// certificate has a signature of the other form.
func checkMonadBLSChain(t *testing.T, all, nodes []*node, bls map[common.Address]params.BLSKey, from, blocks int64) {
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
		certs, err := monadcert.New(validators, genesis.Hash(), big.NewInt(chainID), bls, common.Address{}, nil)
		require.NoError(t, err)
		chain := types.MonadChain{Validators: validators, Genesis: genesis.Hash(), Certs: certs}
		var last uint64
		for number := from; number <= blocks; number++ {
			header, err := client.HeaderByNumber(ctx, big.NewInt(number))
			require.NoError(t, err)
			if i == 0 {
				reference = append(reference, header.Hash())
			}
			require.Equal(t, reference[number-from], header.Hash(), "block %d of node %d", number, i)
			extra, err := types.CanonicalMonadExtra(header)
			require.NoError(t, err)
			require.Greater(t, extra.BlockView, last, "the views go up")
			last = extra.BlockView
			require.Equal(t, validators[extra.BlockView%uint64(len(validators))], header.Coinbase, "block %d: the leader of view %d", number, extra.BlockView)
			signer, err := types.MonadSigner(header)
			require.NoError(t, err)
			require.Equal(t, header.Coinbase, signer, "the proposer seal stays a signature of the validator")
			require.Equal(t, header.ParentHash, extra.QC.BlockHash)
			if extra.QC.View > 0 {
				require.Empty(t, extra.QC.Sigs, "block %d: signatures in the QC of a chain of aggregates", number)
				require.NoError(t, chain.VerifyQC(extra.QC), "the QC of block %d", number)
				if i == 0 {
					t.Logf("block %d: view %d, QC of view %d with %d bytes of aggregate and %d of signers", number, extra.BlockView, extra.QC.View, len(extra.QC.Agg), len(extra.QC.Signers))
				}
			} else {
				require.True(t, extra.QC.IsGenesis(genesis.Hash()))
			}
		}
	}
}

// A network of four validators with BLS certificates makes blocks, takes public and private transactions, and shows its BLS key on the
// RPC, which is the one of the genesis. With one validator down (a quorum of three) the chain goes on through the views which time out
// (their TCs are made of groups, and checked by the others); with two down it stops.
func TestMonadBFTBLSNetwork(t *testing.T) {
	nw, bls := startMonadBLS(t)
	nodes := nw.nodes
	waitForBlock(t, nodes, 3)
	checkTransactions(t, nodes)
	waitForBlock(t, nodes, 15)
	checkMonadBLSChain(t, nodes, nodes, bls, 1, 15)

	for _, n := range nodes {
		var key struct {
			Address common.Address
			Key     string
			Proof   string
		}
		require.NoError(t, n.client.Call(&key, "monadbft_blsKey"))
		assert.Equal(t, n.address, key.Address)
		assert.Equal(t, "0x"+common.Bytes2Hex(bls[n.address].Key), key.Key)
		assert.Equal(t, "0x"+common.Bytes2Hex(bls[n.address].Proof), key.Proof)
		var status struct {
			Running bool
			View    uint64
		}
		require.NoError(t, n.client.Call(&status, "monadbft_status"))
		require.True(t, status.Running)
	}
	// the console object of the engine (v1.17.11.48): geth attach, on the first node, the status and the key
	out, err := exec.Command(nw.geth, "attach", "--exec", "monadbft.blsKey().key + ' ' + monadbft.status().running", fmt.Sprintf("http://127.0.0.1:%d", nodes[0].rpcPort)).CombinedOutput()
	require.NoError(t, err, string(out))
	assert.Contains(t, string(out), "0x"+common.Bytes2Hex(bls[nodes[0].address].Key)+" true")

	stopNode := func(i int) { nw.stops[len(nodes)+i]() }
	stopNode(0)
	alive := nodes[1:]
	head, err := blockNumber(alive[0].client)
	require.NoError(t, err)
	started := time.Now()
	waitForBlock(t, alive, head+12)
	t.Logf("12 blocks with one validator down took %v", time.Since(started).Round(time.Second))
	checkMonadBLSChain(t, nodes, alive, bls, int64(head)+1, int64(head)+12)
	requireNoEvidence(t, "monadbft", alive) // TCs of groups of aggregates, and every proposal held: nobody is named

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
}
