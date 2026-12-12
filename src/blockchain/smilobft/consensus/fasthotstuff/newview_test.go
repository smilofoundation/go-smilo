package fasthotstuff

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// The first timeout of a round goes to the leader of the next round only (Fast-HotStuff: the NEW-VIEW message), the
// ones after it to every validator (the synchroniser of Jolteon, which the paper leaves open).
func TestFirstTimeoutGoesToTheNextLeaderOnly(t *testing.T) {
	s := newScene(t, 4) // validator 0, round 1: the leader of round 2 is validator 2
	require.Equal(t, uint64(1), s.round())
	s.c.onTimer(1)
	first := s.rec.take(msgTimeout)
	require.Len(t, first, 1)
	assert.Equal(t, s.h.addrs[2], first[0].to, "the first timeout goes to the leader of the next round")

	s.c.onTimer(1)
	again := s.rec.take(msgTimeout)
	require.Len(t, again, 1)
	assert.Equal(t, common.Address{}, again[0].to, "the second one goes to all validators")

	s.c.onTimer(1)
	third := s.rec.take(msgTimeout)
	require.Len(t, third, 1)
	assert.Equal(t, common.Address{}, third[0].to)
}

// A validator which is the leader of the next round keeps its own timeout and sends nothing the first time.
func TestTimeoutOfTheNextLeaderIsKept(t *testing.T) {
	s := newScene(t, 4)
	// rounds 1, 2, 3 by QCs: in round 3 the leader of round 4 is validator 0
	q := s.quorum()
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
	s.propose(b2)
	b3 := s.block(b2, 3, s.qc(b2, 2, q...), nil)
	s.propose(b3)
	require.Equal(t, uint64(3), s.round())
	s.rec.take(msgVote)
	s.c.onTimer(3)
	assert.Empty(t, s.rec.take(msgTimeout), "the next leader is this validator: nothing to send")
	s.c.mu.Lock()
	_, kept := s.c.timeouts[3][s.h.addrs[0]]
	last := s.c.lastTimeout
	s.c.mu.Unlock()
	assert.True(t, kept, "its own timeout counts for the AggQC")
	assert.Equal(t, uint64(3), last)
}

// A round which was entered after a failed round (by a TC) sends its first timeout to all: the next leader may be faulty
// too, and the leader-only message would cost a whole timer for each faulty leader in a row.
func TestFirstTimeoutAfterAFailedRoundGoesToAll(t *testing.T) {
	s := newScene(t, 4)
	g := s.qc(s.h.genesis, 0)
	tc2 := s.tc(2, g, map[int]uint64{1: 0, 2: 0, 3: 0})
	s.propose(s.block(s.h.genesis, 3, g, tc2))
	require.Equal(t, uint64(3), s.round())
	s.rec.take(msgVote)
	s.c.onTimer(3)
	out := s.rec.take(msgTimeout)
	require.Len(t, out, 1)
	assert.Equal(t, common.Address{}, out[0].to, "to all: round 3 has no QC of round 2")
}

// The leader of the next round makes the AggQC from the NEW-VIEW messages it was sent, and enters the round with it, with no
// other message.
func TestLeaderMakesTheAggQCFromUnicastNewViews(t *testing.T) {
	s := newScene(t, 4)
	g := s.qc(s.h.genesis, 0)
	// the leader of round 4 is validator 0 (the core): NEW-VIEW messages of round 3 from 1, 2 and 3
	s.feed(1, msgTimeout, s.timeoutOf(1, 3, g))
	s.feed(2, msgTimeout, s.timeoutOf(2, 3, g))
	require.Equal(t, uint64(1), s.round(), "two are not a quorum")
	s.feed(3, msgTimeout, s.timeoutOf(3, 3, g))
	snap := s.c.Snapshot()
	assert.Equal(t, uint64(4), snap.Round, "a quorum of three: the round after is entered")
	require.NotNil(t, snap.TC)
	assert.Equal(t, uint64(3), snap.TC.Round)
	assert.Equal(t, s.h.addrs[0], snap.Leader)
	assert.NoError(t, snap.TC.Verify(s.h.addrs, s.h.genesis.Hash()))
}

