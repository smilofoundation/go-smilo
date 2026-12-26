//go:build linux
// +build linux

package e2e

import (
	"context"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/jevid"
	"go-smilo/src/blockchain/smilobft/ethclient"
)

// The faulty validators of the issue (#212: forking leader, fake AggQC, equivocation, silent leader) on real processes. The geth of the
// faulty nodes is built with the tag faulty and FASTHOTSTUFF_FAULT names the fault (consensus/fasthotstuff/fault_on.go; equivocation is
// TestChainedEquivocationEvidence and the broken QC TestFastHotStuffBadProposalEvidence). The others go on, agree on every block, none of
// the blocks is one of a faulty leader's wrong blocks, and the proof they keep (if the fault is one which a signed block proves) names the
// faulty validator and nobody else. The leader of round r is node r mod 4, so the fake AggQC of node 1 is in a round which node 0, silent,
// has made fail.
func TestFastHotStuffFaultyValidator(t *testing.T) {
	cases := []struct {
		name   string
		faults map[int]string // node -> fault
		bad    int            // the node the proof names; -1 when there is no proof
		log    map[int]string // what the log of a faulty node says
	}{
		{"silent-leader", map[int]string{0: "silent-leader"}, -1, map[int]string{0: "Fast-HotStuff: fault, no proposal"}},
		{"forking", map[int]string{0: "forking"}, 0, map[int]string{0: "Fast-HotStuff: fault, a proposal on an old QC"}},
		{"fake-aggqc", map[int]string{0: "silent-leader", 1: "fake-aggqc"}, 1, map[int]string{
			0: "Fast-HotStuff: fault, no proposal", 1: "Fast-HotStuff: fault, a proposal with a broken AggQC"}},
	}
	for _, c := range cases {
		c := c
		t.Run(c.name, func(t *testing.T) {
			nw := newNetwork(t)
			faulty := filepath.Join(nw.dir, "geth-faulty")
			cmd := exec.Command("go", "build", "-tags", "faulty", "-o", faulty, "./src/blockchain/smilobft/cmd/geth")
			cmd.Dir = nw.root
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, string(out))
			nw.nodeGeth = func(i int) string {
				if _, ok := c.faults[i]; ok {
					return faulty
				}
				return ""
			}
			nw.nodeEnv = func(i int) []string {
				if kind, ok := c.faults[i]; ok {
					return []string{"FASTHOTSTUFF_FAULT=" + kind}
				}
				return nil
			}
			nw.startValidators(writeFastHotStuffGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,fasthotstuff,admin")
			for i, n := range nw.nodes {
				for _, other := range nw.nodes[i+1:] {
					connectPeer(t, n, other)
				}
			}
			var honest []*node
			for i, n := range nw.nodes {
				if _, ok := c.faults[i]; !ok {
					honest = append(honest, n)
				}
			}
			const blocks = 20
			waitForBlockWithin(t, honest, blocks, 6*time.Minute)

			if c.bad >= 0 {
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
							return fmt.Errorf("honest node %d has %d pieces and no bad proposal", i, len(all))
						}
					}
					return nil
				})
				for i, n := range honest {
					var all []*jevid.Evidence
					require.NoError(t, n.client.Call(&all, "fasthotstuff_getEvidence"))
					for _, ev := range all {
						require.Equal(t, []string{nw.nodes[c.bad].address.Hex()}, hexes(ev.Validators), "honest node %d: %s of round %d names another validator", i, ev.Kind, ev.Round)
						require.Equal(t, jevid.KindBadProposal, ev.Kind, "honest node %d: the only fault is a bad proposal", i)
					}
				}
			} else {
				requireNoEvidence(t, "fasthotstuff", honest) // silence is not a signed fault
			}

			// the honest nodes agree on every block, and no block after the first rounds is a block of a faulty leader (every one of its
			// proposals is wrong or missing)
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			clients := make([]*ethclient.Client, len(honest))
			for i, n := range honest {
				clients[i] = ethclient.NewClient(n.client)
			}
			for number := int64(1); number <= blocks; number++ {
				want, err := clients[0].HeaderByNumber(ctx, big.NewInt(number))
				require.NoError(t, err)
				for i, cl := range clients[1:] {
					got, err := cl.HeaderByNumber(ctx, big.NewInt(number))
					require.NoError(t, err)
					require.Equal(t, want.Hash(), got.Hash(), "block %d of honest node %d", number, i+1)
				}
				if number > 6 {
					for i := range c.faults {
						require.NotEqual(t, nw.nodes[i].address, want.Coinbase, "block %d is a block of the faulty node %d", number, i)
					}
				}
			}
			for i, want := range c.log {
				log, err := os.ReadFile(filepath.Join(nw.nodes[i].dir, "geth.log"))
				require.NoError(t, err)
				require.Contains(t, string(log), want, "the fault of node %d did nothing", i)
			}
			for _, n := range honest {
				other, err := os.ReadFile(filepath.Join(n.dir, "geth.log"))
				require.NoError(t, err)
				require.NotContains(t, string(other), ": fault, ", "an honest node ran a fault")
			}
		})
	}
}
