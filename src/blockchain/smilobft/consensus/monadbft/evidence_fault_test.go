//go:build faulty

package monadbft

import (
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"

	"go-smilo/src/blockchain/smilobft/consensus/jevid"
)

func has(s *jevid.Store, kind string) bool {
	for _, e := range s.All() {
		if e.Kind == kind {
			return true
		}
	}
	return false
}

// network is a network of four validators in the form of the test, the fault of validator bad set after the start.
func faultyNetwork(t *testing.T, bls bool, bad int, fault string) (*hub, []int) {
	h := newNetwork(t, 4)
	if bls {
		h = newNetworkBLS(t, 4)
	}
	h.evidenceOK = true // the fault is what the evidence is about
	h.startAll(t)
	core := h.hosts[bad].b.core
	core.mu.Lock()
	core.faults.kind = fault
	core.mu.Unlock()
	var honest []int
	for i := range h.hosts {
		if i != bad {
			honest = append(honest, i)
		}
	}
	return h, honest
}

// everyEntryNamesOnly: each entry of each honest node checks, on its own node and on another one, and names the faulty validator alone.
func everyEntryNamesOnly(t *testing.T, h *hub, honest []int, bad int) {
	for _, i := range honest {
		c := h.hosts[i].b.core
		c.mu.Lock()
		for _, e := range h.stores[i].All() {
			assert.NoError(t, CheckEvidence(e, c.resolver()), "node %d: %s of view %d", i, e.Kind, e.Round)
			assert.Equal(t, []common.Address{h.addrs[bad]}, e.Validators, "node %d: %s of view %d names an honest validator", i, e.Kind, e.Round)
		}
		c.mu.Unlock()
	}
	// the entry of one node is proof for another
	from, to := h.hosts[honest[0]].b.core, h.hosts[honest[1]].b.core
	for _, e := range h.stores[honest[0]].All() {
		from.mu.Lock()
		to.mu.Lock()
		assert.NoError(t, CheckEvidence(e, to.resolver()), "the proof of node %d is not one for node %d", honest[0], honest[1])
		to.mu.Unlock()
		from.mu.Unlock()
	}
}

// A leader which signs a second proposal of its view and votes for both (fault_on.go, FaultEquivocate): the three others go on, agree on
// the chain, and keep evidence which names the faulty validator and nobody else, for the proposals and for the votes.
//
//	go test -tags faulty -run TestEquivocatingValidator ./src/blockchain/smilobft/consensus/monadbft/
func TestEquivocatingValidator(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		const bad = 1
		h, honest := faultyNetwork(t, bls, bad, FaultEquivocate)
		waitFor(t, "20 blocks without the faulty validator's help", 120*time.Second, func() bool { return h.minHead(honest...) >= 20 })
		h.sameChains(t, honest, 3)
		waitFor(t, "proposal evidence on every honest node", 60*time.Second, func() bool {
			for _, i := range honest {
				if !has(h.stores[i], jevid.KindProposal) {
					return false
				}
			}
			return true
		})
		waitFor(t, "vote evidence on a node", 60*time.Second, func() bool {
			for _, i := range honest {
				if has(h.stores[i], jevid.KindVote) {
					return true
				}
			}
			return false
		})
		everyEntryNamesOnly(t, h, honest, bad)
	})
}

// A leader whose proposals carry a TC or an NEC which does not hold, and bind it (fault_on.go, FaultBadTC, FaultBadNEC): the three others
// refuse the proposal, go on by the timeouts and the next leaders, and keep a proof which names the faulty validator and nobody else.
func TestBadProposingValidator(t *testing.T) {
	for _, fault := range []string{FaultBadTC, FaultBadNEC} {
		fault := fault
		t.Run(fault, func(t *testing.T) {
			forms(t, func(t *testing.T, bls bool) {
				const bad = 1
				h, honest := faultyNetwork(t, bls, bad, fault)
				waitFor(t, "20 blocks without the faulty validator's proposals", 180*time.Second, func() bool { return h.minHead(honest...) >= 20 })
				h.sameChains(t, honest, 3)
				waitFor(t, "bad proposal evidence on every honest node", 60*time.Second, func() bool {
					for _, i := range honest {
						if !has(h.stores[i], jevid.KindBadProposal) {
							return false
						}
					}
					return true
				})
				everyEntryNamesOnly(t, h, honest, bad)
			})
		})
	}
}
