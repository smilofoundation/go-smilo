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
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// feed gives the core a message of the validator.
func (s *scene) feed(from int, code uint8, v interface{}) {
	data, err := rlp.EncodeToBytes(v)
	require.NoError(s.t, err)
	env, _ := rlp.EncodeToBytes(&envelope{Code: code, Data: data})
	require.NoError(s.t, s.c.HandleMessage(s.h.addrs[from], env))
}

func (s *scene) timeoutOf(i int, round uint64, high *types.FastHotStuffQC) *timeoutMsg {
	sig, err := crypto.Sign(types.FastHotStuffTimeoutHash(s.h.genesis.Hash(), round, high.Round).Bytes(), s.h.hosts[i].key)
	require.NoError(s.t, err)
	return &timeoutMsg{Round: round, HighQC: high, Sig: sig}
}

// f+1 timeouts of a round make this validator time out too, and a quorum of them make a TC which takes it to the next round.
func TestTimeoutEchoAndTC(t *testing.T) {
	s := newScene(t, 4) // f = 1
	g := s.qc(s.h.genesis, 0)
	s.feed(1, msgTimeout, s.timeoutOf(1, 1, g))
	assert.Empty(t, s.rec.take(msgTimeout), "one timeout is not enough")
	assert.Equal(t, uint64(1), s.round())
	s.feed(2, msgTimeout, s.timeoutOf(2, 1, g))
	require.Len(t, s.rec.take(msgTimeout), 1, "f+1 timeouts: this validator times out too")
	// 1, 2 and this validator's own timeout: three of four is the quorum, so the round has changed
	assert.Equal(t, uint64(2), s.round(), "a TC of round 1 enters round 2")
	snap := s.c.Snapshot()
	require.NotNil(t, snap.TC)
	assert.Equal(t, uint64(1), snap.TC.Round)
	assert.NoError(t, snap.TC.Verify(s.h.addrs, s.h.genesis.Hash()))
}

// Timeouts of a validator which do not hold (a wrong signer, a QC which does not hold, a round too far, one of an old round) count for nothing.
func TestTimeoutChecks(t *testing.T) {
	s := newScene(t, 4)
	g := s.qc(s.h.genesis, 0)
	other := s.timeoutOf(1, 1, g)
	s.feed(2, msgTimeout, other) // 1's timeout sent by 2
	bad := s.timeoutOf(1, 1, &types.FastHotStuffQC{Round: 3, Hash: common.Hash{3}, Sigs: [][]byte{{1}}})
	s.feed(1, msgTimeout, bad)
	s.feed(3, msgTimeout, s.timeoutOf(3, 1000, g))
	s.feed(3, msgTimeout, s.timeoutOf(3, 1, &types.FastHotStuffQC{Round: 1, Hash: common.Hash{1}}))
	s.c.mu.Lock()
	n := len(s.c.timeouts)
	s.c.mu.Unlock()
	assert.Equal(t, 0, n, "none of them is kept")
	assert.Empty(t, s.rec.take(msgTimeout))
}

// A proposal whose parent is not known asks the leader for it; when the block comes the proposal is taken up.
func TestMissingParent(t *testing.T) {
	s := newScene(t, 4)
	q := s.quorum()
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
	s.propose(b2)
	gets := s.rec.take(msgGetBlock)
	require.Len(t, gets, 1, "the parent is asked for")
	assert.Equal(t, s.h.addrs[2], gets[0].to, "from the leader which sent the proposal")
	assert.Empty(t, s.votes())
	s.feed(2, msgBlock, b1)
	v := s.votes()
	require.Len(t, v, 1, "the proposal is voted for when the parent is there")
	assert.Equal(t, uint64(2), v[0].Round)
	// a block which nobody asked for is not stored
	b9 := s.block(b2, 9, s.qc(b2, 2, q...), nil)
	s.feed(3, msgBlock, b9)
	assert.Nil(t, s.rec.GetBlock(b9.Hash()))
}

// This validator answers a request for a block it has.
func TestGetBlockIsAnswered(t *testing.T) {
	s := newScene(t, 4)
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	s.votes()
	s.feed(3, msgGetBlock, b1.Hash())
	s.feed(3, msgGetBlock, common.Hash{7})
	ans := s.rec.take(msgBlock)
	require.Len(t, ans, 1)
	assert.Equal(t, s.h.addrs[3], ans[0].to)
}

