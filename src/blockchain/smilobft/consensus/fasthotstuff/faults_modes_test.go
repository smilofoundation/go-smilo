//go:build faulty

package fasthotstuff

import (
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/jevid"
)

// The faults of the issue (#212, "faulty validators: forking leader, fake AggQC, equivocation, silent leader") besides the two of
// evidence_fault_test.go. In each a network of four runs with validators set faulty, the others go on and agree, and what
// proof they keep names the faulty validator and nobody else.
//
//	go test -tags faulty -run 'TestSilentLeader|TestForkingLeader|TestFakeAggQCLeader' ./src/blockchain/smilobft/consensus/fasthotstuff/

type faultRun struct {
	h      *hub
	stores []*jevid.Store
}

// startFaulty starts four validators; the faults are set on them once they run (a validator is faulty from its first blocks on, give
// or take the first round).
func startFaulty(t *testing.T, bls bool, faults map[int]string) *faultRun {
	h := newNetwork(t, 4)
	if bls {
		h = newNetworkBLS(t, 4)
	}
	r := &faultRun{h: h, stores: make([]*jevid.Store, len(h.hosts))}
	for i, f := range h.hosts {
		r.stores[i] = newStore()
		f.b.evidence = r.stores[i]
	}
	h.startAll(t)
	for i, kind := range faults {
		core := h.hosts[i].b.core
		core.mu.Lock()
		core.faults.kind = kind
		core.mu.Unlock()
	}
	return r
}

// onlyNames checks every entry of the honest nodes: it holds from the chain alone, and names the validator bad and nobody else.
func (r *faultRun) onlyNames(t *testing.T, honest []int, bad int) {
	for _, i := range honest {
		c := r.h.hosts[i].b.core
		c.mu.Lock()
		for _, e := range r.stores[i].All() {
			assert.NoError(t, e.Check(c.resolver()), "node %d: %s of round %d", i, e.Kind, e.Round)
			assert.Equal(t, []common.Address{r.h.addrs[bad]}, e.Validators, "node %d: %s of round %d names another validator", i, e.Kind, e.Round)
		}
		c.mu.Unlock()
	}
}

// proposedBy counts the blocks from number `from` to the head of node i which the validator sealed.
func (r *faultRun) proposedBy(i, who int, from int) int {
	n := 0
	for k, b := range r.h.hosts[i].chainOf() {
		if k >= from && b.Coinbase() == r.h.addrs[who] {
			n++
		}
	}
	return n
}

func forms(t *testing.T, f func(t *testing.T, bls bool)) {
	for _, bls := range []bool{false, true} {
		bls := bls
		name := "ecdsa"
		if bls {
			name = "bls"
		}
		t.Run(name, func(t *testing.T) { f(t, bls) })
	}
}

// A leader which never proposes: its rounds go by timeout and AggQC, the chain goes on without a block of it, and nobody keeps proof
// of anything (silence is not a signed fault).
func TestSilentLeader(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		const bad = 1
		r := startFaulty(t, bls, map[int]string{bad: FaultSilentLeader})
		honest := []int{0, 2, 3}
		waitFor(t, "20 blocks without the proposals of validator 1", 120*time.Second, func() bool { return r.h.minHead(honest...) >= 20 })
		r.h.sameChains(t, honest, 3)
		for _, i := range honest {
			assert.Zero(t, r.proposedBy(i, bad, 6), "node %d: a block of the silent leader after the first rounds", i)
			assert.Empty(t, r.stores[i].All(), "node %d keeps proof against a validator which only was silent", i)
		}
		assert.Greater(t, blocksWithTC(r.h.hosts[0].chainOf()), 0, "the rounds of the silent leader went by AggQC")
	})
}

// A leader which proposes on an old QC (the forking attack): every honest validator refuses the block, none of its blocks is in the
// chain, and the proof names it.
func TestForkingLeader(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		const bad = 1
		r := startFaulty(t, bls, map[int]string{bad: FaultForking})
		honest := []int{0, 2, 3}
		waitFor(t, "20 blocks without the proposals of validator 1", 180*time.Second, func() bool { return r.h.minHead(honest...) >= 20 })
		r.h.sameChains(t, honest, 3)
		waitFor(t, "bad proposal evidence on every honest node", 60*time.Second, func() bool {
			for _, i := range honest {
				if !has(r.stores[i], jevid.KindBadProposal) {
					return false
				}
			}
			return true
		})
		for _, i := range honest {
			assert.Zero(t, r.proposedBy(i, bad, 6), "node %d: a block of the forking leader after the first rounds", i)
		}
		r.onlyNames(t, honest, bad)
	})
}

// A leader whose AggQC is broken: it is the leader after a silent one, so its round is entered by an AggQC. The honest validators
// refuse the block, go on by the next leaders, and keep proof once the AggQC has a QC above the genesis in it.
func TestFakeAggQCLeader(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		const silent, bad = 1, 2
		r := startFaulty(t, bls, map[int]string{silent: FaultSilentLeader, bad: FaultFakeAggQC})
		honest := []int{0, 3}
		waitFor(t, "25 blocks", 240*time.Second, func() bool { return r.h.minHead(honest...) >= 25 })
		r.h.sameChains(t, honest, 3)
		waitFor(t, "bad proposal evidence on both honest nodes", 90*time.Second, func() bool {
			for _, i := range honest {
				if !has(r.stores[i], jevid.KindBadProposal) {
					return false
				}
			}
			return true
		})
		for _, i := range honest {
			require.Zero(t, r.proposedBy(i, bad, 8), "node %d: a block of the validator with the broken AggQC after the first rounds which entered by an AggQC", i)
		}
		r.onlyNames(t, honest, bad)
	})
}
