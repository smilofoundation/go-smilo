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

// A long run with the faults of a real network: messages are lost (8%), they come late and out of order, and validators stop
// and start again, one at a time (three of four are a quorum), for as long as HOTSTUFF_LONG_RUN says (a Go duration; 20
// seconds without it). Every second what the validators decided is compared; in each window of half a minute the chain must
// have gained a block; at the end the network is whole again, the validator which is down starts, and they all reach the
// same height. A failure prints its seed (HOTSTUFF_LONG_SEED runs it again, as far as the clock allows) and where every
// validator is; HOTSTUFF_LONG_WIRE=1 prints every message, HOTSTUFF_TEST_LOG=1 the log of the cores.
//
// The network has no spare validator: while one is stopped, or has just started and is in a view of its own, one lost
// message fails a view, and a failed view costs its timeout. With a stop every 2 to 6 seconds and views of up to 5 seconds
// (the setting of the other tests) about half of the runs of 4 to 7 minutes had a window of half a minute without a block,
// one of them 22 failed views at one height, all four validators up and each with the request; in the wire log of one such
// run (height 7) a validator was stopped or restarting in each of the failed views. With a stop every 6 to 16 seconds and
// views of at most 2 seconds 12 of 12 runs of 4 minutes had no such window. A validator which was down takes the blocks it
// missed from a
// peer, as a node does (the engine does not fetch blocks: the sync of the eth protocol does).

func longRunDuration() time.Duration {
	if d, err := time.ParseDuration(os.Getenv("HOTSTUFF_LONG_RUN")); err == nil && d > 0 {
		return d
	}
	return 20 * time.Second
}

func (s *testSystem) maxCommits(of []int) int {
	max := 0
	for _, i := range of {
		if n := len(s.backends[i].commits()); n > max {
			max = n
		}
	}
	return max
}

// catchUp gives validator i the blocks which the others committed and it has not.
func (s *testSystem) catchUp(i int, from []int) {
	b := s.backends[i]
	for _, j := range from {
		if j == i {
			continue
		}
		have := len(b.commits())
		theirs := s.backends[j].commits()
		if len(theirs) > have {
			for _, c := range theirs[have:] {
				b.adopt(c)
			}
		}
	}
}

