package fasthotstuff

import (
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// index is the index of a validator.
func (s *scene) index(a common.Address) int {
	for i, x := range s.h.addrs {
		if x == a {
			return i
		}
	}
	s.t.Fatalf("not a validator: %x", a)
	return -1
}

// chain makes the proposals of the rounds on the parent, each with the QC of its parent and, after a gap, a TC; the core is
// given them.
func (s *scene) chain(parent *types.Block, parentRound uint64, rounds ...uint64) []*types.Block {
	var out []*types.Block
	for _, r := range rounds {
		qc := s.qc(parent, parentRound, s.quorum()...)
		var tc *types.FastHotStuffTC
		if r != parentRound+1 {
			tc = s.tc(r-1, qc, map[int]uint64{1: parentRound, 2: parentRound, 3: parentRound})
		}
		parent, parentRound = s.block(parent, r, qc, tc), r
		s.propose(parent)
		out = append(out, parent)
	}
	return out
}

// reseal signs a header which the test changed, by the leader of its round.
func (s *scene) reseal(h *types.Header, round uint64) *types.Block {
	e, err := types.ExtractFastHotStuffExtra(h)
	require.NoError(s.t, err)
	e.Seal = nil
	require.NoError(s.t, types.SetFastHotStuffExtra(h, e))
	hash, err := types.FastHotStuffSealHash(h)
	require.NoError(s.t, err)
	e.Seal, err = crypto.Sign(hash.Bytes(), s.h.hosts[s.index(s.c.leader(round))].key)
	require.NoError(s.t, err)
	require.NoError(s.t, types.SetFastHotStuffExtra(h, e))
	return types.NewBlockWithHeader(h)
}
