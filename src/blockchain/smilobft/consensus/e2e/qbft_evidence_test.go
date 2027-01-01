//go:build linux
// +build linux

package e2e

import (
	"fmt"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	qbftBackend "go-smilo/src/blockchain/smilobft/consensus/qbft/backend"
	qbftCore "go-smilo/src/blockchain/smilobft/consensus/qbft/core"
)

// Node 0 runs a geth which, in every round it signs in, sends a second PRE-PREPARE, PREPARE and COMMIT about another block.
// The other three keep a record of each kind, show it over RPC (qbft_getEvidence, qbft_getEvidenceById), the record checks on
// every node (qbft_checkEvidence), it names only node 0, and the chain goes on (three honest validators of four are a quorum).
func TestQBFTEquivocationEvidence(t *testing.T) {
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
			return []string{"QBFT_EQUIVOCATE=proposal,prepare,commit"}
		}
		return nil
	}
	nw.startValidators(writeQBFTGenesisWithTimeout(t, nw.dir, nw.nodes, 2000), "eth,net,web3,personal,qbft,admin,miner")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			connectPeer(t, n, other)
		}
	}

	kinds := func(n *node) (map[string]bool, error) {
		var list []qbftBackend.EvidenceSummary
		if err := n.client.Call(&list, "qbft_getEvidence"); err != nil {
			return nil, err
		}
		got := map[string]bool{}
		for _, s := range list {
			got[s.Kind] = true
		}
		return got, nil
	}
	eventually(t, 3*time.Minute, "every honest node keeps a record of each kind", func() error {
		for i, n := range nw.nodes[1:] {
			got, err := kinds(n)
			if err != nil {
				return err
			}
			for _, k := range []string{qbftCore.EvidenceProposal, qbftCore.EvidencePrepare, qbftCore.EvidenceCommit} {
				if !got[k] {
					return fmt.Errorf("node %d has no %s record yet", i+1, k)
				}
			}
		}
		return nil
	})
	for i, n := range nw.nodes[1:] {
		var list []qbftBackend.EvidenceSummary
		require.NoError(t, n.client.Call(&list, "qbft_getEvidence"))
		for _, s := range list {
			require.Equal(t, nw.nodes[0].address, s.Validator, "node %d: %+v", i+1, s)
			var e qbftCore.Evidence
			require.NoError(t, n.client.Call(&e, "qbft_getEvidenceById", s.ID))
			require.Equal(t, s.Digests, e.Digests)
			require.Equal(t, s.Size, e.Size())
			// the record checks on this node and on every other one: it needs nothing but the chain
			for _, other := range nw.nodes[1:] {
				var res interface{}
				require.NoError(t, other.client.Call(&res, "qbft_checkEvidence", e), "%s of height %d", s.Kind, s.Number)
			}
			// and not with another name on it
			bad := e
			bad.Validator = common.Address{1}
			require.Error(t, n.client.Call(new(interface{}), "qbft_checkEvidence", bad))
		}
	}
	head, err := blockNumber(nw.nodes[1].client)
	require.NoError(t, err)
	waitForBlock(t, nw.nodes[1:], head+8)
}
