// Copyright 2017 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package monadbft

import (
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// Timeouts which do not hold count for nothing: a wrong sender, a certificate of another view, both a tip and a QC, neither.
func TestTimeoutChecks(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(2)
	s.propose(hp.props[0])
	s.votes()
	g := s.genesisQC()
	tip1 := s.tip(hp.props[0])
	good := s.timeout(1, 1, tip1, nil, g, nil)
	assert.NoError(t, s.c.validTimeoutLockedForTest(s.h.addrs[1], good))
	assert.Error(t, s.c.validTimeoutLockedForTest(s.h.addrs[2], good), "sent by another validator")

	bad := *good
	bad.LastQC = &types.MonadQC{View: 5, BlockHash: common.Hash{1}}
	assert.Error(t, s.c.validTimeoutLockedForTest(s.h.addrs[1], &bad), "the certificate is not of the view before")
	both := *good
	both.QC = g
	assert.Error(t, s.c.validTimeoutLockedForTest(s.h.addrs[1], &both), "a tip and a QC")
	wrongView := *good
	wrongView.LastQC = hp.qcs[1] // a valid QC, of view 1, for a timeout of view 1
	assert.Error(t, s.c.validTimeoutLockedForTest(s.h.addrs[1], &wrongView), "a QC which is not of the view before")
	none := s.timeout(1, 1, nil, g, g, nil)
	none.QC = nil
	assert.Error(t, s.c.validTimeoutLockedForTest(s.h.addrs[1], none), "neither")
	vote := *good
	vote.TipVote, _ = crypto.Sign(types.MonadVoteHash(1, tip1.Header.Hash()).Bytes(), s.key(2))
	assert.Error(t, s.c.validTimeoutLockedForTest(s.h.addrs[1], &vote), "the tip vote is of another validator")
	wrongSig := *good
	wrongSig.Sig, _ = crypto.Sign(types.MonadTimeoutHash(s.mc.Genesis, 1, 9, 0).Bytes(), s.key(1))
	assert.Error(t, s.c.validTimeoutLockedForTest(s.h.addrs[1], &wrongSig), "the signature is not of what it says")
	late := s.timeout(1, 1, tip1, nil, g, nil)
	late.Tip = &types.MonadTip{Header: tip1.Header, View: 2, Sig: tip1.Sig}
	assert.Error(t, s.c.validTimeoutLockedForTest(s.h.addrs[1], late), "a tip of a later view")
	// the QC form
	qcForm := s.timeout(1, 2, nil, hp.qcs[1], hp.qcs[1], nil)
	assert.NoError(t, s.c.validTimeoutLockedForTest(s.h.addrs[1], qcForm))
	high := s.timeout(1, 2, nil, s.qc(hp.blocks[2], 2, s.quorum()...), hp.qcs[1], nil)
	assert.Error(t, s.c.validTimeoutLockedForTest(s.h.addrs[1], high), "a QC of the view of the timeout")
	// delivered to the core: not kept
	assert.Error(t, s.try(2, msgTimeout, good), "a timeout which is not the sender's")
	s.c.mu.Lock()
	n := len(s.c.timeouts[1])
	s.c.mu.Unlock()
	assert.Equal(t, 0, n)
}

// One vote of a validator in a view counts; the QC is made by the leader of the next view from a quorum of valid votes.
func TestVotesFlood(t *testing.T) {
	s := newScene(t, 4) // this validator leads view 4: the votes of view 3 come to it
	hp := s.happy(3)
	for i := 0; i < 3; i++ {
		s.propose(hp.props[i])
	}
	s.votes()
	for i := 0; i < 200; i++ {
		var h common.Hash
		h[0], h[1] = byte(i), byte(i>>8)
		sig, _ := crypto.Sign(types.MonadVoteHash(3, h).Bytes(), s.key(1))
		s.deliver(1, msgVote, &voteMsg{View: 3, BlockHash: h, Sig: sig})
	}
	s.c.mu.Lock()
	n := len(s.c.votes)
	s.c.mu.Unlock()
	assert.LessOrEqual(t, n, 2, "the flood of one validator made no table")
	for _, i := range []int{2, 3} {
		sig, _ := crypto.Sign(types.MonadVoteHash(3, hp.blocks[3].Hash()).Bytes(), s.key(i))
		s.deliver(i, msgVote, &voteMsg{View: 3, BlockHash: hp.blocks[3].Hash(), Sig: sig})
	}
	waitFor(t, "the QC of view 3 moves the view", 5*time.Second, func() bool { return s.view() == 4 })
	assert.Equal(t, hp.blocks[3].Hash(), s.rec.headBlock().Hash(), "the head is the block of the QC")
	assert.NotNil(t, s.c.Snapshot().Need, "this validator leads view 4 and needs a block on the QC")
}

// No vote leaves when the safety data cannot be written.
func TestNoVoteWithoutSafetyData(t *testing.T) {
	s := newScene(t, 4)
	s.rec.stateErr = assert.AnError
	hp := s.happy(1)
	s.propose(hp.props[0])
	assert.Empty(t, s.votes())
}

// A block far ahead of the clock is not voted for.
func TestNoVoteForABlockFromTheFuture(t *testing.T) {
	now := time.Now()
	// a day ahead, and times which are in the past as an int64 or as a time.Time
	for _, at := range []uint64{uint64(now.Add(24 * time.Hour).Unix()), 1<<63 - 1, 1<<63 + 5, 1<<64 - 1} {
		s := newScene(t, 4)
		s.c.cfg.Now = func() time.Time { return now }
		hp := s.happy(1)
		h := hp.blocks[1].Header()
		h.Time = at
		e, _ := types.ExtractMonadExtra(h)
		e.Seal = nil
		require.NoError(t, types.SetMonadExtra(h, e))
		hash, _ := types.MonadSealHash(h)
		e.Seal, _ = crypto.Sign(hash.Bytes(), s.key(1))
		require.NoError(t, types.SetMonadExtra(h, e))
		future := types.NewBlockWithHeader(h)
		s.propose(s.proposal(future, 1, nil, nil))
		assert.Empty(t, s.votes(), "no vote for a block of the time %d", at)
		s.propose(hp.props[0])
		assert.NotEmpty(t, s.votes())
	}
}

// A block is sent to a validator once in a while, not a thousand times.
func TestGetBlockIsRateLimited(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(1)
	s.propose(hp.props[0])
	s.votes()
	for i := 0; i < 1000; i++ {
		s.deliver(3, msgGetBlock, hp.blocks[1].Hash())
	}
	assert.Len(t, s.rec.take(msgBlock), 1)
}

// What was voted survives a restart: the validator does not vote in the view again, and it does not send an NE after it voted.
func TestSafetySurvivesARestart(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(1)
	s.propose(hp.props[0])
	require.NotEmpty(t, s.votes())
	s.c.Stop()
	again := NewCore(s.rec, Config{RoundTimeout: time.Hour})
	require.NoError(t, again.Start(s.h.genesis))
	defer again.Stop()
	s.c = again
	s.propose(hp.props[0])
	assert.Empty(t, s.votes(), "the restarted validator votes once in a view")
	again.mu.Lock()
	id := types.MonadProposalID(hp.blocks[1].Hash(), 1)
	found := false
	for _, v := range again.voted {
		if v == id {
			found = true
		}
	}
	again.mu.Unlock()
	assert.True(t, found, "the proposal ids voted for are on disk (the NE rule needs them)")
}

// A QC of a block which is not known is asked for; a block which is asked for is taken when it comes.
func TestMissingBlockOfAQC(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(2)
	s.propose(hp.props[0])
	// the proposal of view 2 comes with a parent this validator does not have (it missed view 1)
	s2 := newScene(t, 4)
	hp2 := s2.happy(2)
	s2.propose(hp2.props[1])
	gets := s2.rec.take(msgGetBlock)
	require.Len(t, gets, 1)
	assert.Equal(t, s2.h.addrs[2], gets[0].to)
	s2.deliver(2, msgBlock, hp2.blocks[1])
	assert.NotEmpty(t, s2.votes(), "the proposal is voted for when the parent is there")
	_ = hp
	_ = rlp.EncodeToBytes
}

// The ProposalRequest and the NERequest of one TC are both answered (they used to share one key, so the block was never sent).
func TestBothRequestsOfATCAreAnswered(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(2)
	s.propose(hp.props[0])
	s.propose(hp.props[1])
	s.votes()
	tip2 := s.tip(hp.props[1])
	tc := &types.MonadTC{View: 2, HighTip: tip2}
	for _, i := range []int{1, 2, 3} {
		sig, _ := crypto.Sign(types.MonadTimeoutHash(s.mc.Genesis, 2, 2, 1).Bytes(), s.key(i))
		tc.Entries = append(tc.Entries, types.MonadTimeout{TipView: 2, QCView: 1, Sig: sig})
	}
	require.NoError(t, tc.Verify(s.mc))
	s.deliver(3, msgNERequest, tc) // the NE first, as the leader sends it
	s.deliver(3, msgProposalRequest, tc)
	got := s.rec.take(msgProposalResponse)
	require.Len(t, got, 1, "the block is sent although the NE request came first")
	// the same request twice is answered once
	s.deliver(3, msgProposalRequest, tc)
	assert.Empty(t, s.rec.take(msgProposalResponse))
}

// The leader counts its own no-endorsement: with the NEs of 2f others (and its own) there is an NEC.
func TestLeaderCountsItsOwnNE(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(3)
	s.propose(hp.props[0])
	s.propose(hp.props[1]) // never saw the block of view 3: the NE rule allows its own NE
	s.votes()
	s.tipTimeouts(3, s.tip(hp.props[2]), hp.qcs[2], 1, 2, 3)
	require.Equal(t, uint64(4), s.view())
	require.Nil(t, s.c.Snapshot().Need)
	ne := func(i int) *neMsg {
		sig, _ := crypto.Sign(types.MonadNEHash(s.mc.Genesis, 4, 2).Bytes(), s.key(i))
		return &neMsg{View: 4, QCView: 2, Sig: sig}
	}
	s.deliver(1, msgNE, ne(1))
	assert.Nil(t, s.c.Snapshot().Need, "own and one more: 2 of 3")
	s.deliver(2, msgNE, ne(2))
	assert.NotNil(t, s.c.Snapshot().Need, "own and two more: an NEC, although validator 3 said nothing")
	s.c.mu.Lock()
	sent := s.c.neSent
	s.c.mu.Unlock()
	assert.Equal(t, []uint64{4}, sent)
}

// A leader which voted for the high tip does not endorse its absence, and then needs 2f+1 NEs from others.
func TestLeaderWhichVotedDoesNotCountAnNE(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(3)
	for i := 0; i < 3; i++ {
		s.propose(hp.props[i])
	}
	s.votes()
	s.rec.reject = map[common.Hash]bool{hp.blocks[3].Hash(): true} // the block does not execute again: counts as missing
	s.tipTimeouts(3, s.tip(hp.props[2]), hp.qcs[2], 1, 2)
	s.c.onTimer(3)
	require.Equal(t, uint64(4), s.view())
	s.c.mu.Lock()
	r := s.c.rec
	_, own := r.nes[s.h.addrs[0]]
	s.c.mu.Unlock()
	assert.False(t, own, "this validator voted for the block")
}

// The speculative commit and the commit never go back: an old QC in a timeout does not lower the safe or the finalized block, and a restart takes the
// finalized number of the chain.
func TestCommitsNeverGoBack(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(4)
	for i := 0; i < 4; i++ {
		s.propose(hp.props[i])
	}
	assert.Equal(t, uint64(3), s.rec.safe)
	assert.Equal(t, uint64(2), s.rec.finalized)
	before := len(s.rec.safeCalls)
	beforeFin := len(s.rec.finCalls)
	// the QC of view 1 again, and 2 (old)
	s.c.mu.Lock()
	s.c.processQCLocked(hp.qcs[1], s.h.addrs[1])
	s.c.processQCLocked(hp.qcs[2], s.h.addrs[1])
	s.c.mu.Unlock()
	assert.Len(t, s.rec.safeCalls, before, "no SetSafe below the safe block")
	assert.Len(t, s.rec.finCalls, beforeFin, "no SetFinalized below the finalized block")
	// after a restart the committed number is the one of the chain
	s.c.Stop()
	again := NewCore(s.rec, Config{RoundTimeout: time.Hour})
	require.NoError(t, again.Start(s.h.genesis))
	defer again.Stop()
	again.mu.Lock()
	again.processQCLocked(hp.qcs[2], s.h.addrs[1])
	again.mu.Unlock()
	assert.Len(t, s.rec.finCalls, beforeFin, "the restarted validator does not finalize an older block")
}

// A proposal after the QC of the view before has no TC and no NEC.
func TestHappyProposalWithATC(t *testing.T) {
	s := newScene(t, 4)
	s.rec.noVerify = true
	hp := s.happy(2)
	s.propose(hp.props[0])
	s.votes()
	tc := &types.MonadTC{View: 1, HighTip: s.tip(hp.props[0])}
	for _, i := range []int{1, 2, 3} {
		sig, _ := crypto.Sign(types.MonadTimeoutHash(s.mc.Genesis, 1, 1, 0).Bytes(), s.key(i))
		tc.Entries = append(tc.Entries, types.MonadTimeout{TipView: 1, QCView: 0, Sig: sig})
	}
	require.NoError(t, tc.Verify(s.mc))
	assert.Error(t, s.try(2, msgProposal, s.proposal(hp.blocks[2], 2, tc, nil)), "the block of view 2 extends the QC of view 1 and carries a TC")
	assert.Empty(t, s.votes())
	s.propose(hp.props[1])
	assert.NotEmpty(t, s.votes())
}

// A message which does not hold is an error, so that the peer is dropped: a TC with a bad signature, a vote of another validator, an NE.
func TestInvalidCertificatesDropThePeer(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(1)
	s.propose(hp.props[0])
	s.votes()
	tc := &types.MonadTC{View: 1, HighTip: s.tip(hp.props[0])}
	for _, i := range []int{1, 2, 3} {
		sig, _ := crypto.Sign(types.MonadTimeoutHash(s.mc.Genesis, 1, 1, 0).Bytes(), s.key(i))
		tc.Entries = append(tc.Entries, types.MonadTimeout{TipView: 1, QCView: 0, Sig: sig})
	}
	bad := *tc
	bad.Entries = append([]types.MonadTimeout{}, tc.Entries...)
	bad.Entries[2].Sig = append([]byte{}, bad.Entries[2].Sig...)
	bad.Entries[2].Sig[3] ^= 1
	data, _ := rlp.EncodeToBytes(&bad)
	env, _ := rlp.EncodeToBytes(&envelope{Code: msgTC, Data: data})
	assert.Error(t, s.c.HandleMessage(s.h.addrs[1], env), "a TC with a bad signature")
	vote := &voteMsg{View: 3, BlockHash: hp.blocks[1].Hash(), Sig: make([]byte, 65)}
	data, _ = rlp.EncodeToBytes(vote)
	env, _ = rlp.EncodeToBytes(&envelope{Code: msgVote, Data: data})
	assert.Error(t, s.c.HandleMessage(s.h.addrs[1], env), "a vote which is not signed")
	ne := &neMsg{View: 2, QCView: 0, Sig: make([]byte, 65)}
	s.c.mu.Lock()
	s.c.rec = &recovery{tc: tc, nes: map[common.Address][]byte{}, requested: map[common.Address]bool{}}
	s.c.mu.Unlock()
	data, _ = rlp.EncodeToBytes(ne)
	env, _ = rlp.EncodeToBytes(&envelope{Code: msgNE, Data: data})
	assert.Error(t, s.c.HandleMessage(s.h.addrs[1], env), "an NE which is not signed")
	// a valid TC is not an error
	data, _ = rlp.EncodeToBytes(tc)
	env, _ = rlp.EncodeToBytes(&envelope{Code: msgTC, Data: data})
	assert.NoError(t, s.c.HandleMessage(s.h.addrs[1], env))
}

// What a view leaves behind is cleaned when the view is left: the votes and the proposals which wait.
func TestOldViewsAreForgotten(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(3)
	s.propose(hp.props[2]) // its parent is missing: it waits
	s.c.mu.Lock()
	waiting := len(s.c.pending)
	s.c.incrementLocked(10, nil)
	after := len(s.c.pending)
	s.c.mu.Unlock()
	assert.Equal(t, 1, waiting)
	assert.Equal(t, 0, after)
}
