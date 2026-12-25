package fasthotstuff

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/params"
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

// A proposal whose parent is on a branch which the final block left is not voted for, though the QC of that parent was taken
// before the final block moved: the guard of the proposal is its own, the guard of the QC does not stand in for it.
func TestWindowProposalOnACutBranchIsNotVotedFor(t *testing.T) {
	s, stub := newWinScene(t, 0, func(s *scene) *Win { return winOf(t, s, oldList) })
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	s.votes()
	q1 := s.qc(b1, 1, 1, 2, 3)
	s.feed(1, msgTimeout, s.timeoutOf(1, 2, q1)) // the QC of b1 is taken
	require.Equal(t, uint64(1), s.c.Snapshot().QCHigh.Round)
	require.Equal(t, uint64(2), s.round())
	stub.mu.Lock()
	stub.cut[b1.Hash()] = true
	stub.mu.Unlock()
	b2 := s.block(b1, 2, q1, nil)
	s.propose(b2)
	assert.Empty(t, s.votes(), "no vote for a block of a branch which the final block left")
}

// The vote for a block goes to the leader of the next round chosen from the validators after that block, not after the block of
// qc_high: the block here is the first with the new list, so the leader of the round after it is the one of the new list.
func TestWindowVoteGoesToTheLeaderAfterTheBlockVotedFor(t *testing.T) {
	var old, fresh *Win
	s, stub := newWinScene(t, 1, func(s *scene) *Win {
		old = winOf(t, s, oldList)
		fresh = winOf(t, s, newList)
		return old
	})
	q := []int{0, 1, 2, 3}
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
	s.propose(b2)
	s.rec.take(msgVote)
	b3 := s.block(b2, 3, s.qc(b2, 2, q...), nil)
	stub.name(b3.Hash(), old, fresh)
	s.propose(b3)
	sent := s.rec.take(msgVote)
	require.Len(t, sent, 1)
	assert.Equal(t, s.h.addrs[4], sent[0].to, "round 4 of the new list of five is led by validator 4, of the old list by validator 0")
}

// A vote is judged by the window of its block, and only the leader of the next round after that block counts it: here the block
// has the old list of four (three votes are a quorum) and the new list leads after it, so the leader is this validator, which is in
// the new list only.
func TestWindowVoteIsCountedByTheLeaderAfterTheBlockAndJudgedByItsWindow(t *testing.T) {
	var old, fresh *Win
	s, stub := newWinScene(t, 4, func(s *scene) *Win {
		old = winOf(t, s, oldList)
		fresh = winOf(t, s, newList)
		return old
	})
	stub.mu.Lock()
	stub.head = fresh
	stub.mu.Unlock()
	q := []int{0, 1, 2, 3}
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
	s.propose(b2)
	b3 := s.block(b2, 3, s.qc(b2, 2, q...), nil)
	stub.name(b3.Hash(), old, fresh)
	s.propose(b3)
	require.Equal(t, s.h.addrs[4], s.c.leaderAfter(b3.Hash(), 4))
	for _, i := range []int{0, 1, 2} {
		s.feed(i, msgVote, s.voteOf(i, 3, b3))
	}
	assert.Equal(t, uint64(3), s.c.Snapshot().QCHigh.Round, "three votes of the four of the old list make the QC of the block")
}

// A proposal is checked against the validators after its parent: the leader of round 4 after a block which has the new list is
// validator 4, though the block before it had the old list (validator 0).
func TestWindowProposalLeaderComesFromTheWindowAfterTheParent(t *testing.T) {
	var old, fresh *Win
	s, stub := newWinScene(t, 2, func(s *scene) *Win {
		old = winOf(t, s, oldList)
		fresh = winOf(t, s, newList)
		return old
	})
	q := []int{0, 1, 2, 3}
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
	s.propose(b2)
	b3 := s.block(b2, 3, s.qc(b2, 2, q...), nil)
	stub.name(b3.Hash(), old, fresh)
	s.propose(b3)
	s.rec.take(msgVote)
	stub.mu.Lock()
	stub.head = fresh // the head has the new list: its leader is a peer
	stub.mu.Unlock()
	b4 := s.block(b3, 4, s.qc(b3, 3, q...), nil) // signed by validator 4
	s.propose(b4)
	assert.Len(t, s.rec.take(msgVote), 1, "the proposal of the leader of the window after its parent is voted for")
}

