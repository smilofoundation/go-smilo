package fasthotstuff

import (
	"time"

	"github.com/ethereum/go-ethereum/rlp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The first timeout of a round goes to the leader of the next round as the sender sees it: from the validators in effect after the
// block of its highest QC. Around a checkpoint that list is not the one of the block before: with the old list of four the leader of
// round 4 is validator 0, with the new one of five it is validator 4.
func TestWindowFirstTimeoutGoesToTheLeaderAfterTheBlockOfTheHighestQC(t *testing.T) {
	for _, tc := range []struct {
		name   string
		after  func(old, joint, fresh *Win) *Win // the window of the children of b2
		leader int
	}{
		{"the old list is still in effect", func(old, joint, fresh *Win) *Win { return joint }, 0},
		{"the new list is in effect", func(old, joint, fresh *Win) *Win { return fresh }, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var old, joint, fresh *Win
			s, stub := newWinScene(t, 1, func(s *scene) *Win {
				old = winOf(t, s, oldList)
				joint = winOf(t, s, oldList, newList)
				fresh = winOf(t, s, newList)
				return old
			})
			q := []int{0, 1, 2, 3}
			b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
			stub.learn(b1.Hash(), old, old)
			s.propose(b1)
			b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
			stub.mu.Lock()
			stub.head = tc.after(old, joint, fresh)
			stub.storedOf, stub.storedAfter = old, tc.after(old, joint, fresh) // what the host says of the blocks which are stored from now on
			stub.mu.Unlock()
			s.propose(b2)
			// round 3 by the QC of b2 (round 3 is entered with qc_high = the QC of round 2)
			b3 := s.block(b2, 3, s.qc(b2, 2, q...), nil)
			stub.mu.Lock()
			stub.storedOf, stub.storedAfter = tc.after(old, joint, fresh), tc.after(old, joint, fresh)
			stub.mu.Unlock()
			s.propose(b3)
			s.c.mu.Lock()
			qcRound := s.c.qcHigh.Round
			s.c.mu.Unlock()
			require.Equal(t, uint64(2), qcRound)
			require.Equal(t, uint64(3), s.round())
			s.rec.take(msgVote)
			s.c.onTimer(3)
			sent := s.rec.take(msgTimeout)
			require.Len(t, sent, 1)
			assert.Equal(t, s.h.addrs[tc.leader], sent[0].to, "the first timeout goes to the leader of round 4 of the list after the block of the highest QC")
		})
	}
}

// A timeout whose highest QC names a block this node does not have is not counted: the block is asked for, and the timeout is
// counted when its sender sends it again (the next timer, to every validator).
func TestWindowTimeoutOfAnUnknownBlockIsAskedForNotCounted(t *testing.T) {
	s, _ := newWinScene(t, 0, func(s *scene) *Win { return winOf(t, s, oldList) })
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	unknown := s.qc(b1, 1, 0, 1, 2, 3) // b1 was never given to the core
	s.rec.take(msgGetBlock)
	s.feed(1, msgTimeout, s.timeoutOf(1, 2, unknown))
	assert.NotEmpty(t, s.rec.take(msgGetBlock), "the block of the highest QC is asked for")
	s.c.mu.Lock()
	_, counted := s.c.timeouts[2][s.h.addrs[1]]
	s.c.mu.Unlock()
	assert.False(t, counted, "not counted before the block is known")
}

// A timeout counts for the validators after the block of its highest QC: a validator which is in the new list only does not count
// for a TC of the old window, and the timeout of a validator of both does.
func TestWindowTimeoutCountsForTheWindowOfItsQC(t *testing.T) {
	var old, fresh *Win
	s, stub := newWinScene(t, 0, func(s *scene) *Win {
		old = winOf(t, s, oldList)
		fresh = winOf(t, s, newList)
		return old
	})
	stub.mu.Lock()
	stub.head = fresh // the head has the fifth validator, the block of the QC does not
	stub.mu.Unlock()
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	stub.learn(b1.Hash(), old, old)
	s.propose(b1)
	q1 := s.qc(b1, 1, 0, 1, 2, 3)
	s.feed(4, msgTimeout, s.timeoutOf(4, 2, q1)) // validator 4 is not in the list after b1
	s.c.mu.Lock()
	_, stranger := s.c.timeouts[2][s.h.addrs[4]]
	s.c.mu.Unlock()
	assert.False(t, stranger, "a validator which is not in the window of the QC")
	stub.learn(b1.Hash(), old, fresh)
	s.feed(4, msgTimeout, s.timeoutOf(4, 2, q1))
	s.c.mu.Lock()
	_, member := s.c.timeouts[2][s.h.addrs[4]]
	s.c.mu.Unlock()
	assert.True(t, member, "a validator which is in it")
}

