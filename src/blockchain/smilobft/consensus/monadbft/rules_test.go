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

// The votes of a proposal go to the leader of its view and to the one of the next view, once.
func TestVoteGoesToTwoLeaders(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(1)
	s.propose(hp.props[0])
	var to []common.Address
	for _, m := range s.rec.take(msgVote) {
		to = append(to, m.to)
	}
	assert.ElementsMatch(t, []common.Address{s.h.addrs[1], s.h.addrs[2]}, to, "to the leaders of the view 1 and 2")
	s.propose(hp.props[0])
	assert.Empty(t, s.votes(), "one vote in a view")
	// a block of the same view by the same leader (an equivocation) is not voted for either
	other := s.block(s.h.genesis, 1, s.genesisQC())
	h := other.Header()
	h.GasLimit += 9
	ex, _ := types.ExtractMonadExtra(h)
	ex.Seal = nil
	require.NoError(t, types.SetMonadExtra(h, ex))
	hash, _ := types.MonadSealHash(h)
	ex.Seal, _ = crypto.Sign(hash.Bytes(), s.key(1))
	require.NoError(t, types.SetMonadExtra(h, ex))
	s.propose(s.proposal(types.NewBlockWithHeader(h), 1, nil, nil))
	assert.Empty(t, s.votes())
}

// After a timeout in a view there is no vote in it, and the timeout message has the tip with its vote, or the QC, one of them.
func TestTimeoutMessage(t *testing.T) {
	s := newScene(t, 4)
	// a timeout with nothing voted: the QC form, the genesis QC as the certificate of the view before
	s.c.onTimer(1)
	to := s.rec.take(msgTimeout)
	require.Len(t, to, 1)
	var m timeoutMsg
	require.NoError(t, rlp.DecodeBytes(to[0].raw, &m))
	assert.Nil(t, m.Tip)
	require.NotNil(t, m.QC)
	assert.Equal(t, uint64(0), m.QC.View)
	assert.NotNil(t, m.LastQC)
	assert.NoError(t, s.c.validTimeoutLockedForTest(s.h.addrs[0], &m))
	// no vote in a view which timed out
	hp := s.happy(1)
	s.propose(hp.props[0])
	assert.Empty(t, s.votes())

	// a validator which voted: the tip form
	s2 := newScene(t, 4)
	hp2 := s2.happy(2)
	s2.propose(hp2.props[0])
	s2.votes()
	s2.c.onTimer(1)
	var m2 timeoutMsg
	got := s2.rec.take(msgTimeout)
	require.Len(t, got, 1)
	require.NoError(t, rlp.DecodeBytes(got[0].raw, &m2))
	require.NotNil(t, m2.Tip)
	assert.Nil(t, m2.QC)
	assert.Equal(t, uint64(1), m2.Tip.View)
	assert.NoError(t, s2.c.validTimeoutLockedForTest(s2.h.addrs[0], &m2))
	// the tip survives a restart
	state, _ := s2.rec.Load()
	s2.c.Stop()
	again := NewCore(s2.rec, Config{RoundTimeout: time.Hour})
	require.NoError(t, again.Start(s2.h.genesis))
	defer again.Stop()
	again.mu.Lock()
	tip := again.localTip
	voted := again.highestVoted
	again.mu.Unlock()
	require.NotNil(t, tip, "the local tip is on disk: the next timeout names it")
	assert.Equal(t, hp2.blocks[1].Hash(), tip.Header.Hash())
	assert.Equal(t, uint64(1), voted)
	_ = state
}

func (c *Core) validTimeoutLockedForTest(from common.Address, m *timeoutMsg) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, err := c.validTimeoutLocked(from, m)
	return err
}

