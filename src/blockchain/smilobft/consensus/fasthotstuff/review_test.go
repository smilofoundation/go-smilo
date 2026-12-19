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

package fasthotstuff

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

// reblock makes the block again with another time (and the seal of its leader).
func (s *scene) reblock(b *types.Block, tm uint64) *types.Block {
	h := b.Header()
	h.Time = tm
	e, _ := types.ExtractFastHotStuffExtra(h)
	e.Seal = nil
	require.NoError(s.t, types.SetFastHotStuffExtra(h, e))
	hash, _ := types.FastHotStuffSealHash(h)
	leader := int(e.Round % uint64(len(s.h.hosts)))
	e.Seal, _ = crypto.Sign(hash.Bytes(), s.h.hosts[leader].key)
	require.NoError(s.t, types.SetFastHotStuffExtra(h, e))
	return types.NewBlockWithHeader(h)
}

// The time of a block is not in the rules of the header, but a validator does not vote for a block which is far ahead of its clock:
// one block of a leader with the clock of a year ahead would stop the chain (every next leader waits for its time).
func TestNoVoteForABlockFromTheFuture(t *testing.T) {
	now := time.Now()
	// a day ahead, and times which are in the past as an int64 or as a time.Time
	for _, at := range []uint64{uint64(now.Add(24 * time.Hour).Unix()), 1<<63 - 1, 1<<63 + 5, 1<<64 - 1} {
		s := newScene(t, 4)
		s.c.cfg.Now = func() time.Time { return now }
		b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
		future := s.reblock(b1, at)
		require.NoError(t, s.h.hosts[0].b.verifyHeader(stubChain{h: s.rec.fakeHost}, future.Header(), nil), "the header rules do not look at the clock")
		s.propose(future)
		assert.Empty(t, s.votes(), "no vote for a block of the time %d", at)
		// the same block of the time of the clock is voted for
		s.propose(s.reblock(b1, uint64(now.Unix())))
		assert.Len(t, s.votes(), 1)
	}
}

// One validator cannot fill the table of the votes: its second vote in a round counts for nothing, whatever the block.
func TestOneVotePerValidatorPerRound(t *testing.T) {
	s := newScene(t, 4)
	q := s.quorum()
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
	s.propose(b2)
	b3 := s.block(b2, 3, s.qc(b2, 2, q...), nil)
	s.propose(b3)
	s.votes()
	for i := 0; i < 200; i++ {
		var h common.Hash
		h[0], h[1] = byte(i), byte(i>>8)
		sig, _ := crypto.Sign(types.FastHotStuffVoteHash(3, h).Bytes(), s.h.hosts[1].key)
		s.feed(1, msgVote, &voteMsg{Round: 3, Hash: h, Sig: sig})
	}
	s.c.mu.Lock()
	n := len(s.c.votes)
	s.c.mu.Unlock()
	assert.LessOrEqual(t, n, 2, "the flood made no table")
	for _, i := range []int{2, 3} {
		sig, _ := crypto.Sign(types.FastHotStuffVoteHash(3, b3.Hash()).Bytes(), s.h.hosts[i].key)
		s.feed(i, msgVote, &voteMsg{Round: 3, Hash: b3.Hash(), Sig: sig})
	}
	waitFor(t, "the honest votes (and this validator's own) make the QC", 5*time.Second, func() bool { return s.round() == 4 })
}

// A validator is answered for a block once in a while, not a thousand times.
func TestGetBlockIsRateLimited(t *testing.T) {
	s := newScene(t, 4)
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	s.votes()
	for i := 0; i < 1000; i++ {
		s.feed(3, msgGetBlock, b1.Hash())
	}
	assert.Len(t, s.rec.take(msgBlock), 1)
}

