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

package monadbft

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

// Networks of 4, 5 and 7 validators make blocks: every one holds the same chain, each block has the QC of its parent (a quorum of
// valid signatures), the views of the blocks go up, and the rules commit all but the last blocks.
func TestHappyPath(t *testing.T) {
	for _, n := range []int{4, 5, 7} {
		n := n
		t.Run(string(rune('0'+n))+" validators", func(t *testing.T) {
			h := newNetwork(t, n)
			h.lagCap = 3
			h.startAll(t)
			waitFor(t, "20 blocks", 40*time.Second, func() bool { return h.minHead() >= 20 })
			upto := h.sameChains(t, all(n), 3)
			require.GreaterOrEqual(t, upto, uint64(15))
			chain := h.hosts[0].chainOf()
			var last uint64
			for _, b := range chain[1 : upto+1] {
				e, err := types.ExtractMonadExtra(b.Header())
				require.NoError(t, err)
				assert.Equal(t, h.addrs[e.BlockView%uint64(n)], b.Coinbase(), "the leader of the view proposed it")
				assert.Greater(t, e.BlockView, last, "the views of the blocks go up")
				assert.Greater(t, e.BlockView, e.QC.View)
				last = e.BlockView
			}
			for _, f := range h.hosts {
				f := f
				// a timeout in the last rounds delays the commit: the chain goes on and the commit follows, so it is waited for
				waitFor(t, "the 2-chain rule commits the chain but its last blocks", 30*time.Second, func() bool {
					f.mu.Lock()
					defer f.mu.Unlock()
					return f.finalized >= upto-3
				})
				f.mu.Lock()
				fin, safe := f.finalized, f.safe
				f.mu.Unlock()
				assert.GreaterOrEqual(t, safe, fin, "the speculative commit is not behind the commit")
			}
		})
	}
}

// One validator is silent: its views time out, the others make a TC, the next leader goes on with it.
func TestSilentValidator(t *testing.T) {
	h := newNetwork(t, 4)
	h.isolate(1, true)
	h.startAll(t)
	alive := []int{0, 2, 3}
	waitFor(t, "15 blocks without validator 1", 90*time.Second, func() bool { return h.minHead(alive...) >= 15 })
	h.sameChains(t, alive, 3)
	for _, b := range h.hosts[0].chainOf()[1:] {
		assert.NotEqual(t, h.addrs[1], b.Coinbase(), "the silent validator proposed nothing")
	}
}

// Two of seven silent in a row: still a quorum of five.
func TestTwoSilentInARow(t *testing.T) {
	h := newNetwork(t, 7)
	h.isolate(2, true)
	h.isolate(3, true)
	h.startAll(t)
	alive := []int{0, 1, 4, 5, 6}
	waitFor(t, "12 blocks", 120*time.Second, func() bool { return h.minHead(alive...) >= 12 })
	h.sameChains(t, alive, 3)
}

// Without a quorum the chain stops, and goes on when the validators are back.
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
	waitFor(t, "the chain goes on", 90*time.Second, func() bool { return h.minHead() >= frozen+6 })
	h.sameChains(t, all(4), 3)
}

// A validator which restarts takes up from its safety data.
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
	waitFor(t, "the others go on", 90*time.Second, func() bool { return h.minHead(0, 2, 3) >= at+6 })
	f.start(t)
	waitFor(t, "it is level again", 90*time.Second, func() bool { return f.headBlock().NumberU64() >= at+6 })
	waitFor(t, "5 more blocks on all", 90*time.Second, func() bool { return h.minHead() >= at+11 })
	h.sameChains(t, all(4), 3)
}

// With five validators one of which is silent a quorum is every validator which is up. The validator before the silent one is the leader of
// the view whose votes also go to the silent leader of the next view; it counts them itself and broadcasts the QC (the backup QC,
// fastrecovery.go), so the view of the silent one times out with that QC, and the validator after the silent one makes a block of its own
// on it. Without the backup QC (noFastRecovery, TestSilentValidatorOfFiveWithoutTheBackupQC) no QC of that view is made, the TC carries its
// block as the high tip, and the validator after the silent one proposes that block again and makes none of its own.
func TestSilentValidatorOfFive(t *testing.T) {
	h := newNetwork(t, 5)
	h.isolate(0, true)
	h.startAll(t)
	alive := []int{1, 2, 3, 4}
	waitFor(t, "25 blocks", 120*time.Second, func() bool { return h.minHead(alive...) >= 25 })
	authors := map[common.Address]int{}
	for _, b := range h.hosts[1].chainOf()[1:] {
		authors[b.Coinbase()]++
	}
	assert.Zero(t, authors[h.addrs[0]], "the silent validator made no block")
	for _, i := range []int{1, 2, 3, 4} {
		assert.NotZero(t, authors[h.addrs[i]], "validator %d made blocks", i)
	}
}

// The same without the backup QC and the QC of the tip votes: the validator after the silent one never makes a block.
func TestSilentValidatorOfFiveWithoutTheBackupQC(t *testing.T) {
	h := newNetwork(t, 5)
	for _, f := range h.hosts {
		f.b.noFastRecovery = true // before the core starts
	}
	h.isolate(0, true)
	h.startAll(t)
	alive := []int{1, 2, 3, 4}
	waitFor(t, "25 blocks", 120*time.Second, func() bool { return h.minHead(alive...) >= 25 })
	authors := map[common.Address]int{}
	for _, b := range h.hosts[1].chainOf()[1:] {
		authors[b.Coinbase()]++
	}
	assert.Zero(t, authors[h.addrs[0]], "the silent validator made no block")
	assert.Zero(t, authors[h.addrs[1]], "nor did the one after it")
	for _, i := range []int{2, 3, 4} {
		assert.NotZero(t, authors[h.addrs[i]], "validator %d made blocks", i)
	}
}
