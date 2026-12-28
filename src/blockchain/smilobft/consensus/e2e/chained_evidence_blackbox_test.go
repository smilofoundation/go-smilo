//go:build linux
// +build linux

package e2e

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/jevid"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// Node 0 runs a geth (built with the tag faulty) whose leader seals a second block of its round, sends both and votes for both.
// The three others keep the proof, show it over RPC (<engine>_getEvidence), name only node 0, the proof checks without the node
// (two headers with the seal of node 0 on one round), and the chain goes on.
func TestChainedEquivocationEvidence(t *testing.T) {
	engines := []struct {
		name    string
		env     string
		genesis func(t *testing.T, dir string, nodes []*node) string
		logs    string
		// sealed is the round, signer and seal hash of a header of the engine: what a third party takes of a proposal
		sealed func(h *types.Header) (uint64, common.Address, common.Hash, error)
	}{
		{"jolteon", "JOLTEON_FAULT=equivocate", writeJolteonGenesis, "Jolteon: fault, second proposal", jevid.Sealed},
		{"chainedhotstuff", "HOTSTUFF_FAULT=equivocate", writeChainedHotStuffGenesis, "Chained HotStuff: fault, second proposal", jevid.Sealed},
		{"fasthotstuff", "FASTHOTSTUFF_FAULT=equivocate", writeFastHotStuffGenesis, "Fast-HotStuff: fault, second proposal", fastSealed},
		// MonadBFT: the proof is the signature on the proposal id (the seal does not tell a proposal from a block which was only sealed)
		{"monadbft", "MONADBFT_FAULT=equivocate", writeMonadGenesis, "MonadBFT: fault, second proposal", nil},
	}
	for _, e := range engines {
		e := e
		t.Run(e.name, func(t *testing.T) {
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
					return []string{e.env}
				}
				return nil
			}
			nw.startValidators(e.genesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,"+e.name+",admin")
			for i, n := range nw.nodes {
				for _, other := range nw.nodes[i+1:] {
					connectPeer(t, n, other)
				}
			}
			honest := nw.nodes[1:]
			eventually(t, 3*time.Minute, "every honest node keeps a proof of a second proposal", func() error {
				for i, n := range honest {
					var all []*jevid.Evidence
					if err := n.client.Call(&all, e.name+"_getEvidence"); err != nil {
						return err
					}
					found := false
					for _, ev := range all {
						found = found || ev.Kind == jevid.KindProposal
					}
					if !found {
						return fmt.Errorf("node %d has %d pieces and no proposal", i+1, len(all))
					}
				}
				return nil
			})
			head, err := blockNumber(honest[0].client)
			require.NoError(t, err)
			waitForBlockWithin(t, honest, head+8, 3*time.Minute)

			for i, n := range honest {
				var all []*jevid.Evidence
				require.NoError(t, n.client.Call(&all, e.name+"_getEvidence"))
				require.NotEmpty(t, all)
				for _, ev := range all {
					require.Equal(t, []string{nw.nodes[0].address.Hex()}, hexes(ev.Validators), "node %d: %s of round %d names an honest validator", i+1, ev.Kind, ev.Round)
					require.Contains(t, []string{jevid.KindProposal, jevid.KindVote}, ev.Kind)
					if ev.Kind != jevid.KindProposal {
						continue
					}
					if e.sealed == nil {
						requireMonadProposalProof(t, ev, nw.nodes[0].address)
						continue
					}
					// the proof stands on its own: two headers of one round, each sealed by node 0, with different seals
					var seals [2]string
					for k := 0; k < 2; k++ {
						var h types.Header
						require.NoError(t, rlp.DecodeBytes(ev.Headers[k], &h))
						require.Equal(t, ev.Hashes[k], h.Hash())
						round, signer, seal, err := e.sealed(&h)
						require.NoError(t, err)
						assert.Equal(t, ev.Round, round)
						assert.Equal(t, nw.nodes[0].address, signer)
						seals[k] = seal.Hex()
					}
					assert.NotEqual(t, seals[0], seals[1])
				}
			}
			log, err := os.ReadFile(filepath.Join(nw.nodes[0].dir, "geth.log"))
			require.NoError(t, err)
			require.Contains(t, string(log), e.logs, "the fault did nothing")
			for _, n := range honest {
				other, err := os.ReadFile(filepath.Join(n.dir, "geth.log"))
				require.NoError(t, err)
				require.NotContains(t, string(other), ": fault, ", "an honest node ran a fault")
			}
		})
	}
}

// requireMonadProposalProof: the proof of a second proposal of MonadBFT stands on its own: two headers, each with a signature of node 0 on
// the proposal id (the hash of the block and the view) of the evidence, and the two blocks differ.
func requireMonadProposalProof(t *testing.T, ev *jevid.Evidence, who common.Address) {
	t.Helper()
	require.NotEqual(t, ev.Hashes[0], ev.Hashes[1])
	for k := 0; k < 2; k++ {
		var h types.Header
		require.NoError(t, rlp.DecodeBytes(ev.Headers[k], &h))
		require.Equal(t, ev.Hashes[k], h.Hash())
		signer, err := types.JolteonRecover(types.MonadProposalID(h.Hash(), ev.Round), ev.Sigs[k])
		require.NoError(t, err)
		assert.Equal(t, who, signer)
	}
}

