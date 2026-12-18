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

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethclient"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// The first validator runs a geth built with the tag faulty which ends at a point of the protocol (crash_on.go of the
// core of the engine). The first view waits 20 seconds: the validator is back before the others leave the view, so what
// it does at the height is what its safety file says.
const crashViewTimeout = 20000

// A crashEngine is what the two engines of these tests differ in.
type crashEngine struct {
	name    string // as the log lines of the engine say it
	env     string // the variable which names the crash point
	apis    string
	genesis func(t *testing.T, dir string, nodes []*node, timeout int, set ...func(map[string]interface{})) string
}

var (
	hotStuffCrash = crashEngine{"HotStuff", "HOTSTUFF_CRASH", "eth,net,web3,personal,hotstuff,admin,miner", writeHotStuffGenesisWithTimeout}
	qbftCrash     = crashEngine{"QBFT", "QBFT_CRASH", "eth,net,web3,personal,qbft,admin,miner", writeQBFTGenesisWithTimeout}
)

type crashNetwork struct {
	nw     *network
	engine crashEngine
	// height is where the process of node 0 ended
	height uint64
}

func startCrashNetwork(t *testing.T, engine crashEngine, point string, from uint64) *crashNetwork {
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
			return []string{engine.env + "=" + point + ":" + strconv.FormatUint(from, 10)}
		}
		return nil
	}
	// the head of a node which was killed is where it was: the test is of the safety file, not of a chain which went back
	nw.extraArgs = []string{"--gcmode=archive"}
	nw.startValidators(engine.genesis(t, nw.dir, nw.nodes, crashViewTimeout), engine.apis)
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			connectPeer(t, n, other)
		}
	}
	return &crashNetwork{nw: nw, engine: engine}
}

func connectPeer(t *testing.T, n, other *node) {
	url := enode.NewV4(&other.key.PublicKey, []byte{127, 0, 0, 1}, other.p2pPort, other.p2pPort).URLv4()
	var added bool
	require.NoError(t, n.client.Call(&added, "admin_addPeer", url))
}

// findInLog waits until the log of node 0 has a line of the pattern, and returns the groups of the match.
func (c *crashNetwork) findInLog(t *testing.T, file string, timeout time.Duration, pattern string) []string {
	re := regexp.MustCompile(pattern)
	var found []string
	eventually(t, timeout, "node 0 logs "+pattern, func() error {
		data, err := os.ReadFile(filepath.Join(c.nw.nodes[0].dir, file))
		if err != nil {
			return err
		}
		if found = re.FindStringSubmatch(string(data)); found == nil {
			return errors.New("not yet")
		}
		return nil
	})
	return found
}

// waitForCrash waits until node 0 ended at the point, and notes the height.
func (c *crashNetwork) waitForCrash(t *testing.T) {
	m := c.findInLog(t, "geth.log", 5*time.Minute, c.engine.name+`: crash point.*height=([0-9]+)`)
	height, err := strconv.ParseUint(m[1], 10, 64)
	require.NoError(t, err)
	c.height = height
	eventually(t, 30*time.Second, "the process of node 0 is gone", func() error {
		if _, err := blockNumber(c.nw.nodes[0].client); err == nil {
			return errors.New("still there")
		}
		return nil
	})
}

// restart starts node 0 again with the geth of the others, connects it to the peers, and waits for the line with which it
// says what it took from its file. It mines only once its peers are there: what it sends at the start of the engine must
// reach them, or the test would not see a validator which proposes or votes again.
func (c *crashNetwork) restart(t *testing.T, peers []*node, restored string) []string {
	c.nw.nodeGeth, c.nw.nodeEnv = nil, nil
	n := c.nw.nodes[0]
	n.gethArgs = slices.DeleteFunc(slices.Clone(n.gethArgs), func(a string) bool { return a == "--mine" })
	c.nw.restartGeth(0, c.nw.genesisFile)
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
	return c.findInLog(t, "geth-restart.log", 30*time.Second, c.engine.name+`: safety data restored.*height=`+strconv.FormatUint(c.height, 10)+` +`+restored)
}

func headerOf(t *testing.T, n *node, height uint64) *types.Header {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	header, err := ethclient.NewClient(n.client).HeaderByNumber(ctx, new(big.Int).SetUint64(height))
	require.NoError(t, err)
	return header
}

func roundOf(t *testing.T, header *types.Header) uint32 {
	extra, err := types.ExtractQBFTExtra(header)
	require.NoError(t, err)
	return extra.Round
}

// requireDecidedLater checks that the height of the crash was decided in a later view, and that all nodes have the chain.
func requireDecidedLater(t *testing.T, c *crashNetwork, nodes []*node, after uint64) *types.Header {
	waitForBlockWithin(t, nodes, c.height+after, 5*time.Minute)
	header := headerOf(t, nodes[1], c.height)
	require.Greater(t, roundOf(t, header), uint32(0), fmt.Sprintf("block %d was committed in view zero: the validator did in it again what it had done", c.height))
	for _, n := range nodes {
		require.Equal(t, headerOf(t, nodes[1], c.height+after).Hash(), headerOf(t, n, c.height+after).Hash())
	}
	return header
}

// A leader whose process ends after it saved its proposal and before it sent it does not lead the view with another block
// when it is back: the height is decided in a later view.
func TestHotStuffLeaderKilledBeforeItsProposalLeaves(t *testing.T) {
	c := startCrashNetwork(t, hotStuffCrash, "propose", 3)
	nodes := c.nw.nodes
	c.waitForCrash(t)
	c.restart(t, nodes[1:], `view=1 +locked=false`)
	requireDecidedLater(t, c, nodes, 4)
}

func TestQBFTProposerKilledBeforeItsProposalLeaves(t *testing.T) {
	c := startCrashNetwork(t, qbftCrash, "preprepare", 3)
	nodes := c.nw.nodes
	c.waitForCrash(t)
	c.restart(t, nodes[1:], `round=1 +prepared=0x0+\b`)
	requireDecidedLater(t, c, nodes, 4)
}

// With one validator down, a validator whose process ends after it saved its COMMIT vote leaves no quorum: the height
// waits for it. It is back with what it had, starts above the view it voted in, and the height is decided.
func killedBeforeItsVote(t *testing.T, engine crashEngine, point, restored string) (*crashNetwork, []string, *types.Header) {
	c := startCrashNetwork(t, engine, point, 8)
	nodes := c.nw.nodes
	waitForBlock(t, nodes, 3)
	c.nw.stops[len(nodes)+3]() // the fourth validator, after the vaults
	c.waitForCrash(t)

	// two of four: nothing is decided
	time.Sleep(3 * time.Second)
	head, err := blockNumber(nodes[1].client)
	require.NoError(t, err)
	require.Equal(t, c.height-1, head, "the height was decided without a quorum")

	found := c.restart(t, nodes[1:3], restored)
	return c, found, requireDecidedLater(t, c, nodes[:3], 2)
}

func TestHotStuffValidatorKilledBeforeItsVoteLeaves(t *testing.T) {
	killedBeforeItsVote(t, hotStuffCrash, "commit-vote", `view=1 +locked=true`)
}

// The block which the validator had prepared is the one which is decided.
func TestQBFTValidatorKilledBeforeItsCommitLeaves(t *testing.T) {
	_, found, header := killedBeforeItsVote(t, qbftCrash, "commit", `round=1 +prepared=(0x[0-9a-f]{64})`)
	require.Equal(t, common.HexToHash(found[1]), header.Hash(), "another block than the prepared one was decided")
}
