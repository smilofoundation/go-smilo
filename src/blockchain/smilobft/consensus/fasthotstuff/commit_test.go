package fasthotstuff

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// The timer grows with the rounds which pass without a commit, also while certificates are made: a round which needs a little
// more than the timer would else time out every other time, and no rounds in a row would be certified.
func TestTimerGrowsWithoutACommit(t *testing.T) {
	c := newScene(t, 4).c
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.BlockPeriod, c.cfg.RoundTimeout = 0, time.Second
	c.round, c.qcHigh = 100, &types.FastHotStuffQC{Round: 99}
	for since, want := range map[uint64]time.Duration{1: time.Second, 15: time.Second, 16: 2 * time.Second, 32: 4 * time.Second} {
		c.commitRound = 100 - since
		assert.Equal(t, want, c.timerLocked(), "%d rounds after the last commit", since)
	}
}

// The committed block of a node which starts is the final one of its chain: a certificate of an old block, which anyone can
// send again, must not put the finalized block back.
func TestStartKeepsTheFinalBlock(t *testing.T) {
	h := newNetwork(t, 4)
	h.hosts[0].finalized = 7
	c := NewCore(&recorder{fakeHost: h.hosts[0]}, Config{RoundTimeout: time.Hour})
	require.NoError(t, c.Start(h.genesis))
	defer c.Stop()
	assert.Equal(t, uint64(7), c.Committed())
}
