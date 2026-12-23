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

	"go-smilo/src/blockchain/smilobft/core/types"
)

// A long run with the faults of a real network: messages are lost, they come late and out of order, and validators stop and
// start again (one at a time: three of four are a quorum), for as long as HOTSTUFF_LONG_RUN says (a Go duration; a short run
// of 20 seconds without it). Every second the committed blocks of all validators are compared; in each window of half a minute
// the chain must have committed something; at the end the network is whole again, the validators which are down start, and
// they all reach the same height. A failure prints its seed.

func longRunDuration() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("HOTSTUFF_LONG_RUN")); err == nil && d > 0 {
		return d
	}
	return 20 * time.Second
}

// state says where a node is: used when a window had no commit.
func (h *hub) state(of []int) string {
	out := ""
	for _, i := range of {
		f := h.hosts[i]
		f.b.mu.RLock()
		c := f.b.core
		f.b.mu.RUnlock()
		if c == nil {
			out += fmt.Sprintf(" [%d: stopped]", i)
			continue
		}
		c.mu.Lock()
		out += fmt.Sprintf(" [%d: round %d qc %d lock %d commit-round %d resends %d final %d inbox %d]", i, c.round, c.qcHigh.Round, c.lockRound, c.commitRound, c.resends, f.FinalizedNumber(), len(f.inbox))
		c.mu.Unlock()
	}
	return out
}

// syncFrom gives node i the blocks of the longest chain among the others, as the sync of the node does for a validator which was
// away (the engine fetches single blocks only): they are checked as any block is.
func (h *hub) syncFrom(t *testing.T, i int, from []int) {
	t.Helper()
	var best []*types.Block
	for _, j := range from {
		if j == i {
			continue
		}
		if c := h.hosts[j].chainOf(); len(c) > len(best) {
			best = c
		}
	}
	f := h.hosts[i]
	for _, b := range best {
		if b.NumberU64() == 0 {
			continue
		}
		if err := f.StoreBlock(b); err != nil {
			t.Logf("sync of node %d: block %d: %v", i, b.NumberU64(), err)
			return
		}
		_ = f.SetHead(b)
	}
	if len(best) > 0 {
		fin := h.hosts[from[0]].FinalizedNumber()
		for _, j := range from {
			if n := h.hosts[j].FinalizedNumber(); n > fin {
				fin = n
			}
		}
		f.mu.Lock()
		if fin > f.finalized {
			f.finalized = fin
		}
		f.mu.Unlock()
	}
}

func TestLongRun(t *testing.T) {
	total := longRunDuration()
	seed := time.Now().UnixNano()
	if v, err := strconv.ParseInt(os.Getenv("HOTSTUFF_LONG_SEED"), 10, 64); err == nil {
		seed = v
	}
	rng := rand.New(rand.NewSource(seed))       // the network: used under mu
	sched := rand.New(rand.NewSource(seed + 1)) // the stops and starts: the test goroutine only
	const n = 4
	h := newNetwork(t, n)
	var mu sync.Mutex
	loss := 0.08
	h.drop = func(from, to int, payload []byte) bool {
		mu.Lock()
		defer mu.Unlock()
		return loss > 0 && rng.Float64() < loss
	}
	h.delay = func(from, to int) time.Duration {
		mu.Lock()
		defer mu.Unlock()
		if loss == 0 {
			return 0
		}
		if rng.Intn(10) == 0 {
			return time.Duration(100+rng.Intn(300)) * time.Millisecond
		}
		return time.Duration(rng.Intn(60)) * time.Millisecond
	}
	h.startAll(t)

	up := all(n)
	down := -1
	var downUntil, nextCrash time.Time
	crashes := 0
	begin := time.Now()
	nextCrash = begin.Add(3 * time.Second)
	window := 30 * time.Second
	windowStart, windowBase := begin, uint64(0)
	var stalled int
	for time.Since(begin) < total {
		time.Sleep(time.Second)
		now := time.Now()
		h.committedAgree(t, up)
		if down >= 0 && now.After(downUntil) {
			h.syncFrom(t, down, up)
			h.hosts[down].start(t)
			down = -1
			nextCrash = now.Add(time.Duration(2+sched.Intn(5)) * time.Second)
		} else if down < 0 && now.After(nextCrash) {
			down = sched.Intn(n)
			h.hosts[down].halt()
			downUntil = now.Add(time.Duration(1+sched.Intn(4)) * time.Second)
			crashes++
		}
		if now.Sub(windowStart) >= window {
			best := h.committedAgree(t, up)
			if best <= windowBase {
				stalled++
				t.Logf("seed %d: no commit in the window at %v (best %d, base %d), down %d:%s", seed, now.Sub(begin).Round(time.Second), best, windowBase, down, h.state(up))
			}
			windowStart, windowBase = now, best
		}
	}
	// the network is whole again
	mu.Lock()
	loss = 0
	mu.Unlock()
	if down >= 0 {
		h.syncFrom(t, down, up)
		h.hosts[down].start(t)
	}
	best := h.committedAgree(t, up)
	deadline := time.Now().Add(2 * time.Minute)
	for h.minFinalized(up) < best+5 && time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond)
		h.committedAgree(t, up)
	}
	require.GreaterOrEqual(t, h.minFinalized(up), best+5, "seed %d: the validators did not go on together after the faults", seed)
	final := h.committedAgree(t, up)
	require.Zero(t, stalled, "seed %d: windows of %v without a commit", seed, window)
	t.Logf("seed %d: %v, %d stops, committed height %d (%.1f blocks a minute)", seed, time.Since(begin).Round(time.Second), crashes, final, float64(final)/time.Since(begin).Minutes())
}