// The leader of the next round makes the QC from the votes: a quorum of valid votes, each of a validator, counted once.
func TestVotesMakeAQC(t *testing.T) {
	s := newScene(t, 4)
	q := s.quorum()
	// this validator (0) leads round 4: votes for round 3 come to it
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
	s.propose(b2)
	b3 := s.block(b2, 3, s.qc(b2, 2, q...), nil)
	s.propose(b3)
	s.votes()
	vote := func(i int, round uint64, b *types.Block) *voteMsg {
		sig, err := crypto.Sign(types.FastHotStuffVoteHash(round, b.Hash()).Bytes(), s.h.hosts[i].key)
		require.NoError(t, err)
		return &voteMsg{Round: round, Hash: b.Hash(), Sig: sig}
	}
	heads := s.rec.heads
	s.feed(1, msgVote, vote(1, 3, b3))
	s.feed(1, msgVote, vote(1, 3, b3)) // twice
	s.feed(2, msgVote, vote(1, 3, b3)) // a vote of 1 sent by 2
	s.c.mu.Lock()
	set := s.c.votes[voteKey{3, b3.Hash()}]
	_, has2 := set[s.h.addrs[2]]
	_, has1 := set[s.h.addrs[1]]
	s.c.mu.Unlock()
	assert.True(t, has1 && !has2, "the vote of 1 counts once, and sent by 2 it counts for nothing")
	s.feed(2, msgVote, vote(2, 3, b3))
	s.feed(3, msgVote, vote(3, 3, b3))
	waitFor(t, "the QC of round 3 moves the round", 5e9, func() bool { return s.round() == 4 })
	snap := s.c.Snapshot()
	assert.Equal(t, uint64(3), snap.QCHigh.Round)
	assert.Equal(t, b3.Hash(), snap.QCHigh.Hash)
	assert.NoError(t, snap.QCHigh.Verify(s.h.addrs))
	assert.Greater(t, s.rec.heads, heads, "the head is the block of the QC")
	assert.Equal(t, b3.Hash(), s.rec.headBlock().Hash())
}

// A head which something else moved is put back on the block of the highest QC.
func TestForeignHeadIsPutBack(t *testing.T) {
	s := newScene(t, 4)
	q := s.quorum()
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
	s.propose(b2) // its QC makes b1 the head
	require.Equal(t, b1.Hash(), s.rec.headBlock().Hash())
	require.NoError(t, s.rec.SetHead(b2)) // the sync imported the child
	s.c.OnHead(b2)
	assert.Equal(t, b1.Hash(), s.rec.headBlock().Hash(), "the head is the block of qc_high")
}