// A timeout leaves only after it is written: when it cannot be written nothing is sent, and the promise is not kept in memory
// (the timer tries again), so that a restart is not told a lie either way.
func TestTimeoutNeedsTheSafetyData(t *testing.T) {
	s := newScene(t, 4)
	s.rec.stateErr = assert.AnError
	s.c.onTimer(s.round())
	assert.Empty(t, s.rec.take(msgTimeout))
	s.c.mu.Lock()
	assert.Equal(t, uint64(0), s.c.lastTimeout)
	assert.Equal(t, uint64(0), s.c.lastVote)
	s.c.mu.Unlock()
	s.rec.stateErr = nil
	s.c.onTimer(s.round())
	require.Len(t, s.rec.take(msgTimeout), 1)
	state, _ := s.rec.Load()
	var st safety
	require.NoError(t, rlp.DecodeBytes(state, &st))
	assert.Equal(t, uint64(1), st.LastTimeout)
	assert.Equal(t, uint64(1), st.LastVote)
}

// A leader whose QC is below the highest QC of the TC it entered by does not propose: the block would be refused by the rules.
func TestNoProposalBelowTheTC(t *testing.T) {
	s := newScene(t, 4)
	q := s.quorum()
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	qc1 := s.qc(b1, 1, q...)
	tc := s.tc(3, qc1, map[int]uint64{1: 1, 2: 1, 3: 0})
	s.c.mu.Lock()
	s.c.advanceLocked(4, tc) // round 4 is led by validator 0: this one
	s.c.mu.Unlock()
	prop := s.block(s.h.genesis, 4, s.qc(s.h.genesis, 0), tc)
	assert.Error(t, s.c.Propose(prop), "the QC of this leader (round 0) is below the QC of the TC (1)")
	snap := s.c.Snapshot()
	assert.False(t, snap.Proposed)
}

// A proposal which the validator will not vote for is not executed: a leader cannot make it execute a block after block.
func TestNoExecutionWithoutAVote(t *testing.T) {
	s := newScene(t, 4)
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	s.votes()
	before := s.rec.stores
	for i := 0; i < 5; i++ {
		other := s.reblock(b1, b1.Time()+uint64(i)+1)
		s.propose(other)
	}
	assert.Equal(t, before, s.rec.stores, "the validator voted in this round: no block of it is executed again")
}

// The leader which proposed in a round does not propose again in it after a restart.
func TestProposedSurvivesARestart(t *testing.T) {
	s := newScene(t, 4)
	q := s.quorum()
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
	s.propose(b2)
	b3 := s.block(b2, 3, s.qc(b2, 2, q...), nil)
	s.propose(b3)
	qc3 := s.qc(b3, 3, q...)
	s.c.mu.Lock()
	s.c.processQCLocked(qc3, s.h.addrs[0]) // round 4, led by this validator
	s.c.mu.Unlock()
	require.Equal(t, uint64(4), s.round())
	b4 := s.block(b3, 4, qc3, nil)
	require.NoError(t, s.c.Propose(b4))
	s.c.Stop()
	again := NewCore(s.rec, Config{RoundTimeout: time.Hour})
	require.NoError(t, again.Start(s.h.genesis))
	defer again.Stop()
	assert.True(t, again.Snapshot().Proposed || again.Snapshot().Round > 4, "the proposal of the round is remembered")
}

// The safety file is there from the start of a validator.
func TestSafetyFileExistsFromTheStart(t *testing.T) {
	s := newScene(t, 4)
	state, err := s.rec.Load()
	require.NoError(t, err)
	assert.NotEmpty(t, state)
}

// A timeout names the chain: the same round of another chain is another message.
func TestTimeoutHashNamesTheChain(t *testing.T) {
	a, b := common.Hash{1}, common.Hash{2}
	assert.NotEqual(t, types.FastHotStuffTimeoutHash(a, 5, 4), types.FastHotStuffTimeoutHash(b, 5, 4))
	assert.NotEqual(t, types.FastHotStuffTimeoutHash(a, 5, 4), types.FastHotStuffTimeoutHash(a, 5, 3))
	assert.NotEqual(t, types.FastHotStuffTimeoutHash(a, 5, 4), types.FastHotStuffTimeoutHash(a, 6, 4))
}
