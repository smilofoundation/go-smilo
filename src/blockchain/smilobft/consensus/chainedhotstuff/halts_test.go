package chainedhotstuff

import (
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/rlp"
)

func messageCode(payload []byte) uint8 {
	var e envelope
	_ = rlp.DecodeBytes(payload, &e)
	return e.Code
}

// onlyTimeouts loses every proposal and vote: the rounds go on by timeout certificates and no block is made.
func (h *hub) onlyTimeouts(on bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.drop = nil
	if on {
		h.drop = func(_, _ int, p []byte) bool { c := messageCode(p); return c == msgProposal || c == msgVote }
	}
}

func (h *hub) roundOf(i int) uint64 { return h.hosts[i].b.core.Snapshot().Round }

// waitBlocks waits for blocks on the validators: the chain is alive.
func (h *hub) waitBlocks(t *testing.T, ids ...int) {
	t.Helper()
	waitFor(t, "blocks after the network heals", 60*time.Second, func() bool {
		for _, i := range ids {
			if h.hosts[i].headBlock().NumberU64() < 4 {
				return false
			}
		}
		return true
	})
}

// A validator which was cut off while the others went through more than maxAhead rounds without a block has to follow
// them: its vote is needed once another one stops.
func TestFarBehindWithoutBlocks(t *testing.T) {
	h := newNetwork(t, 4)
	for _, f := range h.hosts {
		f.b.timeout = 4 * time.Millisecond
	}
	h.isolate(3, true)
	h.onlyTimeouts(true)
	h.startAll(t)
	waitFor(t, "rounds far ahead", 60*time.Second, func() bool { return h.roundOf(0) > maxAhead+8 })
	h.hosts[1].halt()
	h.onlyTimeouts(false)
	h.isolate(3, false)
	h.waitBlocks(t, 0, 2, 3)
}

// The validators which entered a round by a timeout certificate still have it after a restart: one which did not get it
// can only follow by it.
func TestTimeoutCertificateKeptOverRestart(t *testing.T) {
	h := newNetwork(t, 4)
	h.isolate(3, true)
	h.onlyTimeouts(true)
	h.startAll(t)
	waitFor(t, "rounds", 60*time.Second, func() bool { return h.roundOf(0) >= 4 && h.roundOf(2) >= 4 })
	for _, i := range []int{0, 1, 2} {
		h.hosts[i].halt()
	}
	h.onlyTimeouts(false)
	h.isolate(3, false)
	h.hosts[0].start(t)
	h.hosts[2].start(t)
	h.waitBlocks(t, 0, 2, 3)
}