// state says where each validator is: used when a window had no block.
func (s *testSystem) state(of []int, stopped map[int]bool) string {
	out := ""
	for _, i := range of {
		b := s.backends[i]
		if stopped[i] {
			out += fmt.Sprintf(" [%d: stopped, decided %d]", i, len(b.commits()))
		} else if v := b.engine.currentView(); v != nil {
			c := b.engine
			c.pendingRequestsMu.Lock()
			queued := c.pendingRequests.Size()
			c.pendingRequestsMu.Unlock()
			own := "none"
			if r := c.current.pendingRequest; r != nil {
				own = fmt.Sprint(r.Proposal.Number())
			}
			out += fmt.Sprintf(" [%d: height %d view %d decided %d, request of the height %s, %d queued]", i, v.Sequence, v.Round, len(b.commits()), own, queued)
		} else {
			out += fmt.Sprintf(" [%d: no view, decided %d]", i, len(b.commits()))
		}
	}
	return out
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
	sys := newTestSystem(n, 300)
	for _, b := range sys.backends {
		b.engine.config.MaxTimeout = 2 // a view lasts 2 seconds at most (5 in the other tests): the network has no spare validator, so a view which fails costs its timeout
	}
	var mu sync.Mutex
	loss := 0.08
	wire := os.Getenv("HOTSTUFF_LONG_WIRE") != "" // every message, for a run which stalls
	sys.setDrop(func(from, to int, msg *message) bool {
		mu.Lock()
		defer mu.Unlock()
		lost := loss > 0 && rng.Float64() < loss
		if wire {
			names := []string{"PROPOSE", "VOTE", "QC", "NEWVIEW", "TIMEOUT"}
			what := fmt.Sprint(msg.Code)
			if msg.Code < uint64(len(names)) {
				what = names[msg.Code]
			}
			detail := ""
			switch msg.Code {
			case msgVote:
				var v voteMsg
				if rlpDecode(msg.Msg, &v) == nil {
					detail = fmt.Sprintf("phase %d view %v/%v", v.Phase, v.View.Sequence, v.View.Round)
				}
			case msgPropose:
				var v proposeMsg
				if rlpDecode(msg.Msg, &v) == nil {
					detail = fmt.Sprintf("view %v/%v justify %d", v.View.Sequence, v.View.Round, len(v.Justify))
				}
			case msgNewView:
				var v newViewMsg
				if rlpDecode(msg.Msg, &v) == nil {
					detail = fmt.Sprintf("view %v/%v highqc %d", v.View.Sequence, v.View.Round, len(v.HighQC))
				}
			case msgTimeout:
				var v timeoutMsg
				if rlpDecode(msg.Msg, &v) == nil {
					detail = fmt.Sprintf("view %v/%v", v.View.Sequence, v.View.Round)
				}
			}
			fmt.Printf("WIRE %s %s %d->%d lost=%v %s\n", time.Now().Format("15:04:05.000"), what, from, to, lost, detail)
		}
		return lost
	})
	sys.mu.Lock()
	sys.delay = func(from, to int) time.Duration {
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
	sys.mu.Unlock()
	sys.start(t)

	// the requests of the heights, ahead of the chain
	posted := int64(0)
	post := func(only ...int) {
		ids := only
		if len(ids) == 0 {
			ids = allIDs(n)
		}
		head := int64(sys.maxCommits(allIDs(n)))
		for h := head + 1; h <= head+10; h++ {
			for _, i := range ids {
				if len(only) == 0 && h <= posted {
					continue
				}
				b, blk := sys.backends[i], sys.blockOf(i, h)
				go func() { _ = b.events.Post(istanbul.RequestEvent{Proposal: blk}) }()
			}
			if len(only) == 0 && h > posted {
				posted = h
			}
		}
	}
	post()

	up := allIDs(n)
	down := -1
	var downUntil, nextCrash time.Time
	crashes := 0
	begin := time.Now()
	nextCrash = begin.Add(3 * time.Second)
	window := 30 * time.Second
	windowStart, windowBase := begin, 0
	stalled := 0
	restart := func(i int) {
		b := sys.backends[i]
		b.loadFrom = b.state
		sys.catchUp(i, allIDs(n))
		require.NoError(t, b.engine.Start())
		post(i)
	}
	for time.Since(begin) < total {
		time.Sleep(time.Second)
		now := time.Now()
		sys.decisionsAgree(t, up)
		post()
		if down >= 0 && now.After(downUntil) {
			restart(down)
			down = -1
			nextCrash = now.Add(time.Duration(6+sched.Intn(11)) * time.Second)
		} else if down < 0 && now.After(nextCrash) {
			down = sched.Intn(n)
			require.NoError(t, sys.backends[down].engine.Stop())
			downUntil = now.Add(time.Duration(1+sched.Intn(4)) * time.Second)
			crashes++
		}
		if now.Sub(windowStart) >= window {
			best := sys.maxCommits(up)
			if best <= windowBase {
				stalled++
				t.Logf("seed %d: no block in the window at %v (best %d, base %d), down %d:%s", seed, now.Sub(begin).Round(time.Second), best, windowBase, down, sys.state(up, map[int]bool{down: true}))
			}
			windowStart, windowBase = now, best
		}
	}
	// the network is whole again
	mu.Lock()
	loss = 0
	mu.Unlock()
	if down >= 0 {
		restart(down)
	}
	best := sys.maxCommits(up)
	want := best + 5
	deadline := time.Now().Add(2 * time.Minute)
	for sys.minCommits(up) < want && time.Now().Before(deadline) {
		time.Sleep(200 * time.Millisecond)
		post()
		sys.decisionsAgree(t, up)
	}
	require.GreaterOrEqual(t, sys.minCommits(up), want, "seed %d: the validators did not go on together after the faults", seed)
	final := sys.decisionsAgree(t, up)
	require.Zero(t, stalled, "seed %d: windows of %v without a block", seed, window)
	t.Logf("seed %d: %v, %d stops, %d heights decided (%.1f blocks a minute)", seed, time.Since(begin).Round(time.Second), crashes, final, float64(final)/time.Since(begin).Minutes())
}
