//go:build linux
// +build linux

package e2e

import (
	"context"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/ethclient"
)

// A validator which is faulty in one way, on real processes: its geth is built with the tag faulty and HOTSTUFF_FAULT names the
// fault (consensus/hotstuff/core/fault_on.go and consensus/chainedhotstuff/fault_on.go: the same four for both engines). The three
// others go on, agree on every block, and none of the blocks is one which the faulty validator made wrong. The unit tests of the
// two packages (go test -tags faulty) are the same scenarios without the processes.
func TestHotStuffFaultyValidator(t *testing.T) {
	engines := []struct {
		name    string
		apis    string
		genesis func(t *testing.T, dir string, nodes []*node) string
		logs    map[string]string // what the log of the faulty node says of each fault
	}{
		{"hotstuff", "eth,net,web3,personal,hotstuff,admin,miner", writeHotStuffGenesis, map[string]string{
			"silent-leader": "HotStuff: fault, no proposal", "withhold-votes": "HotStuff: fault, vote withheld",
			"invalid-proposal": "HotStuff: fault, invalid proposal", "stale-qc": "HotStuff: fault, stale certificate"}},
		{"chainedhotstuff", "eth,net,web3,personal,chainedhotstuff,admin", writeChainedHotStuffGenesis, map[string]string{
			"silent-leader": "Chained HotStuff: fault, no proposal", "withhold-votes": "Chained HotStuff: fault, vote withheld",
			"invalid-proposal": "Chained HotStuff: fault, invalid proposal", "stale-qc": "Chained HotStuff: fault, stale certificate"}},
	}
	for _, engine := range engines {
		for _, fault := range []string{"silent-leader", "withhold-votes", "invalid-proposal", "stale-qc"} {
			engine, fault := engine, fault
			t.Run(engine.name+"/"+fault, func(t *testing.T) {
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
						return []string{"HOTSTUFF_FAULT=" + fault}
					}
					return nil
				}
				nw.startValidators(engine.genesis(t, nw.dir, nw.nodes), engine.apis)
				for i, n := range nw.nodes {
					for _, other := range nw.nodes[i+1:] {
						connectPeer(t, n, other)
					}
				}
				honest := nw.nodes[1:]
				if fault == "stale-qc" {
					// a validator is gone, the rounds it leads time out and the faulty validator sends its timeouts (or NEW-VIEW
					// messages) with the old certificate; the three which are left are a quorum
					waitForBlock(t, nw.nodes, 3)
					nw.stops[len(nw.nodes)+3]()
					honest = nw.nodes[1:3]
				}
				const blocks = 15
				waitForBlockWithin(t, honest, blocks, 5*time.Minute)

				ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
				defer cancel()
				clients := make([]*ethclient.Client, len(honest))
				for i, n := range honest {
					clients[i] = ethclient.NewClient(n.client)
				}
				for number := int64(1); number <= blocks; number++ {
					want, err := clients[0].HeaderByNumber(ctx, big.NewInt(number))
					require.NoError(t, err)
					for i, c := range clients[1:] {
						got, err := c.HeaderByNumber(ctx, big.NewInt(number))
						require.NoError(t, err)
						require.Equal(t, want.Hash(), got.Hash(), "block %d of node %d", number, i+2)
					}
					if fault == "silent-leader" || fault == "invalid-proposal" {
						require.NotEqual(t, nw.nodes[0].address, want.Coinbase, "block %d is a block of the faulty leader", number)
					}
				}
				log, err := os.ReadFile(filepath.Join(nw.nodes[0].dir, "geth.log"))
				require.NoError(t, err)
				require.Contains(t, string(log), engine.logs[fault], "the fault was not in the log of the faulty node: it did nothing")
				for _, n := range honest {
					other, err := os.ReadFile(filepath.Join(n.dir, "geth.log"))
					require.NoError(t, err)
					require.False(t, strings.Contains(string(other), "HotStuff: fault, "), "an honest node ran a fault")
				}
			})
		}
	}
}
