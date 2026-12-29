//go:build faulty

package monadbft

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The leader which is made to drop the tail makes its block on the QC of the grandparent: what the proposal after a QC does not do.
func TestTailDropMakesTheBlockOnTheGrandparent(t *testing.T) {
	s := newScene(t, 4)
	s.c.mu.Lock()
	s.c.faults.kind = FaultTailDrop
	s.c.mu.Unlock()
	hp := s.happy(3)
	for v := 1; v <= 3; v++ {
		s.propose(hp.props[v-1])
	}
	s.deliver(3, msgQC, hp.qcs[3]) // this validator leads the view 4
	require.Equal(t, uint64(4), s.view())
	need := s.c.Snapshot().Need
	require.NotNil(t, need)
	assert.Equal(t, uint64(2), need.QC.View, "the QC of the view 2 and not of the view 3")
	assert.Equal(t, hp.blocks[2].Hash(), need.QC.BlockHash)
}
