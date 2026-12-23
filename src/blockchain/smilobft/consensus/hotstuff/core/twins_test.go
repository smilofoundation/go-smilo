package core

import (
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
)

// A Twins style test (Bano et al., "Twins: BFT Systems Made Robust"): one validator of four is two nodes with one key, each
// with its own state, and the network is cut into groups which change all the time, with messages lost. The twins vote and
// propose independently (with blocks of their own), which an honest validator never does: they are a Byzantine validator.
// What has to hold: the blocks which the three honest validators decided are the same at every moment (safety, in
// asynchrony), and when the network is whole again the chain goes on (liveness after the partitions).
//
// A scenario is its seed: which validator is the twin, the groups of each step and their length. The delivery is not
// deterministic (goroutines), so a seed gives the same kind of scenario, not the same run. TWINS_SEEDS sets how many,
// TWINS_SEED runs one.

func twinsSeeds() int {
	if v, err := strconv.Atoi(os.Getenv("TWINS_SEEDS")); err == nil && v > 0 {
		return v
	}
	if testing.Short() {
		return 2
	}
	return 3
}

// decisionsAgree checks every Commit of the honest validators: one block for a height. It gives the number of heights.
func (s *testSystem) decisionsAgree(t *testing.T, honest []int) int {
	t.Helper()
	s.commitMu.Lock()
	log := append([]commitRecord(nil), s.commitLog...)
	s.commitMu.Unlock()
	isHonest := map[int]bool{}
	for _, i := range honest {
		isHonest[i] = true
	}
	decided := map[uint64]commitRecord{}
	for _, r := range log {
		if !isHonest[r.from] {
			continue
		}
		if first, ok := decided[r.number]; ok {
			require.Equal(t, first.hash, r.hash, "validators %d and %d decided different blocks at height %d", first.from, r.from, r.number)
		} else {
			decided[r.number] = r
		}
	}
	// and the chains which they hold
	for _, i := range honest {
		for _, j := range honest {
			a, b := s.backends[i].commits(), s.backends[j].commits()
			for n := 0; n < len(a) && n < len(b); n++ {
				require.Equal(t, a[n].proposal.Hash(), b[n].proposal.Hash(), "validators %d and %d hold different blocks at height %d", i, j, n+1)
			}
		}
	}
	return len(decided)
}

func (s *testSystem) minCommits(of []int) int {
	min := int(^uint(0) >> 1)
	for _, i := range of {
		if n := len(s.backends[i].commits()); n < min {
			min = n
		}
	}
	return min
}

func TestTwins(t *testing.T) {
	first, last := 1, twinsSeeds()
	if v, err := strconv.Atoi(os.Getenv("TWINS_SEED")); err == nil && v > 0 { // one scenario, to run a failure again
		first, last = v, v
	}
	for seed := first; seed <= last; seed++ {
		seed := seed
		t.Run(fmt.Sprintf("seed-%d", seed), func(t *testing.T) { runTwins(t, int64(seed)) })
	}
}

func runTwins(t *testing.T, seed int64) {
	const timeout = 300
	rng := rand.New(rand.NewSource(seed))
	lossRng := rand.New(rand.NewSource(seed + 1)) // the messages lost: used under mu, by the goroutines of the network
	sys := newTestSystem(4, timeout)
	twinOf := rng.Intn(4)
	twin := sys.addTwin(twinOf, timeout)
	var honest []int
	for i := 0; i < 4; i++ {
		if i != twinOf {
			honest = append(honest, i)
		}
	}
	nodes := len(sys.backends)

	var mu sync.Mutex
	group := make([]int, nodes)
	loss := 0.0
	sys.setDrop(func(from, to int, msg *message) bool {
		mu.Lock()
		defer mu.Unlock()
		return group[from] != group[to] || (loss > 0 && lossRng.Float64() < loss)
	})
	set := func(groups []int, l float64) {
		mu.Lock()
		copy(group, groups)
		loss = l
		mu.Unlock()
	}
	partition := func() []int {
		g := make([]int, nodes)
		switch rng.Intn(4) {
		case 0:
		case 1:
			for i := range g {
				g[i] = rng.Intn(2)
			}
		case 2:
			for i := range g {
				g[i] = rng.Intn(3)
			}
		case 3:
			g[rng.Intn(nodes)] = 1
		}
		return g
	}

	sys.start(t)
	// the blocks of every height are given at the start (a request for a later height waits); the twin proposes another block
	// than the validator whose key it has
	const heights = 80
	for h := int64(1); h <= heights; h++ {
		for i, b := range sys.backends {
			salt := uint64(0)
			if i == twin {
				salt = 7
			}
			b, blk := b, makeBlockBy(h, salt, b.address)
			go func() { _ = b.events.Post(istanbul.RequestEvent{Proposal: blk}) }()
		}
	}
	for step := 0; step < 30; step++ {
		set(partition(), 0.05)
		time.Sleep(time.Duration(100+rng.Intn(300)) * time.Millisecond)
		sys.decisionsAgree(t, honest)
	}
	// the network is whole again: the twins go on, and the chain too
	set(make([]int, nodes), 0)
	before := sys.decisionsAgree(t, honest)
	want := sys.minCommits(honest) + 4
	deadline := time.Now().Add(120 * time.Second)
	for sys.minCommits(honest) < want && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		sys.decisionsAgree(t, honest)
	}
	require.GreaterOrEqual(t, sys.minCommits(honest), want, "seed %d: the chain did not go on after the partitions (twins %d and %d)", seed, twinOf, twin)
	sys.decisionsAgree(t, honest)
	t.Logf("seed %d: twins of validator %d, %d heights decided in the partitions, %d on", seed, twinOf, before, sys.minCommits(honest))
}
