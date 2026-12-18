//go:build linux
// +build linux

package e2e

import (
	"context"
	"errors"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethclient"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// The first validator runs a geth built with the tag faulty which ends at a point of the protocol (crash_on.go of the
// HotStuff core). The first view waits 20 seconds: the validator is back before the others leave the view, so what it does
// at the height is what its safety file says.
const hotStuffCrashTimeout = 20000

type hotStuffCrash struct {
	nw *network
	// height is where the process of node 0 ended
	height uint64
}

func startHotStuffCrash(t *testing.T, point string, from uint64) *hotStuffCrash {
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
			return []string{"HOTSTUFF_CRASH=" + point + ":" + strconv.FormatUint(from, 10)}
		}
		return nil
	}
	// the head of a node which was killed is where it was: the test is of the safety file, not of a chain which went back
	nw.extraArgs = []string{"--gcmode=archive"}
	nw.startValidators(writeHotStuffGenesisWithTimeout(t, nw.dir, nw.nodes, hotStuffCrashTimeout), "eth,net,web3,personal,hotstuff,admin,miner")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			connectPeer(t, n, other)
		}
	}
	return &hotStuffCrash{nw: nw}
}

func connectPeer(t *testing.T, n, other *node) {
	url := enode.NewV4(&other.key.PublicKey, []byte{127, 0, 0, 1}, other.p2pPort, other.p2pPort).URLv4()
	var added bool
	require.NoError(t, n.client.Call(&added, "admin_addPeer", url))
}

var crashedAt = regexp.MustCompile(`HotStuff: crash point.*height=([0-9]+)`)

// waitForCrash waits until node 0 ended at the point, and notes the height.
func (c *hotStuffCrash) waitForCrash(t *testing.T) {
	log := filepath.Join(c.nw.nodes[0].dir, "geth.log")
	eventually(t, 5*time.Minute, "node 0 ends at the crash point", func() error {
		data, err := os.ReadFile(log)
		if err != nil {
			return err
		}
		m := crashedAt.FindSubmatch(data)
		if m == nil {
			return errors.New("not yet")
		}
		c.height, err = strconv.ParseUint(string(m[1]), 10, 64)
		return err
	})
	eventually(t, 30*time.Second, "the process of node 0 is gone", func() error {
		if _, err := blockNumber(c.nw.nodes[0].client); err == nil {
			return errors.New("not yet")
		}
		return nil
	})
}

// restart starts node 0 again with the geth of the others and connects it, and checks what it took from its file. It mines
// only once its peers are there: what it sends at the start of the engine must reach them, or the test would not see a
// validator which proposes or votes again.
func (c *hotStuffCrash) restart(t *testing.T, locked bool) {
	c.nw.nodeGeth, c.nw.nodeEnv = nil, nil
	n := c.nw.nodes[0]
	n.gethArgs = slices.DeleteFunc(slices.Clone(n.gethArgs), func(a string) bool { return a == "--mine" })
	c.nw.restartGeth(0, c.nw.genesisFile)
	peers := c.nw.nodes[1:]
	if locked {
		peers = c.nw.nodes[1:3] // the fourth validator is stopped
	}
	for _, other := range peers {
		connectPeer(t, n, other)
	}
	eventually(t, 15*time.Second, "node 0 is connected again", func() error {
		var connected []interface{}
		if err := n.client.Call(&connected, "admin_peers"); err != nil {
			return err
		}
		if len(connected) < len(peers) {
			return errors.New("not yet")
		}
		return nil
	})
	require.NoError(t, n.client.Call(nil, "miner_start", 1))
	restored := regexp.MustCompile(`HotStuff: safety data restored.*height=` + strconv.FormatUint(c.height, 10) + ` +view=1 +locked=` + strconv.FormatBool(locked))
	eventually(t, 30*time.Second, "node 0 takes its safety data back", func() error {
		data, err := os.ReadFile(filepath.Join(c.nw.nodes[0].dir, "geth-restart.log"))
		if err != nil {
			return err
		}
		if !restored.Match(data) {
			return errors.New("not yet")
		}
		return nil
	})
}

// header is the header of the height of a node.
func hotStuffHeader(t *testing.T, n *node, height uint64) *types.Header {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	header, err := ethclient.NewClient(n.client).HeaderByNumber(ctx, new(big.Int).SetUint64(height))
	require.NoError(t, err)
	return header
}

// A leader whose process ends after it saved its proposal and before it sent it does not lead the view with another block
// when it is back: the height is decided in a later view.
func TestHotStuffLeaderKilledBeforeItsProposalLeaves(t *testing.T) {
	c := startHotStuffCrash(t, "propose", 3)
	nodes := c.nw.nodes
	c.waitForCrash(t)
	c.restart(t, false)

	waitForBlockWithin(t, nodes, c.height+4, 5*time.Minute)
	extra, err := types.ExtractQBFTExtra(hotStuffHeader(t, nodes[1], c.height))
	require.NoError(t, err)
	require.Greater(t, extra.Round, uint32(0), fmt.Sprintf("block %d was committed in view zero: the leader led it again", c.height))
	for _, n := range nodes[1:] {
		require.Equal(t, hotStuffHeader(t, nodes[1], c.height+4).Hash(), hotStuffHeader(t, n, c.height+4).Hash())
	}
	require.Equal(t, hotStuffHeader(t, nodes[1], c.height+4).Hash(), hotStuffHeader(t, nodes[0], c.height+4).Hash())
}

// With one validator down, a validator whose process ends after it saved its COMMIT vote leaves no quorum: the height waits
// for it. It is back with its lock, starts above the view it voted in, and the height is decided.
func TestHotStuffValidatorKilledBeforeItsVoteLeaves(t *testing.T) {
	c := startHotStuffCrash(t, "commit-vote", 8)
	nodes := c.nw.nodes
	waitForBlock(t, nodes, 3)
	c.nw.stops[len(nodes)+3]() // the fourth validator, after the vaults
	c.waitForCrash(t)

	// two of four: nothing is decided
	time.Sleep(3 * time.Second)
	head, err := blockNumber(nodes[1].client)
	require.NoError(t, err)
	require.Equal(t, c.height-1, head, "the height was decided without a quorum")

	c.restart(t, true)
	alive := nodes[:3]
	waitForBlockWithin(t, alive, c.height+2, 5*time.Minute)
	header := hotStuffHeader(t, nodes[1], c.height)
	extra, err := types.ExtractQBFTExtra(header)
	require.NoError(t, err)
	require.Greater(t, extra.Round, uint32(0), "the view of the crash did not decide the height")
	for _, n := range alive {
		require.Equal(t, header.Hash(), hotStuffHeader(t, n, c.height).Hash())
	}
}