// fastSealed is jevid.Sealed for a header of fasthotstuff: its canonical extra, the signer of its seal, and the seal hash.
func fastSealed(h *types.Header) (uint64, common.Address, common.Hash, error) {
	extra, err := types.CanonicalFastHotStuffExtra(h)
	if err != nil {
		return 0, common.Address{}, common.Hash{}, err
	}
	signer, err := types.FastHotStuffSigner(h)
	if err != nil {
		return 0, common.Address{}, common.Hash{}, err
	}
	seal, err := types.FastHotStuffSealHash(h)
	return extra.Round, signer, seal, err
}

// Node 0 runs a geth (tag faulty) whose leader sends, in place of its proposal, the same block with a bit of the signature of its QC
// flipped and sealed again. The three others refuse the block, keep the proof of a bad proposal, show it over RPC, name only node 0,
// and the chain goes on by the timeouts and the other leaders (every fourth round is node 0's).
func TestFastHotStuffBadProposalEvidence(t *testing.T) {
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
			return []string{"FASTHOTSTUFF_FAULT=badproposal"}
		}
		return nil
	}
	nw.startValidators(writeFastHotStuffGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,fasthotstuff,admin")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			connectPeer(t, n, other)
		}
	}
	honest := nw.nodes[1:]
	eventually(t, 3*time.Minute, "every honest node keeps a proof of a bad proposal", func() error {
		for i, n := range honest {
			var all []*jevid.Evidence
			if err := n.client.Call(&all, "fasthotstuff_getEvidence"); err != nil {
				return err
			}
			found := false
			for _, ev := range all {
				found = found || ev.Kind == jevid.KindBadProposal
			}
			if !found {
				return fmt.Errorf("node %d has %d pieces and no bad proposal", i+1, len(all))
			}
		}
		return nil
	})
	head, err := blockNumber(honest[0].client)
	require.NoError(t, err)
	waitForBlockWithin(t, honest, head+8, 3*time.Minute)

	for i, n := range honest {
		var all []*jevid.Evidence
		require.NoError(t, n.client.Call(&all, "fasthotstuff_getEvidence"))
		require.NotEmpty(t, all)
		for _, ev := range all {
			require.Equal(t, []string{nw.nodes[0].address.Hex()}, hexes(ev.Validators), "node %d: %s of round %d names an honest validator", i+1, ev.Kind, ev.Round)
			require.Equal(t, jevid.KindBadProposal, ev.Kind, "node %d: the only fault is a bad proposal", i+1)
			// the proof is one header of the round, sealed by node 0, which is not in the chain of the honest nodes
			var h types.Header
			require.NoError(t, rlp.DecodeBytes(ev.Headers[0], &h))
			require.Equal(t, ev.Hashes[0], h.Hash())
			round, signer, _, err := fastSealed(&h)
			require.NoError(t, err)
			assert.Equal(t, ev.Round, round)
			assert.Equal(t, nw.nodes[0].address, signer)
			var onChain types.Header
			if err := n.client.Call(&onChain, "eth_getHeaderByHash", ev.Hashes[0]); err == nil {
				assert.NotEqual(t, ev.Hashes[0], onChain.Hash(), "a bad proposal is not in the chain")
			}
		}
	}
	log, err := os.ReadFile(filepath.Join(nw.nodes[0].dir, "geth.log"))
	require.NoError(t, err)
	require.Contains(t, string(log), "Fast-HotStuff: fault, a proposal with a broken QC", "the fault did nothing")
	for _, n := range honest {
		other, err := os.ReadFile(filepath.Join(n.dir, "geth.log"))
		require.NoError(t, err)
		require.NotContains(t, string(other), ": fault, ", "an honest node ran a fault")
	}
}

func hexes(a []common.Address) []string {
	var out []string
	for _, x := range a {
		out = append(out, x.Hex())
	}
	return out
}

// requireNoEvidence: the nodes of a healthy chain (a validator which is down, timeouts and TCs, validators which change) keep no
// evidence. A false accusation would show here.
func requireNoEvidence(t *testing.T, engine string, nodes []*node) {
	t.Helper()
	for i, n := range nodes {
		var all []*jevid.Evidence
		require.NoError(t, n.client.Call(&all, engine+"_getEvidence"))
		require.Empty(t, all, "node %d keeps evidence on a chain where nobody is faulty", i)
	}
}

