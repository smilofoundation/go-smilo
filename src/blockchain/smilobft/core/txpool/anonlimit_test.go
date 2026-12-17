package txpool

import (
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/params"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func testPolicy() AnonPolicy {
	return AnonPolicy{Burst: 4, PerSecond: 2, StrikeLimit: 3, StrikeLeak: 1, Keep: time.Minute, MaxPeers: 3}
}

func TestAnonPolicyOfIsFromTheLanes(t *testing.T) {
	p := AnonPolicyOf(24, 8)
	require.Equal(t, float64(256), p.Burst, "four blocks of the lanes twice is 256 for the defaults")
	require.Equal(t, float64(64), p.PerSecond)
	big := AnonPolicyOf(255, 255)
	require.Equal(t, float64(4080), big.Burst, "a pool of 2040 operations twice")
	require.Equal(t, float64(1020), big.PerSecond)
	require.GreaterOrEqual(t, AnonPolicyOf(1, 1).Burst, float64(256), "never below 256")
	require.Equal(t, float64(32), p.StrikeLimit)
	require.Equal(t, float64(1), p.StrikeLeak)
	require.Equal(t, 5*time.Minute, p.Keep)
	require.Equal(t, 1024, p.MaxPeers)
	require.True(t, p.Enabled())
	require.False(t, AnonPolicy{}.Enabled())
	require.Nil(t, NewAnonLimiter(AnonPolicy{}, nil))
}

func TestAnonLimiterNilLetsEverythingThrough(t *testing.T) {
	var l *AnonLimiter
	for i := 0; i < 1000; i++ {
		require.True(t, l.Take("a"))
	}
	require.False(t, l.Strike("a", 1000))
	require.Zero(t, l.Len())
}

func TestAnonLimiterBucket(t *testing.T) {
	c := &fakeClock{t: time.Unix(1000, 0)}
	l := NewAnonLimiter(testPolicy(), c.now)
	for i := 0; i < 4; i++ {
		require.True(t, l.Take("a"), "burst %d", i)
	}
	require.False(t, l.Take("a"), "the bucket is empty")
	require.True(t, l.Take("b"), "another peer has its own bucket")
	c.add(500 * time.Millisecond) // one token
	require.True(t, l.Take("a"))
	require.False(t, l.Take("a"))
	c.add(time.Hour) // never above the burst
	for i := 0; i < 4; i++ {
		require.True(t, l.Take("a"))
	}
	require.False(t, l.Take("a"))
}

func TestAnonLimiterStrikesLeakAndDrop(t *testing.T) {
	c := &fakeClock{t: time.Unix(1000, 0)}
	l := NewAnonLimiter(testPolicy(), c.now)
	require.False(t, l.Strike("a", 3), "at the limit is not over it")
	require.True(t, l.Strike("a", 1), "over")
	require.False(t, l.Strike("b", 1), "another peer is untouched")
	c.add(2 * time.Second) // 2 leak: 4 -> 2
	require.False(t, l.Strike("a", 1), "3 is not over 3")
	require.True(t, l.Strike("a", 1))
	c.add(time.Hour)
	require.False(t, l.Strike("a", 3), "all leaked")
	require.False(t, l.Strike("a", 0))
	require.False(t, l.Strike("a", -5), "a negative number takes nothing and gives nothing")
}

func TestAnonLimiterKeepsTheStateAfterTheDropAndForgetsLater(t *testing.T) {
	c := &fakeClock{t: time.Unix(1000, 0)}
	pol := testPolicy()
	pol.StrikeLeak = 0.0001 // nothing leaks in the test: only Keep can make a peer start clean
	l := NewAnonLimiter(pol, c.now)
	require.True(t, l.Strike("a", 10))
	require.True(t, l.Over("a"))
	c.add(30 * time.Second) // inside Keep: the same node ID comes back, and is still over
	require.True(t, l.Over("a"))
	require.True(t, l.Strike("a", 1), "it does not start clean")
	c.add(2 * time.Minute) // longer than Keep: forgotten
	require.False(t, l.Over("a"))
	require.False(t, l.Strike("a", 1))
}

func TestAnonLimiterOver(t *testing.T) {
	c := &fakeClock{t: time.Unix(1000, 0)}
	l := NewAnonLimiter(testPolicy(), c.now)
	require.False(t, l.Over("never seen"))
	require.Zero(t, l.Len(), "asking creates no state")
	l.Strike("a", 3)
	require.False(t, l.Over("a"), "at the limit is not over")
	l.Strike("a", 1)
	require.True(t, l.Over("a"))
	c.add(2 * time.Second)
	require.False(t, l.Over("a"), "leaked")
	var nilLimiter *AnonLimiter
	require.False(t, nilLimiter.Over("a"))
}

func TestAnonLimiterIsForStageBChainsOnly(t *testing.T) {
	require.Nil(t, AnonLimiterFor(nil))
	require.Nil(t, AnonLimiterFor(params.TestChainConfig), "a chain with no ZBFT has none")
	require.Nil(t, AnonLimiterFor(&params.ChainConfig{ZBFT: &params.ZBFTConfig{}}), "ZBFT stage A has none")
	l := AnonLimiterFor(&params.ChainConfig{ZBFT: &params.ZBFTConfig{StageB: &params.ZBFTStageB{}}})
	require.NotNil(t, l)
	for i := 0; i < 256; i++ {
		require.True(t, l.Take("a"), "the burst of the defaults is 256")
	}
	require.False(t, l.Take("a"))
}

func TestAnonLimiterBoundsThePeers(t *testing.T) {
	c := &fakeClock{t: time.Unix(1000, 0)}
	l := NewAnonLimiter(testPolicy(), c.now)
	for i := 0; i < 20; i++ {
		c.add(time.Second)
		l.Take(fmt.Sprint("p", i))
		require.LessOrEqual(t, l.Len(), 3)
	}
	// the oldest goes first: the last three are kept
	l.mu.Lock()
	for i := 17; i < 20; i++ {
		require.Contains(t, l.peers, fmt.Sprint("p", i))
	}
	l.mu.Unlock()
}

func TestAnonLimiterIsSafeUnderParallelPeers(t *testing.T) {
	l := NewAnonLimiter(AnonPolicy{Burst: 50, PerSecond: 10, StrikeLimit: 5, StrikeLeak: 1, Keep: time.Minute, MaxPeers: 8}, nil)
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			id := fmt.Sprint("p", g%12)
			for i := 0; i < 500; i++ {
				l.Take(id)
				l.Strike(id, 1)
			}
		}(g)
	}
	wg.Wait()
	require.LessOrEqual(t, l.Len(), 8)
}