// The safety data holds a QC and a TC which were checked when they were written. After a restart the blocks of the window are not
// all here yet: a QC or a TC of a block this node does not have is taken as it is (a validator which refused to start would lose its
// vote history), and one which is wrong is still refused.
func TestWindowSafetyFileWithACertificateOfAnUnknownBlock(t *testing.T) {
	s, stub := newWinScene(t, 0, func(s *scene) *Win { return winOf(t, s, oldList) })
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	s.c.Stop()
	qc := s.qc(b1, 1, 0, 1, 2, 3)
	write := func(sf safety) {
		raw, err := rlp.EncodeToBytes(&sf)
		require.NoError(t, err)
		s.rec.state = raw
	}
	// the stub forgets b1: a node which restarted before it has the block again
	stub.mu.Lock()
	delete(stub.of, b1.Hash())
	delete(stub.after, b1.Hash())
	stub.mu.Unlock()
	write(safety{Round: 2, LastVote: 1, LastTimeout: 1, QCHigh: qc})
	again := NewCore(&winHost{recorder: s.rec, stubWins: stub}, Config{RoundTimeout: time.Hour, Now: stub.now})
	require.NoError(t, again.Start(s.h.genesis), "a QC of a block which is not here yet")
	again.Stop()

	tcOf := s.tc(2, qc, map[int]uint64{0: 1, 1: 1, 2: 1, 3: 1})
	write(safety{Round: 3, LastVote: 2, LastTimeout: 2, QCHigh: qc, TC: tcOf})
	again = NewCore(&winHost{recorder: s.rec, stubWins: stub}, Config{RoundTimeout: time.Hour, Now: stub.now})
	require.NoError(t, again.Start(s.h.genesis), "a TC of a block which is not here yet")
	again.Stop()

	// a QC of the genesis with a signature which is not one is refused whatever the window
	bad := s.qc(s.h.genesis, 0)
	bad.Round = 1 // the genesis has no QC of a round above 0
	bad.Sigs = [][]byte{{1}, {2}, {3}}
	write(safety{Round: 2, QCHigh: bad})
	again = NewCore(&winHost{recorder: s.rec, stubWins: stub}, Config{RoundTimeout: time.Hour, Now: stub.now})
	err := again.Start(s.h.genesis)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not valid for this chain")
}

// The TC is made from the highest QC among the timeouts, judged by the window after its block. If that window does not hold the
// timeouts which name it (the validators which timed out are not in it), the next lower QC is tried: the validators of the lower
// one, and only the timeouts which name that QC or an older one, make the TC.
func TestWindowTCFallsBackToALowerQC(t *testing.T) {
	var five, odd *Win
	s, stub := newWinSceneOf(t, 7, 0, func(s *scene) *Win {
		five = winOf(t, s, newList)
		odd = winOf(t, s, []int{0, 5}) // the validators after b2: a list which holds only this validator of the ones which time out
		return five
	})
	q := []int{0, 1, 2, 3}
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
	s.propose(b2)
	stub.mu.Lock()
	stub.storedOf, stub.storedAfter = five, odd
	stub.mu.Unlock()
	b3 := s.block(b2, 3, s.qc(b2, 2, q...), nil)
	s.propose(b3)
	stub.learn(b2.Hash(), five, odd) // the window after b2 is the odd one, whatever order the blocks were stored in
	stub.learn(b1.Hash(), five, five)
	require.Equal(t, uint64(3), s.round())
	q1 := s.qc(b1, 1, q...)
	s.feed(1, msgTimeout, s.timeoutOf(1, 3, q1))
	s.feed(2, msgTimeout, s.timeoutOf(2, 3, q1)) // f+1: this validator times out too, with the QC of round 2
	s.feed(3, msgTimeout, s.timeoutOf(3, 3, q1))
	assert.Equal(t, uint64(3), s.round(), "four timeouts of five are the quorum, and this one's names the QC of round 2: not yet")
	s.feed(4, msgTimeout, s.timeoutOf(4, 3, q1))
	assert.Equal(t, uint64(4), s.round(), "the TC is made with the QC of round 1 and the four which name it")
	s.c.mu.Lock()
	tc := s.c.tcLast
	s.c.mu.Unlock()
	require.NotNil(t, tc)
	assert.Equal(t, uint64(1), tc.HighQC.Round, "the lower QC")
}
