package monadbft

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// The timer grows with the views which pass without a commit, also while certificates are made: a view which needs a little
// more than the timer would else time out every other time, and no views in a row would be certified.
func TestTimerGrowsWithoutACommit(t *testing.T) {
	c := newScene(t, 4).c
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg.BlockPeriod, c.cfg.RoundTimeout = 0, time.Second
	c.view, c.highQC = 100, &types.MonadQC{View: 99}
	for since, want := range map[uint64]time.Duration{1: time.Second, 15: time.Second, 16: 2 * time.Second, 32: 4 * time.Second} {
		c.commitRound = 100 - since
		assert.Equal(t, want, c.timerLocked(), "%d views after the last commit", since)
	}
}
