package e2e

import (
	"fmt"
	"math/big"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	hsCore "go-smilo/src/blockchain/smilobft/consensus/hotstuff/core"
	"go-smilo/src/blockchain/smilobft/params"
)

// Node 0 runs a geth which proposes two blocks in every view it leads. The others keep the proof and show it over RPC,
// name only node 0, and the chain goes on.
func TestHotStuffEquivocationEvidence(t *testing.T) {
	nw := newNetwork(t)
	faulty := filepath.Join(nw.dir, "geth-faulty")
	cmd := exec.Command("go", "build", "-tags", "faulty", "-o", faulty, "./src/blockchain/smilobft/cmd/geth")
	cmd.Dir = nw.root
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	nw.nodeGeth = func(i int) string {
		if i == 0 {
			return faulty
		}
		return ""
	}
	nw.nodeEnv = func(i int) []string {
		if i == 0 {
			return []string{"HOTSTUFF_EQUIVOCATE=1"}
		}
		return nil
	}
	genesis := writeHotStuffGenesisWithTimeout(t, nw.dir, nw.nodes, 2000, func(cfg map[string]interface{}) {
		keys := map[string]params.BLSKey{}
		for _, n := range nw.nodes {
			key, proof := blscert.Prove(big.NewInt(chainID), n.address, n.blsKey)
			keys[n.address.Hex()] = params.BLSKey{Key: key, Proof: proof}
		}
		cfg["bls-block"], cfg["bls-keys"] = 1, keys
	})
	nw.startValidators(genesis, "eth,net,web3,personal,hotstuff,admin,miner")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			connectPeer(t, n, other)
		}
	}

	var proof []*hsCore.Evidence
	eventually(t, 2*time.Minute, "a node keeps the proof", func() error {
		for _, n := range nw.nodes[1:] {
			if err := n.client.Call(&proof, "hotstuff_getEvidence"); err != nil {
				return err
			}
			if len(proof) > 0 {
				return nil
			}
		}
		return fmt.Errorf("none yet")
	})
	for _, n := range nw.nodes[1:] {
		var all []*hsCore.Evidence
		require.NoError(t, n.client.Call(&all, "hotstuff_getEvidence"))
		for _, e := range all {
			require.Equal(t, hsCore.EvidenceProposal, e.Kind)
			require.Len(t, e.Validators, 1)
			require.Equal(t, nw.nodes[0].address, e.Validators[0])
		}
	}
	head, err := blockNumber(nw.nodes[1].client)
	require.NoError(t, err)
	waitForBlock(t, nw.nodes[1:], head+8)
}
