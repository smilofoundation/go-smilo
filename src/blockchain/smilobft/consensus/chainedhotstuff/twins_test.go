package chainedhotstuff

import (
	"fmt"
	"math/rand"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A Twins style test (Bano et al., "Twins: BFT Systems Made Robust"): one validator of four is two nodes with one key, each
// with its own state, and the network is cut into groups which change all the time, with messages lost. The two twins vote
// and propose independently, which an honest validator never does: they are a Byzantine validator. What has to hold: the
// blocks which the three honest validators committed are the same at every moment (safety, in asynchrony), and when the
// network is whole again the chain goes on (liveness after the partitions).
//
// A scenario is its seed: which validator is the twin, the groups of each step and their length. The delivery is not
// deterministic (goroutines), so a seed gives the same kind of scenario, not the same run. TWINS_SEEDS sets how many, TWINS_SEED
// runs one.

func twinsSeeds() int {
	if v, err := strconv.Atoi(os.Getenv("TWINS_SEEDS")); err == nil && v > 0 {
		return v
	}
	if testing.Short() {
		return 2
	}
	return 3
}

// committedAgree checks that the committed prefixes of the hosts are one chain.
func (h *hub) committedAgree(t *testing.T, of []int) uint64 {
	t.Helper()
	var best uint64
	type view struct {
		fin   uint64
		chain []string
	}
	views := map[int]view{}
	for _, i := range of {
		f := h.hosts[i]
		fin := f.FinalizedNumber()
		chain := f.chainOf()
		if uint64(len(chain)) <= fin {
			continue // the head is behind the commit, which it cannot be: the host is between two writes
		}
		v := view{fin: fin}
		for _, b := range chain[:fin+1] {
			v.chain = append(v.chain, b.Hash().Hex())
		}
		views[i] = v
		if fin > best {
			best = fin
		}
	}
	for _, i := range of {
		for _, j := range of {
			a, b := views[i], views[j]
			for n := 0; n < len(a.chain) && n < len(b.chain); n++ {
				require.Equal(t, a.chain[n], b.chain[n], "validators %d and %d committed different blocks at height %d", i, j, n)
			}
		}
	}
	return best
}

func (h *hub) minFinalized(of []int) uint64 {
	min := ^uint64(0)
	for _, i := range of {
		if f := h.hosts[i].FinalizedNumber(); f < min {
			min = f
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
	rng := rand.New(rand.NewSource(seed))
	lossRng := rand.New(rand.NewSource(seed + 1)) // the messages lost: used under mu, by the goroutines of the network
	h := newNetwork(t, 4)
	twinOf := rng.Intn(4)
	twin := h.addTwin(t, twinOf)
	var honest []int
	for i := 0; i < 4; i++ {
		if i != twinOf {
			honest = append(honest, i)
		}
	}
	nodes := len(h.hosts)

	var mu sync.Mutex
	group := make([]int, nodes)
	loss := 0.0
	h.drop = func(from, to int, payload []byte) bool {
		mu.Lock()
		defer mu.Unlock()
		return group[from] != group[to] || (loss > 0 && lossRng.Float64() < loss)
	}
	set := func(groups []int, l float64) {
		mu.Lock()
		copy(group, groups)
		loss = l
		mu.Unlock()
	}
	// the groups of a step: the whole network, two groups, three groups, or one node alone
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

	h.startAll(t)
	steps := 30
	for step := 0; step < steps; step++ {
		g := partition()
		set(g, 0.05)
		time.Sleep(time.Duration(100+rng.Intn(300)) * time.Millisecond)
		h.committedAgree(t, honest)
	}
	// the network is whole again: the twins go on, and the chain too
	set(make([]int, nodes), 0)
	before := h.committedAgree(t, honest)
	want := before + 6
	deadline := time.Now().Add(120 * time.Second)
	for h.minFinalized(honest) < want && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
		h.committedAgree(t, honest)
	}
	require.GreaterOrEqual(t, h.minFinalized(honest), want, "seed %d: the chain did not go on after the partitions (twin %d and %d)", seed, twinOf, twin)
	h.committedAgree(t, honest)
	t.Logf("seed %d: twins of validator %d, committed height %d before the end of the partitions, %d on", seed, twinOf, before, h.minFinalized(honest))
}