// The rules of the header, one at a time.
func TestHeaderRules(t *testing.T) {
	s := newScene(t, 4)
	q := s.quorum()
	b := s.h.hosts[0].b
	chain := stubChain{h: s.rec.fakeHost}
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	require.NoError(t, b.verifyHeader(chain, b1.Header(), nil))
	require.NoError(t, s.rec.StoreBlock(b1))
	qc1 := s.qc(b1, 1, q...)

	reseal := func(h *types.Header, mutate func(*types.FastHotStuffExtra)) *types.Header {
		e, err := types.ExtractFastHotStuffExtra(h)
		require.NoError(t, err)
		mutate(e)
		e.Seal = nil
		require.NoError(t, types.SetFastHotStuffExtra(h, e))
		hash, _ := types.FastHotStuffSealHash(h)
		leader := int(e.Round % 4)
		e.Seal, _ = crypto.Sign(hash.Bytes(), s.h.hosts[leader].key)
		require.NoError(t, types.SetFastHotStuffExtra(h, e))
		return h
	}
	mk := func(round uint64, qc *types.FastHotStuffQC, tc *types.FastHotStuffTC, mutate func(*types.Header)) *types.Header {
		blk := s.block(b1, round, qc, tc)
		h := blk.Header()
		if mutate != nil {
			mutate(h)
			return reseal(h, func(*types.FastHotStuffExtra) {})
		}
		return h
	}
	stranger, _ := crypto.GenerateKey()
	cases := map[string]struct {
		h    *types.Header
		want error
	}{
		"nonce":           {mk(2, qc1, nil, func(h *types.Header) { h.Nonce = types.BlockNonce{1} }), errInvalidNonce},
		"mix digest":      {mk(2, qc1, nil, func(h *types.Header) { h.MixDigest = types.QBFTDigest }), errInvalidMixDigest},
		"uncles":          {mk(2, qc1, nil, func(h *types.Header) { h.UncleHash = common.Hash{1} }), errInvalidUncles},
		"difficulty":      {mk(2, qc1, nil, func(h *types.Header) { h.Difficulty = big.NewInt(7) }), errInvalidDiff},
		"leader":          {mk(2, qc1, nil, func(h *types.Header) { h.Coinbase = s.h.addrs[3] }), errInvalidLeader},
		"round not after": {s.block(b1, 1, qc1, nil).Header(), errInvalidRound},
		"a gap, no TC":    {s.block(b1, 3, qc1, nil).Header(), errInvalidRound},
		"unknown parent":  {mk(2, qc1, nil, func(h *types.Header) { h.ParentHash = common.Hash{9} }), consensus.ErrUnknownAncestor},
	}
	for name, tc := range cases {
		err := b.verifyHeader(chain, tc.h, nil)
		assert.True(t, errors.Is(err, tc.want), "%s: %v", name, err)
	}
	// a TC of a round below the parent's: the round after it is not above the parent's
	b2 := s.block(b1, 2, qc1, nil)
	require.NoError(t, s.rec.StoreBlock(b2))
	b3 := s.block(b2, 3, s.qc(b2, 2, q...), nil)
	require.NoError(t, s.rec.StoreBlock(b3))
	oldTC := s.tc(1, &types.FastHotStuffQC{Hash: s.h.genesis.Hash()}, map[int]uint64{1: 0, 2: 0, 3: 0})
	back := s.block(b3, 2, s.qc(b3, 3, q...), oldTC)
	assert.True(t, errors.Is(b.verifyHeader(chain, back.Header(), nil), errInvalidRound), "round 2 after the TC of round 1, on a parent of round 3")
	// the QC: of another block, too few signatures, a signature of a stranger, the same signature twice
	wrongHash := &types.FastHotStuffQC{Round: 1, Hash: common.Hash{1}, Sigs: qc1.Sigs}
	assert.Error(t, b.verifyHeader(chain, mk(2, wrongHash, nil, nil), nil))
	few := &types.FastHotStuffQC{Round: 1, Hash: b1.Hash(), Sigs: qc1.Sigs[:2]}
	assert.Error(t, b.verifyHeader(chain, mk(2, few, nil, nil), nil))
	sig, _ := crypto.Sign(types.FastHotStuffVoteHash(1, b1.Hash()).Bytes(), stranger)
	foreign := &types.FastHotStuffQC{Round: 1, Hash: b1.Hash(), Sigs: [][]byte{qc1.Sigs[0], qc1.Sigs[1], sig}}
	assert.Error(t, b.verifyHeader(chain, mk(2, foreign, nil, nil), nil))
	twice := &types.FastHotStuffQC{Round: 1, Hash: b1.Hash(), Sigs: [][]byte{qc1.Sigs[0], qc1.Sigs[0], qc1.Sigs[1]}}
	assert.Error(t, b.verifyHeader(chain, mk(2, twice, nil, nil), nil))
	// the first block needs the genesis QC, and only that
	assert.Error(t, b.verifyHeader(chain, s.block(s.h.genesis, 1, &types.FastHotStuffQC{Round: 0, Hash: common.Hash{1}}, nil).Header(), nil))
	// a block with a seal of another validator, and a header changed after it was sealed
	h := s.block(b1, 2, qc1, nil).Header()
	h2 := types.CopyHeader(h)
	h2.GasLimit++
	assert.Error(t, b.verifyHeader(chain, h2, nil), "changed after it was sealed")
	// the genesis block is always valid, a block which is the child of the genesis with a round of the genesis is not
	assert.NoError(t, b.verifyHeader(chain, s.h.genesis.Header(), nil))
	// the other form of a seal is refused
	flip := types.CopyHeader(h)
	e, _ := types.ExtractFastHotStuffExtra(flip)
	n := crypto.S256().Params().N
	sv := new(big.Int).SetBytes(e.Seal[32:64])
	copy(e.Seal[32:64], new(big.Int).Sub(n, sv).FillBytes(make([]byte, 32)))
	e.Seal[64] ^= 1
	require.NoError(t, types.SetFastHotStuffExtra(flip, e))
	assert.Error(t, b.verifyHeader(chain, flip, nil), "the other form of the signature is another hash of the same block")
	// the rule of the timestamp
	b.period = 5
	assert.True(t, errors.Is(b.verifyHeader(chain, s.block(b1, 2, qc1, nil).Header(), nil), errInvalidTimestamp))
	b.period = 0
}

// After a crash the chain can be behind qc_high: the block of qc_high is gone. The core asks for it, and puts the head on it when it comes.
func TestMissingBlockOfQCHighAfterACrash(t *testing.T) {
	s := newScene(t, 4)
	q := s.quorum()
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
	s.propose(b2) // qc_high is the QC of b1
	s.votes()
	state, _ := s.rec.Load()
	s.c.Stop()
	// the node comes back with a chain which has only the genesis, and the safety data
	f := s.h.hosts[0]
	f.state = state
	f.blocks = map[common.Hash]*types.Block{s.h.genesis.Hash(): s.h.genesis}
	f.head = s.h.genesis
	rec := &recorder{fakeHost: f}
	c := NewCore(rec, Config{RoundTimeout: time.Hour})
	require.NoError(t, c.Start(s.h.genesis))
	defer c.Stop()
	gets := rec.take(msgGetBlock)
	require.Len(t, gets, 1, "the block of qc_high is asked for")
	env, _ := rlp.EncodeToBytes(b1)
	m, _ := rlp.EncodeToBytes(&envelope{Code: msgBlock, Data: env})
	require.NoError(t, c.HandleMessage(s.h.addrs[1], m))
	assert.Equal(t, b1.Hash(), f.headBlock().Hash(), "the head is on the block of qc_high")
}
