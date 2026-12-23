//go:build faulty

package chainedhotstuff

import (
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// A validator which is faulty in one way (fault_on.go): the three which are not decide the same chain, and nothing it made
// wrong is in it. Run with:
//
//	go test -tags faulty -run TestFaultyValidator ./src/blockchain/smilobft/consensus/chainedhotstuff/
func TestFaultyValidator(t *testing.T) {
	for _, bls := range []bool{false, true} {
		for _, fault := range []string{FaultSilentLeader, FaultWithholdVotes, FaultInvalidProposal, FaultStaleCertificate} {
			fault, bls := fault, bls
			name := fault
			if bls {
				name += "/bls"
			}
			t.Run(name, func(t *testing.T) {
				const bad = 1
				h := newNetwork(t, 4)
				if bls {
					h = newNetworkBLS(t, 4)
				}
				// what the faulty validator sends, by kind: the fault is on the wire, not only in the code
				var mu sync.Mutex
				sent := map[string]int{}
				h.drop = func(from, to int, payload []byte) bool {
					if from != bad {
						return false
					}
					var env envelope
					if rlp.DecodeBytes(payload, &env) != nil {
						return false
					}
					mu.Lock()
					defer mu.Unlock()
					switch env.Code {
					case msgProposal:
						var b types.Block
						if rlp.DecodeBytes(env.Data, &b) == nil {
							if b.Root() != h.genesis.Root() {
								sent["proposal-with-bad-root"]++
							} else {
								sent["proposal"]++
							}
						}
					case msgVote:
						sent["vote"]++
					case msgTimeout:
						var tm timeoutMsg
						if rlp.DecodeBytes(env.Data, &tm) == nil {
							if tm.HighQC.Round == 0 {
								sent["timeout-with-genesis-qc"]++
							} else {
								sent["timeout-with-qc"]++
							}
						}
					}
					return false
				}
				if fault == FaultStaleCertificate {
					// a validator is away: the rounds it leads time out, and the faulty one times out with the others
					h.isolate(3, true)
				}
				h.startAll(t)
				core := h.hosts[bad].b.core
				core.mu.Lock()
				core.faults.kind = fault
				core.mu.Unlock()
				// ignore what was sent before the fault was on
				time.Sleep(10 * time.Millisecond)
				mu.Lock()
				sent = map[string]int{}
				mu.Unlock()
				// the blocks which were made before the fault was on (the core runs from startAll) may be the faulty validator's
				base := len(h.hosts[0].chainOf()) + 2

				honest := []int{0, 2, 3}
				if fault == FaultStaleCertificate {
					honest = []int{0, 2}
				}
				waitFor(t, "20 blocks without the faulty validator's help", 120*time.Second, func() bool { return h.minHead(honest...) >= 20 })
				h.sameChains(t, honest, 3)

				chain := h.hosts[honest[0]].chainOf()
				for _, b := range chain {
					assert.Equal(t, h.genesis.Root(), b.Root(), "a block with a state root which is not the execution's is in the chain")
				}
				mu.Lock()
				defer mu.Unlock()
				t.Logf("the faulty validator sent: %v", sent)
				switch fault {
				case FaultSilentLeader:
					assert.Zero(t, sent["proposal"]+sent["proposal-with-bad-root"], "a silent leader sent proposals")
					assert.Greater(t, blocksWithTC(chain), 0, "the rounds of the silent leader went by TC")
					for _, b := range chain[base:] {
						assert.NotEqual(t, h.addrs[bad], b.Coinbase())
					}
				case FaultWithholdVotes:
					assert.Zero(t, sent["vote"], "a validator which withholds its votes sent some")
					assert.Greater(t, sent["proposal"], 0, "it still leads its rounds")
				case FaultInvalidProposal:
					assert.Greater(t, sent["proposal-with-bad-root"], 0)
					assert.Zero(t, sent["proposal"], "every proposal of the faulty leader is the invalid one")
					assert.Greater(t, blocksWithTC(chain), 0, "the rounds of the faulty leader went by TC")
					for _, b := range chain[base:] {
						assert.NotEqual(t, h.addrs[bad], b.Coinbase(), "a block of the faulty leader is in the chain")
					}
				case FaultStaleCertificate:
					assert.Greater(t, sent["timeout-with-genesis-qc"], 0)
					assert.Zero(t, sent["timeout-with-qc"], "a timeout carried its QC")
					require.Greater(t, len(chain), 10)
				}
			})
		}
	}
}
