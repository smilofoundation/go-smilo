package chainedhotstuff

import (
	"errors"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// certified builds blocks of the rounds on the parent, gives them to the core, and returns them: block i has the QC of
// block i-1.
func (s *scene) chain(parent *types.Block, parentRound uint64, rounds ...uint64) []*types.Block {
	var out []*types.Block
	for _, r := range rounds {
		qc := s.qc(parent, parentRound, s.quorum()...)
		var tc *types.JolteonTC
		if r != parentRound+1 {
			tc = s.tc(r-1, qc, map[int]uint64{1: parentRound, 2: parentRound, 3: parentRound})
		}
		parent, parentRound = s.block(parent, r, qc, tc), r
		s.propose(parent)
		out = append(out, parent)
	}
	return out
}

// The lock is the parent of the highest certified block: a proposal on another branch whose QC is below it gets no vote,
// one whose QC is above it does (the branch has a newer certificate than the lock).
func TestLock(t *testing.T) {
	s := newScene(t, 4)
	b := s.chain(s.h.genesis, 0, 1, 2, 3)
	require.Len(t, s.votes(), 3)
	require.Equal(t, uint64(1), s.c.lockRound, "the QC in b2, which b3 certifies, is the one of b1")
	require.Equal(t, b[0].Hash(), s.c.lockHash)

	// a TC of validators which have seen no certificate: the rules of the rounds let a block on any certificate through,
	// only the lock is left to refuse
	tc := s.tc(3, s.qc(s.h.genesis, 0), map[int]uint64{1: 0, 2: 0, 3: 0})
	// a fork from the genesis: below the lock
	fork := s.block(s.h.genesis, 4, s.qc(s.h.genesis, 0), tc)
	s.propose(fork)
	assert.Empty(t, s.votes(), "the QC of the proposal is below the lock")

	// on the locked block itself: it extends the lock, though the QC is below the highest one
	on := s.block(b[0], 4, s.qc(b[0], 1, s.quorum()...), tc)
	s.propose(on)
	v := s.votes()
	require.Len(t, v, 1, "a child of the locked block: HotStuff's safeNode")
	assert.Equal(t, on.Hash(), v[0].Hash)
}

// Another block of the round of the lock is not the locked one: a QC of it (which takes a faulty quorum) does not get a
// vote.
func TestLockOfTheSameRound(t *testing.T) {
	s := newScene(t, 4)
	b := s.chain(s.h.genesis, 0, 1, 2, 3)
	s.votes()
	other := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	header := other.Header()
	header.GasLimit = 7
	other = s.reseal(header, 1)
	require.NoError(t, s.rec.StoreBlock(other))
	require.NotEqual(t, b[0].Hash(), other.Hash())
	tc := s.tc(3, s.qc(s.h.genesis, 0), map[int]uint64{1: 0, 2: 0, 3: 0})
	s.propose(s.block(other, 4, s.qc(other, 1, s.quorum()...), tc))
	assert.Empty(t, s.votes())
}

// The lock is taken from a certificate which is not above the highest one too, and it survives a restart.
func TestLockFromAnOlderCertificateAndOverARestart(t *testing.T) {
	s := newScene(t, 4)
	b := s.chain(s.h.genesis, 0, 1, 2)
	s.votes()
	require.Equal(t, uint64(0), s.c.lockRound)

	// the core learns the QC of a block of a high round from the branch which does not raise the lock much
	high := s.block(s.h.genesis, 9, s.qc(s.h.genesis, 0), s.tc(8, s.qc(s.h.genesis, 0), map[int]uint64{1: 0, 2: 0, 3: 0}))
	require.NoError(t, s.rec.StoreBlock(high))
	s.c.mu.Lock()
	require.True(t, s.c.processQCLocked(s.qc(high, 9, s.quorum()...), s.h.addrs[1]))
	require.Equal(t, uint64(0), s.c.lockRound)
	// and then the QC of b2, which is below it: the lock rises to b1
	require.True(t, s.c.processQCLocked(s.qc(b[1], 2, s.quorum()...), s.h.addrs[1]))
	assert.Equal(t, uint64(1), s.c.lockRound)
	assert.Equal(t, b[0].Hash(), s.c.lockHash)
	require.NoError(t, s.c.persistLocked())
	s.c.mu.Unlock()
	s.c.Stop()

	again := NewCore(s.rec, Config{RoundTimeout: time.Hour})
	require.NoError(t, again.Start(s.h.genesis))
	defer again.Stop()
	assert.Equal(t, uint64(1), again.lockRound)
	assert.Equal(t, b[0].Hash(), again.lockHash)
}

// The lock which a vote needs is in the safety data when the vote leaves.
func TestLockIsWrittenWithTheVote(t *testing.T) {
	s := newScene(t, 4)
	b := s.chain(s.h.genesis, 0, 1, 2, 3)
	require.Len(t, s.votes(), 3)
	s.c.Stop()
	again := NewCore(s.rec, Config{RoundTimeout: time.Hour})
	require.NoError(t, again.Start(s.h.genesis))
	defer again.Stop()
	assert.Equal(t, uint64(1), again.lockRound)
	assert.Equal(t, b[0].Hash(), again.lockHash)
}

// Four validators, one stopped: the blocks are committed, which needs certificates in three rounds in a row and so two
// rounds for each leader.
func TestCommitsWithOneStopped(t *testing.T) {
	h := newNetwork(t, 4)
	h.startAll(t, 0, 1, 2)
	waitFor(t, "committed blocks with a validator down", 60*time.Second, func() bool {
		return h.hosts[0].b.core.Committed() >= 4
	})
}

// reseal signs a header which the test changed, by the leader of its round.
func (s *scene) reseal(h *types.Header, round uint64) *types.Block {
	e, err := types.ExtractJolteonExtra(h)
	require.NoError(s.t, err)
	e.Seal = nil
	require.NoError(s.t, types.SetJolteonExtra(h, e))
	hash, err := types.JolteonSealHash(h)
	require.NoError(s.t, err)
	leader := s.index(types.ChainedHotStuffLeader(s.h.addrs, round))
	e.Seal, err = crypto.Sign(hash.Bytes(), s.h.hosts[leader].key)
	require.NoError(s.t, err)
	require.NoError(s.t, types.SetJolteonExtra(h, e))
	return types.NewBlockWithHeader(h)
}

// The header rule of the rounds: a block which follows a TC has a QC as high as the ones the TC has seen.
func TestHeaderRefusesAQCBelowTheTC(t *testing.T) {
	s := newScene(t, 4)
	b := s.h.hosts[0].b
	chain := stubChain{h: s.rec.fakeHost}
	blocks := s.chain(s.h.genesis, 0, 1, 2)
	high := s.tc(2, s.qc(blocks[0], 1, s.quorum()...), map[int]uint64{1: 1, 2: 1, 3: 0})
	low := s.block(s.h.genesis, 3, s.qc(s.h.genesis, 0), high)
	assert.True(t, errors.Is(b.verifyHeader(chain, low.Header(), nil), errInvalidRound))
	assert.NoError(t, b.verifyHeader(chain, s.block(blocks[0], 3, s.qc(blocks[0], 1, s.quorum()...), high).Header(), nil))
}