// timeoutsOf are the timeout messages of the validators for the view, each with the tip. The tests which use it are of the recovery after a TC
// with a high tip, which is made when the tips are not a quorum for one block: with 2f+1 tips of one block the fast recovery makes a QC of
// them (fastrecovery.go) and there is no TC, so these tests run without it (fastrecovery_test.go has the ones with it).
func (s *scene) tipTimeouts(view uint64, tip *types.MonadTip, lastQC *types.MonadQC, who ...int) {
	s.c.noFastRecovery = true
	for _, i := range who {
		s.deliver(i, msgTimeout, s.timeout(i, view, tip, nil, lastQC, nil))
	}
}

// A TC with the high tip is answered by the leader of the next view with the block again (a proposal again), and the validator
// which votes for it keeps the high tip of the TC as its tip, not the proposal.
func TestProposalAgainIsVotedAndTheTipIsTheHighTip(t *testing.T) { forms(t, testProposalAgain) }

func testProposalAgain(t *testing.T, bls bool) {
	s := newSceneOf(t, 4, bls)
	hp := s.happy(1)
	s.propose(hp.props[0]) // this validator voted for the block of view 1
	s.votes()
	tip1 := s.tip(hp.props[0])
	// the view 1 times out for the others, who all have the tip
	tc := s.tcOf(1, map[int][2]uint64{1: {1, 0}, 2: {1, 0}, 3: {1, 0}})
	tc.HighTip = tip1
	require.NoError(t, tc.Verify(s.mc))
	// the TC reaches this validator first (it enters view 2), then the proposal again by the leader of view 2
	s.deliver(2, msgTC, tc)
	assert.Equal(t, uint64(2), s.view())
	again := s.proposal(hp.blocks[1], 2, tc, nil)
	s.propose(again)
	v := s.votes()
	require.Len(t, v, 2, "voted (to two leaders) although the TC took it to the view before: IncrementView does not abort")
	assert.Equal(t, uint64(2), v[0].View)
	assert.Equal(t, hp.blocks[1].Hash(), v[0].BlockHash, "a vote for the block, in view 2")
	s.c.mu.Lock()
	tip := s.c.localTip
	s.c.mu.Unlock()
	assert.Equal(t, uint64(1), tip.View, "the tip of the validator is the high tip of the TC, not the proposal again")
	assert.Equal(t, tip1.Sig, tip.Sig)

	// a proposal again of another block than the high tip, or with a TC of another view, is not voted for
	s2 := newSceneOf(t, 4, bls)
	hp2 := s2.happy(2)
	s2.propose(hp2.props[0])
	s2.votes()
	tip1b := s2.tip(hp2.props[0])
	tc2 := s2.tcOf(1, map[int][2]uint64{1: {1, 0}, 2: {1, 0}, 3: {1, 0}})
	tc2.HighTip = tip1b
	require.NoError(t, tc2.Verify(s2.mc))
	s2.deliver(2, msgTC, tc2)
	require.Equal(t, uint64(2), s2.view())
	wrong := s2.proposal(hp2.blocks[2], 2, tc2, nil) // the block of view 2: not the high tip
	assert.Error(t, s2.try(2, msgProposal, wrong), "a proposal again of a block which is not the high tip")
	assert.Empty(t, s2.votes())
}

// The leader of the view after the TC proposes the high tip again when it has the block.
func TestLeaderProposesTheHighTipAgain(t *testing.T) { forms(t, testLeaderProposesAgain) }

func testLeaderProposesAgain(t *testing.T, bls bool) {
	s := newSceneOf(t, 4, bls) // validator 0 leads view 4
	hp := s.happy(3)
	for i := 0; i < 3; i++ {
		s.propose(hp.props[i])
	}
	s.votes()
	assert.Equal(t, uint64(3), s.view())
	tip3 := s.tip(hp.props[2])
	// the view 3 times out: 1 and 2 have the tip; this validator times out too
	s.tipTimeouts(3, tip3, hp.qcs[2], 1, 2)
	s.c.onTimer(3)
	require.Equal(t, uint64(4), s.view(), "a quorum of timeouts: the TC takes the validators to view 4")
	var found *proposalMsg
	for _, m := range s.rec.take(msgProposal) {
		var p proposalMsg
		require.NoError(t, rlp.DecodeBytes(m.raw, &p))
		found = &p
	}
	require.NotNil(t, found, "this validator leads view 4 and proposes")
	assert.Equal(t, uint64(4), found.View)
	assert.Equal(t, hp.blocks[3].Hash(), found.Block.Hash(), "the block of the high tip, again")
	require.NotNil(t, found.TC)
	assert.NotNil(t, found.TC.HighTip)
	assert.Nil(t, found.NEC)
}

