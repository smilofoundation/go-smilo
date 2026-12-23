package chainedhotstuff

import (
	"fmt"
	"math/big"
	"math/rand"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// The scheduled form of the Twins test (twins_test.go runs the same on real time). Here the network is stepped by the test and
// the cores have no timers: in a step every leader proposes, the messages are delivered between the nodes of the same group
// of the step's partition and lost between the groups (the Twins paper: a message across a partition is lost), and the nodes
// whose round did not move time out and send it; then the messages of the timeouts are delivered the same way. A schedule is
// the partitions of its steps, from a seed, followed by whole steps. The twin of one validator proposes a block of its own
// when it leads (it is the leader too: it has the key), so a leader may equivocate. After every step the blocks which the
// three honest validators committed are compared.

func simSchedules() int {
	if v, err := strconv.Atoi(os.Getenv("TWINS_SIM_SCHEDULES")); err == nil && v > 0 {
		return v
	}
	if testing.Short() {
		return 20
	}
	return 60
}

type simMsg struct {
	from, to int
	payload  []byte
}

type sim struct {
	t     *testing.T
	h     *hub
	twin  int
	cores []*Core
	mu    sync.Mutex
	queue []simMsg
}

func newSim(t *testing.T, twinOf int) *sim {
	h := newNetwork(t, 4)
	s := &sim{t: t, h: h}
	s.twin = h.addTwin(t, twinOf)
	h.drop = func(from, to int, payload []byte) bool {
		s.mu.Lock()
		s.queue = append(s.queue, simMsg{from, to, append([]byte{}, payload...)})
		s.mu.Unlock()
		return true
	}
	for _, f := range h.hosts {
		c := NewCore(f, Config{BlockPeriod: 0, RoundTimeout: time.Hour})
		require.NoError(t, c.Start(h.genesis))
		t.Cleanup(c.Stop)
		s.cores = append(s.cores, c)
	}
	return s
}

// propose makes the proposal of node i if it leads its round and has not proposed in it.
func (s *sim) propose(i int) {
	f, c := s.h.hosts[i], s.cores[i]
	snap := c.Snapshot()
	if snap.Leader != f.addr || snap.Proposed {
		return
	}
	parent := f.GetBlock(snap.QCHigh.Hash)
	if parent == nil {
		return
	}
	extra := &types.JolteonExtra{Round: snap.Round, QC: snap.QCHigh}
	if snap.Round != snap.QCHigh.Round+1 {
		if snap.TC == nil {
			return
		}
		extra.TC = snap.TC
	}
	header := &types.Header{ParentHash: parent.Hash(), Number: new(big.Int).Add(parent.Number(), big.NewInt(1)), GasLimit: parent.GasLimit(), Root: parent.Root(),
		Coinbase: f.addr, MixDigest: types.ChainedHotStuffDigest, TxHash: types.EmptyTxsHash, Difficulty: big.NewInt(1), UncleHash: nilUncleHash,
		Time: parent.Time(), Extra: make([]byte, types.BFTExtraVanity)}
	if i == s.twin {
		header.Time++ // another block than the one of the validator whose key this node has
	}
	require.NoError(s.t, types.SetJolteonExtra(header, extra))
	hash, err := types.JolteonSealHash(header)
	require.NoError(s.t, err)
	extra.Seal, err = crypto.Sign(hash.Bytes(), f.key)
	require.NoError(s.t, err)
	require.NoError(s.t, types.SetJolteonExtra(header, extra))
	_ = c.Propose(types.NewBlockWithHeader(header))
}

// settle delivers the queued messages between the nodes of one group, in the order they were sent, until there are none:
// what a delivery makes is delivered too. The core gives a message to itself on another goroutine, so it waits a little for them.
func (s *sim) settle(group []int) {
	quiet := 0
	for rounds := 0; quiet < 3 && rounds < 400; rounds++ {
		s.mu.Lock()
		batch := s.queue
		s.queue = nil
		s.mu.Unlock()
		if len(batch) == 0 {
			quiet++
			time.Sleep(time.Millisecond)
			continue
		}
		quiet = 0
		for _, m := range batch {
			if group[m.from] == group[m.to] {
				_ = s.cores[m.to].HandleMessage(s.h.hosts[m.from].addr, m.payload)
			}
		}
	}
}

func (s *sim) step(group []int) {
	rounds := make([]uint64, len(s.cores))
	for i := range s.cores {
		rounds[i] = s.cores[i].Snapshot().Round
		s.propose(i)
	}
	s.settle(group)
	for i, c := range s.cores {
		if c.Snapshot().Round == rounds[i] {
			c.onTimer(rounds[i])
		}
	}
	s.settle(group)
}

// agree checks that the committed blocks of the honest nodes are one chain.
func (s *sim) agree(honest []int, schedule string) {
	s.h.committedAgree(s.t, honest)
}

func TestTwinsScheduled(t *testing.T) {
	for seed := 1; seed <= simSchedules(); seed++ {
		seed := seed
		t.Run(fmt.Sprintf("schedule-%d", seed), func(t *testing.T) { runSim(t, int64(seed)) })
	}
}

func runSim(t *testing.T, seed int64) {
	rng := rand.New(rand.NewSource(seed))
	twinOf := rng.Intn(4)
	s := newSim(t, twinOf)
	var honest []int
	for i := 0; i < 4; i++ {
		if i != twinOf {
			honest = append(honest, i)
		}
	}
	nodes := len(s.cores)
	whole := make([]int, nodes)
	steps := 6 + rng.Intn(6)
	for step := 0; step < steps; step++ {
		g := make([]int, nodes)
		switch rng.Intn(3) {
		case 0:
			for i := range g {
				g[i] = rng.Intn(2)
			}
		case 1:
			g[rng.Intn(nodes)] = 1
		case 2: // the twins on both sides of a split of the honest ones
			g[s.twin] = 1
			for _, i := range honest {
				g[i] = rng.Intn(2)
			}
		}
		s.step(g)
		s.agree(honest, fmt.Sprint(seed))
	}
	for step := 0; step < 8; step++ {
		s.step(whole)
		s.agree(honest, fmt.Sprint(seed))
	}
	t.Logf("schedule %d: twin of %d, %d partition steps, the honest validators committed up to %d", seed, twinOf, steps, s.h.minFinalized(honest))
}
