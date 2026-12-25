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

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// A network of 4, 5 and 7 validators makes blocks: every one holds the same chain, every block has the QC of its parent
// (a quorum of valid signatures), the rounds go up by one, and the 3-chain rule finalizes all but the last blocks.
func TestHappyPath(t *testing.T) {
	for _, n := range []int{1, 4, 5, 7} {
		n := n
		t.Run(string(rune('0'+n))+" validators", func(t *testing.T) {
			h := newNetwork(t, n)
			for _, f := range h.hosts {
				f.start(t)
			}
			waitFor(t, "20 blocks", 30*time.Second, func() bool { return h.minHead() >= 20 })
			upto := h.sameChains(t, all(n), 3)
			require.GreaterOrEqual(t, upto, uint64(15))
			chain := h.hosts[0].chainOf()
			for _, b := range chain[1 : upto+1] {
				e, err := types.ExtractJolteonExtra(b.Header())
				require.NoError(t, err)
				assert.Equal(t, types.ChainedHotStuffLeader(h.addrs, e.Round), b.Coinbase(), "the leader of the round proposed it")
				if e.TC == nil {
					assert.Equal(t, e.QC.Round+1, e.Round, "no TC: the round follows the QC")
				} else {
					assert.Equal(t, e.TC.Round+1, e.Round, "a TC: the round follows it")
					assert.GreaterOrEqual(t, e.QC.Round, e.TC.MaxHighQCRound())
				}
			}
			// a timeout in the last rounds (a loaded machine has some) delays the commit until three rounds in a row are certified: the chain goes on
			// and the commit follows, so it is waited for
			for _, f := range h.hosts {
				f := f
				waitFor(t, "the 3-chain rule finalizes the chain but its last blocks", 30*time.Second, func() bool {
					f.mu.Lock()
					defer f.mu.Unlock()
					return f.finalized >= upto-4
				})
			}
		})
	}
}
