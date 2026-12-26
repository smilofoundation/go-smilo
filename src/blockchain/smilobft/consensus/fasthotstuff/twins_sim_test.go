package fasthotstuff

import (
	"fmt"
	"math/big"
	"math/rand"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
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
	extra := &types.FastHotStuffExtra{Round: snap.Round, QC: snap.QCHigh}
	if snap.Round != snap.QCHigh.Round+1 {
		if snap.TC == nil {
			return
		}
		extra.TC = snap.TC
	}
	header := &types.Header{ParentHash: parent.Hash(), Number: new(big.Int).Add(parent.Number(), big.NewInt(1)), GasLimit: parent.GasLimit(), Root: parent.Root(),
		Coinbase: f.addr, MixDigest: types.FastHotStuffDigest, TxHash: types.EmptyTxsHash, Difficulty: big.NewInt(1), UncleHash: nilUncleHash,
		Time: parent.Time(), Extra: make([]byte, types.BFTExtraVanity)}
	if i == s.twin {
		header.Time++ // another block than the one of the validator whose key this node has
	}
	require.NoError(s.t, types.SetFastHotStuffExtra(header, extra))
	hash, err := types.FastHotStuffSealHash(header)
	require.NoError(s.t, err)
	extra.Seal, err = crypto.Sign(hash.Bytes(), f.key)
	require.NoError(s.t, err)
	require.NoError(s.t, types.SetFastHotStuffExtra(header, extra))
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

func (s *sim) trace(label string, group []int) {
	if os.Getenv("TWINS_TRACE") == "" {
		return
	}
	line := fmt.Sprintf("%s groups %v:", label, group)
	for i, c := range s.cores {
		sn := c.Snapshot()
		line += fmt.Sprintf("  [%d r%d qc%d tc%v prop%v fin%d]", i, sn.Round, sn.QCHigh.Round, sn.TC != nil, sn.Proposed, s.h.hosts[i].FinalizedNumber())
	}
	s.t.Log(line)
}

// timePasses lets the time of a step go by for what the engine limits by the clock: a block is asked for again (and answered again) only
// after getBlockEvery, and a step of the simulation takes a few milliseconds, so a request lost to a partition would never be repeated.
func (s *sim) timePasses() {
	for _, c := range s.cores {
		c.mu.Lock()
		c.asked = map[common.Hash]time.Time{}
		c.served = map[servedKey]time.Time{}
		c.mu.Unlock()
	}
}

func (s *sim) step(group []int) {
	defer s.trace("after", group)
	s.timePasses()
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
		t.Run(fmt.Sprintf("schedule-%d", seed), func(t *testing.T) { runSim(t, int64(seed), nil) })
	}
}

// partitions of the five nodes (the four validators and the twin) into one, two or three groups: 41 of them. They are the groups of
// one step of a schedule.
func simPartitions(nodes int) [][]int {
	var out [][]int
	var rec func(g []int, max int)
	rec = func(g []int, max int) {
		if len(g) == nodes {
			out = append(out, append([]int{}, g...))
			return
		}
		for v := 0; v <= max && v < 3; v++ {
			next := max
			if v == max {
				next = max + 1
			}
			rec(append(g, v), next)
		}
	}
	rec([]int{0}, 1)
	return out
}

// The first steps of a schedule are every partition, one after the other, for every validator which has a twin (the Twins paper
// enumerates the schedules of a few rounds; this does it for the first steps, the rest of the schedule is drawn from the seed). The first
// step only runs by default (41 partitions, 4 twins: 164 runs); TWINS_ENUMERATE=2 runs every pair of partitions (6,724 runs, about half
// an hour), as it was run for the release which added this test.
func TestTwinsEnumerated(t *testing.T) {
	depth := 1
	if v, err := strconv.Atoi(os.Getenv("TWINS_ENUMERATE")); err == nil && v > 0 {
		depth = v
	}
	if testing.Short() && os.Getenv("TWINS_ENUMERATE") == "" {
		t.Skip("short")
	}
	parts := simPartitions(5)
	require.Len(t, parts, 41, "the partitions of five nodes into at most three groups")
	var prefixes [][][]int
	for _, p := range parts {
		if depth == 1 {
			prefixes = append(prefixes, [][]int{p})
			continue
		}
		for _, q := range parts {
			prefixes = append(prefixes, [][]int{p, q})
		}
	}
	for twinOf := 0; twinOf < 4; twinOf++ {
		for k, prefix := range prefixes {
			twinOf, k, prefix := twinOf, k, prefix
			t.Run(fmt.Sprintf("twin-%d/prefix-%d", twinOf, k), func(t *testing.T) { runSimTwin(t, int64(1000+k), twinOf, prefix) })
		}
	}
}

func runSim(t *testing.T, seed int64, prefix [][]int) {
	// the twin is drawn from a generator of its own: with the generator of the schedule, its first draw would be the number of steps too
	rng := rand.New(rand.NewSource(seed ^ 0x7769)) // "wi"
	runSimTwin(t, seed, rng.Intn(4), prefix)
}

// runSimTwin runs one schedule: the steps of prefix first, then drawn ones, then whole steps in which the honest validators have to
// commit again (liveness after the partitions): the first timeout goes to the next leader only, so a round which failed needs two
// timers before its AggQC, and the bound below is a few of them.
func runSimTwin(t *testing.T, seed int64, twinOf int, prefix [][]int) {
	rng := rand.New(rand.NewSource(seed))
	s := newSim(t, twinOf)
	var honest []int
	for i := 0; i < 4; i++ {
		if i != twinOf {
			honest = append(honest, i)
		}
	}
	nodes := len(s.cores)
	whole := make([]int, nodes)
	for _, g := range prefix {
		s.step(g)
		s.agree(honest, fmt.Sprint(seed))
	}
	steps := 4 + rng.Intn(4)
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
	before := s.h.minFinalized(honest)
	const wholeSteps = 24
	for step := 0; step < wholeSteps; step++ {
		s.step(whole)
		s.agree(honest, fmt.Sprint(seed))
	}
	after := s.h.minFinalized(honest)
	if os.Getenv("TWINS_TRACE") != "" {
		for i, c := range s.cores {
			c.mu.Lock()
			t.Logf("core %d: round %d qcHigh %d wanted %d unchecked %d early %d pending %d served %d finalized %d", i, c.round, c.qcHigh.Round, len(c.wanted), len(c.unchecked), len(c.early), len(c.pending), len(c.served), s.h.hosts[i].FinalizedNumber())
			for h := range c.wanted {
				t.Logf("   wanted %x known %v", h[:4], s.h.hosts[i].GetBlock(h) != nil)
			}
			c.mu.Unlock()
		}
	}
	require.Greater(t, after, before+1, "seed %d, twin of %d: the honest validators did not commit again in %d whole steps (%d, then %d)", seed, twinOf, wholeSteps, before, after)
	t.Logf("schedule %d: twin of %d, %d partition steps, committed %d, then %d after %d whole steps", seed, twinOf, len(prefix)+steps, before, after, wholeSteps)
}
