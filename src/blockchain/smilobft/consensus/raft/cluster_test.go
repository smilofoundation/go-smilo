// Copyright 2017 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package raft

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func startAll(t *testing.T, h *hub) {
	for _, m := range h.members {
		m.start(t)
	}
}

// Every member holds the same blocks, in clusters of one, three and five.
func TestClusterOrdersBlocks(t *testing.T) {
	for _, n := range []int{1, 3, 5} {
		n := n
		t.Run(string(rune('0'+n))+" members", func(t *testing.T) {
			h := newCluster(t, n)
			startAll(t, h)
			waitFor(t, "15 blocks on every member", 30*time.Second, func() bool { return h.minHead() >= 15 })
			h.sameChains(t)
			for _, m := range h.members {
				// every block is signed by a member, and the coinbase is that member
				for i := uint64(1); i <= 15; i++ {
					require.NoError(t, m.b.verifySigner(m.chain.at(i).Header()))
				}
			}
		})
	}
}

// The leader stops: the others elect another one, the chain goes on, and the member which comes back catches up
// from the log of the leader.
func TestLeaderFailover(t *testing.T) {
	h := newCluster(t, 3)
	startAll(t, h)
	waitFor(t, "a leader and 5 blocks", 30*time.Second, func() bool { return h.leader() != nil && h.minHead() >= 5 })
	old := h.leader()
	old.halt()
	at := old.chain.head().NumberU64()
	waitFor(t, "a new leader and 10 more blocks", 30*time.Second, func() bool {
		l := h.leader()
		return l != nil && l != old && h.members[(old.idx+1)%3].chain.head().NumberU64() >= at+10
	})
	assert.NotEqual(t, "leader", old.b.role())

	old.start(t)
	waitFor(t, "the old leader caught up", 30*time.Second, func() bool {
		return old.chain.head().NumberU64() >= at+10
	})
	waitFor(t, "5 more blocks", 30*time.Second, func() bool { return h.minHead() >= at+15 })
	h.sameChains(t)
}

// A leader which is cut off from the others cannot reach a quorum: it stops leading (CheckQuorum), the others elect, and
// when the cut is mended the three hold the same blocks.
func TestPartitionedLeaderStepsDown(t *testing.T) {
	h := newCluster(t, 3)
	startAll(t, h)
	waitFor(t, "a leader and 5 blocks", 30*time.Second, func() bool { return h.leader() != nil && h.minHead() >= 5 })
	old := h.leader()
	h.isolate(old.idx, true)
	waitFor(t, "the isolated leader steps down", 30*time.Second, func() bool { return old.b.role() != "leader" })
	other := h.members[(old.idx+1)%3]
	at := other.chain.head().NumberU64()
	waitFor(t, "the others go on", 30*time.Second, func() bool { return other.chain.head().NumberU64() >= at+8 })
	// the one which was cut off has not moved past what the log committed before the cut
	assert.LessOrEqual(t, old.chain.head().NumberU64(), at+1)

	h.isolate(old.idx, false)
	waitFor(t, "the three converge", 30*time.Second, func() bool {
		return h.minHead() >= at+8 && old.chain.head().NumberU64() == other.chain.head().NumberU64()
	})
	h.sameChains(t)
}

// The whole cluster restarts from its logs: the chain goes on from where it was, with no block twice and none missing.
func TestRestartOfTheWholeCluster(t *testing.T) {
	h := newCluster(t, 3)
	startAll(t, h)
	waitFor(t, "10 blocks", 30*time.Second, func() bool { return h.minHead() >= 10 })
	for _, m := range h.members {
		m.halt()
	}
	before := h.sameChains(t)
	startAll(t, h)
	waitFor(t, "10 more blocks", 30*time.Second, func() bool { return h.minHead() >= before+10 })
	h.sameChains(t)
}

// A member which was away for longer than the log is kept for gets a snapshot, which has no blocks: the blocks come
// through the sync of the node, which the test does by hand, and the log goes on after them.
func TestSnapshotCatchUp(t *testing.T) {
	old := compactWindow
	compactWindow = 4
	t.Cleanup(func() { compactWindow = old }) // registered first, so it runs after the engines of the cluster are stopped

	h := newCluster(t, 3)
	startAll(t, h)
	waitFor(t, "3 blocks", 30*time.Second, func() bool { return h.minHead() >= 3 })
	away := h.members[2]
	appliedAway := away.b.nd.applied.Load()
	away.halt()
	at := away.chain.head().NumberU64()
	waitFor(t, "40 blocks without it", 60*time.Second, func() bool { return h.members[0].chain.head().NumberU64() >= at+40 })
	// the log of the leader does not have the entries which the member needs: it needs a snapshot
	waitFor(t, "the leader cut its log past the member", 30*time.Second, func() bool {
		first, _ := h.leader().b.nd.mem.FirstIndex()
		return first > appliedAway+1
	})

	away.start(t)
	// the sync of the node: blocks from a member which has them
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(50 * time.Millisecond):
			}
			src := h.members[0].chain
			for n := away.chain.head().NumberU64() + 1; n <= src.head().NumberU64(); n++ {
				if err := away.insert(src.at(n)); err != nil {
					break
				}
			}
		}
	}()
	waitFor(t, "the member is level", 60*time.Second, func() bool {
		return away.chain.head().NumberU64() >= h.members[0].chain.head().NumberU64()-1
	})
	target := h.members[0].chain.head().NumberU64() + 5
	waitFor(t, "5 more blocks on all", 60*time.Second, func() bool { return h.minHead() >= target })
	h.sameChains(t)
	snap, err := away.b.nd.mem.Snapshot()
	require.NoError(t, err)
	assert.Greater(t, snap.Metadata.Index, appliedAway, "the member got a snapshot")
}

// The role and the cluster of the RPC.
func TestAPI(t *testing.T) {
	h := newCluster(t, 3)
	api := &API{b: h.members[0].b}
	assert.Equal(t, "stopped", api.Role())
	startAll(t, h)
	waitFor(t, "a leader", 30*time.Second, func() bool { return h.leader() != nil })
	c := api.Cluster()
	assert.Equal(t, Warning, c.Warning)
	assert.True(t, c.Running)
	assert.Len(t, c.Members, 3)
	assert.Equal(t, uint64(1), c.ID)
	l := h.leader()
	waitFor(t, "the leader is known to the first member", 10*time.Second, func() bool { return api.Leader() == l.b.address })
}