// A leader which does not have the block of the high tip asks for it and for the no-endorsements: with a quorum of NEs it makes a fresh block
// on the QC of the tip, with the TC and the NEC; with the block it proposes the block again.
func TestMissingHighTipGivesAnNEC(t *testing.T) { forms(t, testMissingHighTipGivesAnNEC) }

func testMissingHighTipGivesAnNEC(t *testing.T, bls bool) {
	s := newSceneOf(t, 4, bls)
	hp := s.happy(3)
	s.propose(hp.props[0])
	s.propose(hp.props[1]) // this validator never saw the block of view 3
	s.votes()
	tip3 := s.tip(hp.props[2])
	s.tipTimeouts(3, tip3, hp.qcs[2], 1, 2, 3)
	require.Equal(t, uint64(4), s.view())
	assert.NotEmpty(t, s.rec.take(msgNERequest), "the leader asks for the no-endorsements")
	assert.NotEmpty(t, s.rec.take(msgProposalRequest), "and for the block")
	assert.Nil(t, s.c.Snapshot().Need, "nothing to make yet")
	ne := func(i int) *neMsg { return s.neMsg(i, 4, 2) }
	s.deliver(1, msgNE, ne(1))
	s.deliver(1, msgNE, ne(1)) // twice
	assert.Error(t, s.try(2, msgNE, ne(1)), "the NE of 1 sent by 2")
	assert.Nil(t, s.c.Snapshot().Need)
	s.deliver(2, msgNE, ne(2))
	s.deliver(3, msgNE, ne(3))
	need := s.c.Snapshot().Need
	require.NotNil(t, need, "2f+1 NEs: a fresh block may be made")
	assert.Equal(t, uint64(4), need.View)
	assert.Equal(t, hp.qcs[2].BlockHash, need.QC.BlockHash, "on the QC of the tip")
	require.NotNil(t, need.NEC)
	assert.NoError(t, s.mc.VerifyNEC(need.NEC))
	assert.Equal(t, bls, need.NEC.HasBLS(), "the NEC is of the form of the chain")
	// the block is made and proposed with the TC and the NEC
	b := s.block(hp.blocks[2], 4, need.QC)
	require.NoError(t, s.c.Propose(b))
	var p proposalMsg
	got := s.rec.take(msgProposal)
	require.NotEmpty(t, got)
	require.NoError(t, rlp.DecodeBytes(got[len(got)-1].raw, &p))
	assert.NotNil(t, p.NEC)
	assert.NotNil(t, p.TC)
	assert.Equal(t, b.Hash(), p.Block.Hash())

	// the other way: the block comes back instead
	s2 := newSceneOf(t, 4, bls)
	hp2 := s2.happy(3)
	s2.propose(hp2.props[0])
	s2.propose(hp2.props[1])
	s2.votes()
	s2.tipTimeouts(3, s2.tip(hp2.props[2]), hp2.qcs[2], 1, 2, 3)
	require.Equal(t, uint64(4), s2.view())
	s2.rec.take(msgProposalRequest)
	s2.deliver(1, msgProposalResponse, hp2.blocks[3])
	var again proposalMsg
	got = s2.rec.take(msgProposal)
	require.NotEmpty(t, got, "the block is proposed again")
	require.NoError(t, rlp.DecodeBytes(got[len(got)-1].raw, &again))
	assert.Equal(t, hp2.blocks[3].Hash(), again.Block.Hash())
	assert.Nil(t, again.NEC)
}

