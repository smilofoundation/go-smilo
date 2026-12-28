package monadbft

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// The cost of the evidence on a healthy chain: the work of a validator for the proposals of the happy path, with the store and without.
//
//	go test -run '^$' -bench BenchmarkProposals ./src/blockchain/smilobft/consensus/monadbft/
func BenchmarkProposals(b *testing.B) {
	for _, bls := range []bool{false, true} {
		for _, on := range []bool{false, true} {
			name := "signatures"
			if bls {
				name = "bls"
			}
			if on {
				name += "/evidence"
			} else {
				name += "/no-evidence"
			}
			b.Run(name, func(b *testing.B) {
				for i := 0; i < b.N; i++ {
					b.StopTimer()
					s := newSceneOf(b, 4, bls)
					if on {
						s.c.cfg.Evidence = newStore()
					}
					hp := s.happy(8)
					b.StartTimer()
					for _, p := range hp.props {
						s.propose(p)
					}
				}
			})
		}
	}
}

// BenchmarkProposalHook is the work the evidence adds for one proposal of the happy path: the recovery of the signature of its id and the
// table of first proposals (nothing is compared and nothing is kept: no second proposal comes).
func BenchmarkProposalHook(b *testing.B) {
	s := newSceneOf(b, 4, false)
	s.c.cfg.Evidence = newStore()
	hp := s.happy(1)
	e, err := types.ExtractMonadExtra(hp.blocks[1].Header())
	if err != nil {
		b.Fatal(err)
	}
	p := hp.props[0]
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s.c.sawID = map[common.Hash]struct{}{}
		s.c.propChecks = map[checkKey]int{}
		s.c.sawProposalLocked(s.h.addrs[1], p, e)
	}
}