// A vote is judged by the window of its block (the validators which could vote for it), not by the window after it: a block of
// five which is followed by a list of two needs four votes of the five, and the two of the list after it are not a quorum.
func TestWindowVoteIsJudgedByTheWindowOfItsBlock(t *testing.T) {
	var five, two *Win
	s, stub := newWinScene(t, 0, func(s *scene) *Win {
		five = winOf(t, s, newList)
		two = winOf(t, s, []int{0, 1})
		return five
	})
	q := []int{0, 1, 2, 3}
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
	s.propose(b2)
	b3 := s.block(b2, 3, s.qc(b2, 2, q...), nil)
	stub.name(b3.Hash(), five, two) // the leader of round 4 after it is validator 0 (this one): 4 mod 2
	s.propose(b3)
	require.Equal(t, s.h.addrs[0], s.c.leaderAfter(b3.Hash(), 4))
	// this validator's own vote for b3 is handled by a goroutine: wait until it is counted
	require.Eventually(t, func() bool {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		for _, set := range s.c.votes {
			if _, ok := set[s.h.addrs[0]]; ok {
				return true
			}
		}
		return false
	}, 5*time.Second, time.Millisecond)
	s.feed(1, msgVote, s.voteOf(1, 3, b3))
	assert.Equal(t, uint64(2), s.c.Snapshot().QCHigh.Round, "two votes, both of the list after the block, of five: not a quorum")
	s.feed(2, msgVote, s.voteOf(2, 3, b3))
	assert.Equal(t, uint64(2), s.c.Snapshot().QCHigh.Round, "three of five")
	s.feed(3, msgVote, s.voteOf(3, 3, b3))
	assert.Equal(t, uint64(3), s.c.Snapshot().QCHigh.Round, "four of five are a quorum, one of them not in the list after the block")
}

// A timeout which names a lower QC counts for the TC of a higher one only if its validator is in the window of that higher QC: a
// validator of the list before a change (it timed out with the QC of the block before the checkpoint) is not in the TC of the list
// after it, and a TC which had its entry would be refused by every other node (and the core would have cached it as checked).
func TestWindowTCHasOnlyTheValidatorsOfItsWindow(t *testing.T) {
	var five, four *Win
	s, stub := newWinScene(t, 0, func(s *scene) *Win {
		five = winOf(t, s, newList)
		four = winOf(t, s, oldList)
		return five
	})
	q := []int{0, 1, 2, 3}
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
	stub.name(b2.Hash(), five, four) // the list after b2 is the four: validator 4 is gone
	s.propose(b2)
	q1, q2 := s.qc(b1, 1, q...), s.qc(b2, 2, q...)
	s.feed(4, msgTimeout, s.timeoutOf(4, 3, q1)) // validator 4 timed out with the QC of b1, whose list has it
	s.feed(1, msgTimeout, s.timeoutOf(1, 3, q2)) // f+1: this validator times out too, with the QC of b2
	s.feed(2, msgTimeout, s.timeoutOf(2, 3, q2))
	s.c.mu.Lock()
	tc := s.c.tcLast
	s.c.mu.Unlock()
	require.NotNil(t, tc, "three of the four after b2 timed out")
	assert.Equal(t, uint64(2), tc.HighQC.Round)
	assert.NoError(t, verifyTCOnly(four.Certs, tc), "the TC is valid for the list after the block of its highest QC: it has no entry of validator 4")
}

// Fast-HotStuff commits by the 2-chain rule: a checkpoint is committed by two blocks of consecutive rounds above it (the three of
// chained HotStuff would let a list stay pending a block longer than the engine commits).
func TestVotesCheckpointIsCommittedByTwoRounds(t *testing.T) {
	sets := newSets(&params.FastHotStuffConfig{Validators: make([]common.Address, 4), ValidatorVoteBlock: big.NewInt(1), Epoch: 8}, big.NewInt(1337))
	require.NotNil(t, sets)
	assert.Equal(t, 2, sets.Depth())
}