// A block which is there but does not execute counts as missing: the leader asks for the NEs.
func TestUnexecutableHighTipCountsAsMissing(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(3)
	s.propose(hp.props[0])
	s.propose(hp.props[1])
	s.votes()
	s.rec.reject = map[common.Hash]bool{hp.blocks[3].Hash(): true}
	s.rec.mu.Lock()
	s.rec.blocks[hp.blocks[3].Hash()] = hp.blocks[3] // the node has it, it does not run
	s.rec.mu.Unlock()
	s.tipTimeouts(3, s.tip(hp.props[2]), hp.qcs[2], 1, 2, 3)
	require.Equal(t, uint64(4), s.view())
	assert.NotEmpty(t, s.rec.take(msgNERequest), "an unexecutable block is a missing block")
	assert.Empty(t, s.rec.take(msgProposal), "it is not proposed again")
}

// No NE for a block this validator voted for; one NE in a view, written before it is sent.
func TestNoEndorsementRules(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(2)
	s.propose(hp.props[0])
	s.propose(hp.props[1]) // voted views 1 and 2
	s.votes()
	mkTC := func(tip *types.MonadTip, tipView, qcView uint64) *types.MonadTC {
		tc := &types.MonadTC{View: 2, HighTip: tip}
		for _, i := range []int{1, 2, 3} {
			sig, _ := crypto.Sign(types.MonadTimeoutHash(s.mc.Genesis, 2, tipView, qcView).Bytes(), s.key(i))
			tc.Entries = append(tc.Entries, types.MonadTimeout{TipView: tipView, QCView: qcView, Sig: sig})
		}
		return tc
	}
	voted := mkTC(s.tip(hp.props[1]), 2, 1)
	require.NoError(t, voted.Verify(s.mc))
	s.deliver(3, msgNERequest, voted) // the leader of view 3 asks
	assert.Empty(t, s.rec.take(msgNE), "no NE for the block of view 2: this validator voted for it")

	// another block of view 2 which this validator did not vote for (the leader of view 2 equivocated)
	other := s.block(hp.blocks[1], 2, hp.qcs[1])
	h := other.Header()
	h.GasLimit += 7
	ex, _ := types.ExtractMonadExtra(h)
	ex.Seal = nil
	require.NoError(t, types.SetMonadExtra(h, ex))
	hash, _ := types.MonadSealHash(h)
	ex.Seal, _ = crypto.Sign(hash.Bytes(), s.key(2))
	require.NoError(t, types.SetMonadExtra(h, ex))
	otherP := s.proposal(types.NewBlockWithHeader(h), 2, nil, nil)
	unvoted := mkTC(s.tip(otherP), 2, 1)
	require.NoError(t, unvoted.Verify(s.mc))
	s.c.mu.Lock()
	delete(s.c.reqs, reqKey{s.h.addrs[3], 2*16 + uint64(msgNERequest)})
	s.c.mu.Unlock()
	s.rec.stateErr = assert.AnError
	s.deliver(3, msgNERequest, unvoted)
	assert.Empty(t, s.rec.take(msgNE), "the NE is written before it is sent")
	s.rec.stateErr = nil
	s.c.mu.Lock()
	delete(s.c.reqs, reqKey{s.h.addrs[3], 2*16 + uint64(msgNERequest)})
	s.c.mu.Unlock()
	s.deliver(3, msgNERequest, unvoted)
	got := s.rec.take(msgNE)
	require.Len(t, got, 1, "an NE for a block which this validator did not vote for")
	assert.Equal(t, s.h.addrs[3], got[0].to)
	var ne neMsg
	require.NoError(t, rlp.DecodeBytes(got[0].raw, &ne))
	assert.Equal(t, uint64(3), ne.View)
	assert.Equal(t, uint64(1), ne.QCView)
	// the NE of the view is not sent twice, and not after a restart
	s.deliver(3, msgNERequest, unvoted)
	assert.Empty(t, s.rec.take(msgNE))
	s.c.Stop()
	again := NewCore(s.rec, Config{RoundTimeout: time.Hour})
	require.NoError(t, again.Start(s.h.genesis))
	defer again.Stop()
	again.mu.Lock()
	sentViews := again.neSent
	again.mu.Unlock()
	assert.Equal(t, []uint64{3}, sentViews, "the NE sent is on disk")
	// a request from a validator which is not the leader of the next view is ignored
	s3 := newScene(t, 4)
	hp3 := s3.happy(2)
	s3.propose(hp3.props[0])
	s3.propose(hp3.props[1])
	s3.votes()
	other3 := s3.block(hp3.blocks[1], 2, hp3.qcs[1])
	h3 := other3.Header()
	h3.GasLimit += 7
	ex3, _ := types.ExtractMonadExtra(h3)
	ex3.Seal = nil
	require.NoError(t, types.SetMonadExtra(h3, ex3))
	hash3, _ := types.MonadSealHash(h3)
	ex3.Seal, _ = crypto.Sign(hash3.Bytes(), s3.key(2))
	require.NoError(t, types.SetMonadExtra(h3, ex3))
	tc3 := &types.MonadTC{View: 2, HighTip: s3.tip(s3.proposal(types.NewBlockWithHeader(h3), 2, nil, nil))}
	for _, i := range []int{1, 2, 3} {
		sig, _ := crypto.Sign(types.MonadTimeoutHash(s3.mc.Genesis, 2, 2, 1).Bytes(), s3.key(i))
		tc3.Entries = append(tc3.Entries, types.MonadTimeout{TipView: 2, QCView: 1, Sig: sig})
	}
	require.NoError(t, tc3.Verify(s3.mc))
	s3.deliver(1, msgNERequest, tc3) // validator 1 is not the leader of view 3
	assert.Empty(t, s3.rec.take(msgNE))
	s3.deliver(3, msgNERequest, tc3) // validator 3 is
	assert.Len(t, s3.rec.take(msgNE), 1, "the same request from the leader gets the NE")
}