// Node 0 runs a geth (tag faulty) whose leader sends, in place of its proposal, the same block with a TC (or an NEC) which does not hold,
// and binds it with its signature. The three others refuse the proposal, keep the proof of a bad proposal, show it over RPC, name only node
// 0, and the chain goes on by the timeouts and the other leaders (every fourth view is node 0's).
func TestMonadBFTBadProposalEvidence(t *testing.T) {
	for _, fault := range []string{"badtc", "badnec"} {
		fault := fault
		t.Run(fault, func(t *testing.T) {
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
					return []string{"MONADBFT_FAULT=" + fault}
				}
				return nil
			}
			nw.startValidators(writeMonadGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,monadbft,admin")
			for i, n := range nw.nodes {
				for _, other := range nw.nodes[i+1:] {
					connectPeer(t, n, other)
				}
			}
			honest := nw.nodes[1:]
			eventually(t, 3*time.Minute, "every honest node keeps a proof of a bad proposal", func() error {
				for i, n := range honest {
					var all []*jevid.Evidence
					if err := n.client.Call(&all, "monadbft_getEvidence"); err != nil {
						return err
					}
					found := false
					for _, ev := range all {
						found = found || ev.Kind == jevid.KindBadProposal
					}
					if !found {
						return fmt.Errorf("node %d has %d pieces and no bad proposal", i+1, len(all))
					}
				}
				return nil
			})
			head, err := blockNumber(honest[0].client)
			require.NoError(t, err)
			waitForBlockWithin(t, honest, head+8, 3*time.Minute)

			for i, n := range honest {
				var all []*jevid.Evidence
				require.NoError(t, n.client.Call(&all, "monadbft_getEvidence"))
				require.NotEmpty(t, all)
				for _, ev := range all {
					require.Equal(t, []string{nw.nodes[0].address.Hex()}, hexes(ev.Validators), "node %d: %s of view %d names an honest validator", i+1, ev.Kind, ev.Round)
					require.Equal(t, jevid.KindBadProposal, ev.Kind, "node %d: the only fault is a bad proposal", i+1)
					// the proof is one header of the view, with the signature of node 0 on its proposal id and its Bind over what it carries
					var h types.Header
					require.NoError(t, rlp.DecodeBytes(ev.Headers[0], &h))
					require.Equal(t, ev.Hashes[0], h.Hash())
					signer, err := types.JolteonRecover(types.MonadProposalID(h.Hash(), ev.Round), ev.Sigs[0])
					require.NoError(t, err)
					assert.Equal(t, nw.nodes[0].address, signer)
					assert.NotEmpty(t, ev.Sigs[1], "the Bind")
					assert.True(t, len(ev.QCs[0]) > 0 || len(ev.QCs[1]) > 0, "the TC or the NEC which does not hold")
				}
			}
			log, err := os.ReadFile(filepath.Join(nw.nodes[0].dir, "geth.log"))
			require.NoError(t, err)
			want := map[string]string{"badtc": "a proposal with a TC which does not hold", "badnec": "a proposal with an NEC which does not hold"}[fault]
			require.Contains(t, string(log), "MonadBFT: fault, "+want, "the fault did nothing")
			for _, n := range honest {
				other, err := os.ReadFile(filepath.Join(n.dir, "geth.log"))
				require.NoError(t, err)
				require.NotContains(t, string(other), ": fault, ", "an honest node ran a fault")
			}
		})
	}
}

// TestMonadBFTTailFork: a validator which is the leader after a QC makes its block on the QC before (it drops the tail: the block of the view
// of the QC) and sends it with no TC, as a leader which means to fork the last block off the chain does. The four nodes are real processes, the
// first built with the tag faulty and the fault "taildrop". The others refuse every such proposal and time out the view (the backup QC and the QC
// of the tip votes make this cost one timeout), the block which was to be dropped stays in the chain and the chain goes on with the same blocks
// on every node. No evidence is kept: a proposal with no TC and no NEC may have been stripped of them.
func TestMonadBFTTailFork(t *testing.T) {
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
			return []string{"MONADBFT_FAULT=taildrop"}
		}
		return nil
	}
	nw.startValidators(writeMonadGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,monadbft,admin")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			connectPeer(t, n, other)
		}
	}
	honest := nw.nodes[1:]
	logOf := func(n *node) string {
		data, err := os.ReadFile(filepath.Join(n.dir, "geth.log"))
		require.NoError(t, err)
		return string(data)
	}
	eventually(t, 3*time.Minute, "the faulty node dropped a tail", func() error {
		if !strings.Contains(logOf(nw.nodes[0]), "MonadBFT: fault, tail dropped") {
			return fmt.Errorf("not yet")
		}
		return nil
	})
	head, err := blockNumber(honest[0].client)
	require.NoError(t, err)
	waitForBlockWithin(t, honest, head+12, 3*time.Minute)
	top := head + 12

	// the same chain on every honest node, and no block of the faulty one after the first views: every one of its proposals dropped the tail
	for number := uint64(1); number <= top; number++ {
		want := headerOf(t, honest[0], number)
		for i, n := range honest[1:] {
			require.Equal(t, want.Hash(), headerOf(t, n, number).Hash(), "block %d of node %d", number, i+2)
		}
		if number > 3 {
			require.NotEqual(t, nw.nodes[0].address, want.Coinbase, "block %d is the faulty node's: its proposal which drops the tail was taken", number)
		}
	}
	for _, n := range honest {
		require.NotContains(t, logOf(n), ": fault, ", "an honest node ran a fault")
	}
	requireNoEvidence(t, "monadbft", honest)
}
