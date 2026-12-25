//go:build faulty

package fasthotstuff

import (
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"

	"go-smilo/src/blockchain/smilobft/consensus/jevid"
)

// A leader which seals a second block of its round and votes for both (fault_on.go, FaultEquivocate): the three others go on,
// agree on the chain, and keep evidence which names the faulty validator and nobody else, for the proposals and for the votes.
//
//	go test -tags faulty -run TestEquivocatingValidator ./src/blockchain/smilobft/consensus/fasthotstuff/
func TestEquivocatingValidator(t *testing.T) {
	for _, bls := range []bool{false, true} {
		bls := bls
		name := "ecdsa"
		if bls {
			name = "bls"
		}
		t.Run(name, func(t *testing.T) {
			const bad = 1
			h := newNetwork(t, 4)
			if bls {
				h = newNetworkBLS(t, 4)
			}
			stores := make([]*jevid.Store, len(h.hosts))
			for i, f := range h.hosts {
				stores[i] = newStore()
				f.b.evidence = stores[i]
			}
			h.startAll(t)
			core := h.hosts[bad].b.core
			core.mu.Lock()
			core.faults.kind = FaultEquivocate
			core.mu.Unlock()

			honest := []int{0, 2, 3}
			waitFor(t, "20 blocks without the faulty validator's help", 120*time.Second, func() bool { return h.minHead(honest...) >= 20 })
			h.sameChains(t, honest, 3)
			waitFor(t, "proposal evidence on every honest node", 60*time.Second, func() bool {
				for _, i := range honest {
					if !has(stores[i], jevid.KindProposal) {
						return false
					}
				}
				return true
			})
			waitFor(t, "vote evidence on a node", 60*time.Second, func() bool {
				for _, i := range honest {
					if has(stores[i], jevid.KindVote) {
						return true
					}
				}
				return false
			})
			for _, i := range honest {
				c := h.hosts[i].b.core
				c.mu.Lock()
				for _, e := range stores[i].All() {
					assert.NoError(t, e.Check(c.resolver()), "node %d: %s of round %d", i, e.Kind, e.Round)
					assert.Equal(t, []common.Address{h.addrs[bad]}, e.Validators, "node %d: %s of round %d names an honest validator", i, e.Kind, e.Round)
				}
				c.mu.Unlock()
			}
		})
	}
}

func has(s *jevid.Store, kind string) bool {
	for _, e := range s.All() {
		if e.Kind == kind {
			return true
		}
	}
	return false
}

// A leader which sends a proposal with a broken QC in place of its own (fault_on.go, FaultBadProposal): the three others refuse it,
// go on by the timeouts and the next leaders, and keep a proof which names the faulty validator and nobody else; another honest
// node accepts the proof from the entry and the chain alone.
func TestBadProposingValidator(t *testing.T) {
	for _, bls := range []bool{false, true} {
		bls := bls
		name := "ecdsa"
		if bls {
			name = "bls"
		}
		t.Run(name, func(t *testing.T) {
			const bad = 1
			h := newNetwork(t, 4)
			if bls {
				h = newNetworkBLS(t, 4)
			}
			stores := make([]*jevid.Store, len(h.hosts))
			for i, f := range h.hosts {
				stores[i] = newStore()
				f.b.evidence = stores[i]
			}
			h.startAll(t)
			core := h.hosts[bad].b.core
			core.mu.Lock()
			core.faults.kind = FaultBadProposal
			core.mu.Unlock()

			honest := []int{0, 2, 3}
			waitFor(t, "20 blocks without the faulty validator's proposals", 180*time.Second, func() bool { return h.minHead(honest...) >= 20 })
			h.sameChains(t, honest, 3)
			waitFor(t, "bad proposal evidence on every honest node", 60*time.Second, func() bool {
				for _, i := range honest {
					if !has(stores[i], jevid.KindBadProposal) {
						return false
					}
				}
				return true
			})
			for _, i := range honest {
				c := h.hosts[i].b.core
				c.mu.Lock()
				for _, e := range stores[i].All() {
					assert.NoError(t, e.Check(c.resolver()), "node %d: %s of round %d", i, e.Kind, e.Round)
					assert.Equal(t, []common.Address{h.addrs[bad]}, e.Validators, "node %d: %s of round %d names an honest validator", i, e.Kind, e.Round)
				}
				c.mu.Unlock()
			}
			// the entry of one node is proof for another
			from, to := h.hosts[honest[0]].b.core, h.hosts[honest[1]].b.core
			for _, e := range stores[honest[0]].All() {
				from.mu.Lock()
				to.mu.Lock()
				assert.NoError(t, e.Check(to.resolver()), "the proof of node %d is not one for node %d", honest[0], honest[1])
				to.mu.Unlock()
				from.mu.Unlock()
			}
		})
	}
}