var _ = types.FastHotStuffQuorum

// A leader does not propose with a TC which is not the one of the round before its own (a stale AggQC): Propose refuses.
func TestProposeRefusesAStaleTC(t *testing.T) {
	s := newScene(t, 4)
	g := s.qc(s.h.genesis, 0)
	// validator 0 leads round 4: a quorum of NEW-VIEW messages of round 3 takes it there
	for i := 1; i <= 3; i++ {
		s.feed(i, msgTimeout, s.timeoutOf(i, 3, g))
	}
	require.Equal(t, uint64(4), s.round())
	stale := s.tc(2, g, map[int]uint64{1: 0, 2: 0, 3: 0})
	assert.Error(t, s.c.Propose(s.block(s.h.genesis, 4, g, stale)), "a TC of round 2 in round 4")
	good := s.tc(3, g, map[int]uint64{1: 0, 2: 0, 3: 0})
	assert.NoError(t, s.c.Propose(s.block(s.h.genesis, 4, g, good)))
}

// A proposal whose QC is not the one of its parent is no proposal: the QC proves the parent, and nothing else.
func TestProposalNeedsTheQCOfItsParent(t *testing.T) {
	s := newScene(t, 4)
	s.rec.noVerify = true // the rule of the core alone: the header rules would refuse it too
	q := s.quorum()
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	s.votes()
	other := s.reblock(b1, b1.Time()+1) // another block of round 1
	// b2 has the parent b1, and the QC of another block of round 1
	b2 := s.block(b1, 2, s.qc(other, 1, q...), nil)
	s.propose(b2)
	assert.Empty(t, s.votes(), "the QC is not the parent's")
	s.propose(s.block(b1, 2, s.qc(b1, 1, q...), nil))
	assert.Len(t, s.votes(), 1, "with the QC of the parent it is voted for")
}

// The timeouts which f+1 validators made make this validator time out: its own goes to all validators, not only to the
// next leader (the validators which echo are the ones which saw a stall).
func TestEchoTimeoutGoesToAll(t *testing.T) {
	s := newScene(t, 4) // f = 1, round 1: the leader of round 2 is validator 2
	g := s.qc(s.h.genesis, 0)
	s.feed(1, msgTimeout, s.timeoutOf(1, 1, g))
	s.feed(3, msgTimeout, s.timeoutOf(3, 1, g))
	out := s.rec.take(msgTimeout)
	require.Len(t, out, 1)
	assert.Equal(t, common.Address{}, out[0].to)
}

// A TC which is not the one of the round before the proposal does not justify it, even with a QC above everything in it:
// the TC of an earlier round is a proof of what the validators held then, not now (checked by the core, and by the header rules).
func TestStaleTCDoesNotJustifyAProposal(t *testing.T) {
	s := newScene(t, 4)
	s.rec.noVerify = true
	g := s.qc(s.h.genesis, 0)
	for _, i := range []int{1, 2, 3} {
		s.feed(i, msgTimeout, s.timeoutOf(i, 4, g)) // a TC of round 4: round 5 is entered, the leader is validator 1
	}
	require.Equal(t, uint64(5), s.round())
	s.rec.take(msgVote)
	stale := s.tc(2, g, map[int]uint64{1: 0, 2: 0, 3: 0})
	s.propose(s.block(s.h.genesis, 5, g, stale))
	assert.Empty(t, s.votes(), "a TC of round 2 in round 5")
	s.propose(s.block(s.h.genesis, 5, g, s.tc(4, g, map[int]uint64{1: 0, 2: 0, 3: 0})))
	assert.Len(t, s.votes(), 1, "the TC of round 4 does")
}
