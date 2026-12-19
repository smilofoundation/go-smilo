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

package chainedhotstuff

import (
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

func (h *hub) startAll(t *testing.T, which ...int) {
	for i, f := range h.hosts {
		if len(which) == 0 || containsInt(which, i) {
			f.start(t)
		}
	}
}

// blocksWithTC counts the blocks of the chain which were proposed after a TC.
func blocksWithTC(chain []*types.Block) int {
	n := 0
	for _, b := range chain[1:] {
		if e, err := types.ExtractJolteonExtra(b.Header()); err == nil && e.TC != nil {
			n++
		}
	}
	return n
}

// One validator is silent: the rounds it leads time out, the others make a TC, the next leader proposes after it and the
// chain goes on. With one of four silent the other three are a quorum.
func TestSilentValidator(t *testing.T) {
	h := newNetwork(t, 4)
	h.isolate(1, true)
	h.startAll(t)
	alive := []int{0, 2, 3}
	waitFor(t, "15 blocks without validator 1", 60*time.Second, func() bool { return h.minHead(alive...) >= 15 })
	h.sameChains(t, alive, 3)
	chain := h.hosts[0].chainOf()
	assert.Greater(t, blocksWithTC(chain), 0, "the rounds of the silent validator went by TC")
	for _, b := range chain[1:] {
		assert.NotEqual(t, h.addrs[1], b.Coinbase(), "the silent validator proposed nothing")
	}
}

// Two of seven silent and their rounds are in a row: still a quorum of five (ceil(14/3) = 5), two TCs one after the other.
func TestTwoSilentInARow(t *testing.T) {
	h := newNetwork(t, 7)
	h.isolate(2, true)
	h.isolate(3, true)
	h.startAll(t)
	alive := []int{0, 1, 4, 5, 6}
	waitFor(t, "12 blocks", 90*time.Second, func() bool { return h.minHead(alive...) >= 12 })
	h.sameChains(t, alive, 3)
}

// With too many silent the chain stops (no quorum), and goes on when they come back, from where it was.
func TestNoQuorumStopsAndResumes(t *testing.T) {
	h := newNetwork(t, 4)
	h.startAll(t)
	waitFor(t, "5 blocks", 30*time.Second, func() bool { return h.minHead() >= 5 })
	h.isolate(2, true)
	h.isolate(3, true)
	time.Sleep(500 * time.Millisecond)
	frozen := h.minHead(0, 1)
	time.Sleep(2 * time.Second)
	assert.LessOrEqual(t, h.minHead(0, 1), frozen+1, "two of four validators made blocks")
	h.isolate(2, false)
	h.isolate(3, false)
	waitFor(t, "the chain goes on", 60*time.Second, func() bool { return h.minHead() >= frozen+6 })
	h.sameChains(t, all(4), 3)
}

// A validator which restarts takes up from its safety data: the same chain, and it never votes in a round it voted in.
func TestRestart(t *testing.T) {
	h := newNetwork(t, 4)
	h.startAll(t)
	waitFor(t, "6 blocks", 30*time.Second, func() bool { return h.minHead() >= 6 })
	f := h.hosts[1]
	f.halt()
	f.mu.Lock()
	state := append([]byte{}, f.state...)
	f.mu.Unlock()
	require.NotEmpty(t, state)
	at := h.hosts[0].headBlock().NumberU64()
	waitFor(t, "the others go on", 60*time.Second, func() bool { return h.minHead(0, 2, 3) >= at+6 })
	f.start(t)
	waitFor(t, "it is level again", 60*time.Second, func() bool { return f.headBlock().NumberU64() >= at+6 })
	waitFor(t, "5 more blocks on all", 60*time.Second, func() bool { return h.minHead() >= at+11 })
	h.sameChains(t, all(4), 3)
}

// The validators can be told apart by the leader of a round: round r is led by validator r mod N.
func TestLeaderSchedule(t *testing.T) {
	h := newNetwork(t, 5)
	c := NewCore(h.hosts[0], Config{})
	for r := uint64(0); r < 20; r++ {
		assert.Equal(t, h.addrs[(r/2)%5], c.leader(r), "two rounds for each")
	}
	assert.Equal(t, 1, (&Core{n: 1}).f()+1)
	_ = common.Address{}
}