// The commit rules: a QC of a fresh proposal commits its block speculatively (Safe), and with the QC of its parent in the view before, the
// parent; the QC of a proposal again commits nothing.
func TestCommitAndSpecCommit(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(3)
	for i := 0; i < 3; i++ {
		s.propose(hp.props[i])
	}
	// p3 carries the QC of b2 (view 2): b2 is safe, and b1 (QC of b2's parent in the view before) is committed
	assert.Equal(t, uint64(2), s.rec.safe)
	assert.Equal(t, uint64(1), s.rec.finalized)
	// the QC of b3 as a QC of a proposal again (view 9): nothing more is committed
	again := s.qc(hp.blocks[3], 9, s.quorum()...)
	s.c.mu.Lock()
	s.c.processQCLocked(again, s.h.addrs[1])
	s.c.mu.Unlock()
	assert.Equal(t, uint64(2), s.rec.safe, "a QC of a proposal again does not commit speculatively")
	assert.Equal(t, uint64(1), s.rec.finalized)
	// the QC of b3 in its own view commits b2 (consecutive views)
	s.c.mu.Lock()
	s.c.processQCLocked(hp.qcs[3], s.h.addrs[1])
	s.c.mu.Unlock()
	assert.Equal(t, uint64(3), s.rec.safe)
	assert.Equal(t, uint64(2), s.rec.finalized)

	// a fresh block after a gap: b4 of view 6 on the QC of view 3 (the views 4 and 5 failed): its QC makes it safe and commits nothing
	gap := s.block(hp.blocks[3], 6, hp.qcs[3])
	require.NoError(t, s.rec.StoreBlock(gap))
	gapQC := s.qc(gap, 6, s.quorum()...)
	s.c.mu.Lock()
	s.c.processQCLocked(gapQC, s.h.addrs[1])
	s.c.mu.Unlock()
	assert.Equal(t, uint64(4), s.rec.safe, "the block is safe in its own view")
	assert.Equal(t, uint64(2), s.rec.finalized, "its QC (view 6) and the QC of its parent (view 3) are not of consecutive views: nothing is committed")
}
