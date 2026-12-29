package monadbft

import (
	"fmt"
	"math/rand"
	"os"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/monadcert"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// The fast recovery (fastrecovery.go): the backup QC, which the leader of a view makes of the votes sent to it and broadcasts, and the QC
// which the tip votes of the timeouts make. The validator 0 of four leads the views 4, 8, ... and the leader of the view 3 is validator 3.

// qcMessages are the QCs which the core broadcast.
func (s *scene) qcMessages() []types.MonadQC {
	var out []types.MonadQC
	for _, m := range s.rec.take(msgQC) {
		var qc types.MonadQC
		require.NoError(s.t, rlp.DecodeBytes(m.raw, &qc))
		out = append(out, qc)
	}
	return out
}

// toView brings the core of validator 0 to the view 4 on the happy chain of three blocks: it votes for the first three proposals, and the QC
// of the view 3 comes from its leader.
func (s *scene) toView4() *happy {
	hp := s.happy(4)
	for v := 1; v <= 3; v++ {
		s.propose(hp.props[v-1])
	}
	s.deliver(3, msgQC, hp.qcs[3])
	require.Equal(s.t, uint64(4), s.view())
	s.rec.take(msgVote)
	s.rec.take(msgQC)
	return hp
}

func TestBackupQCFromTheVotesToTheLeaderOfTheView(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s := newSceneOf(t, 4, bls)
		hp := s.toView4()
		b4 := hp.blocks[4]
		require.NoError(t, s.rec.StoreBlock(b4))
		// validator 0 leads the view 4 and validator 1 the view 5: the votes for the block of the view 4 are for both of them
		s.deliver(1, msgVote, s.voteMsg(1, 4, b4.Hash()))
		s.deliver(2, msgVote, s.voteMsg(2, 4, b4.Hash()))
		assert.Equal(t, uint64(4), s.view(), "two votes of four are not a quorum")
		assert.Empty(t, s.qcMessages())
		s.deliver(3, msgVote, s.voteMsg(3, 4, b4.Hash()))
		got := s.qcMessages()
		require.Len(t, got, 1, "the leader of the view broadcasts the QC it made")
		assert.Equal(t, uint64(4), got[0].View)
		assert.Equal(t, b4.Hash(), got[0].BlockHash)
		assert.NoError(t, s.mc.VerifyQC(&got[0]))
		assert.Equal(t, uint64(5), s.view(), "and it goes on to the next view")
		assert.Equal(t, uint64(4), s.c.Snapshot().HighQC.View)
		// a fourth vote, and the same QC again: nothing is sent twice
		s.deliver(1, msgQC, &got[0])
		assert.Empty(t, s.qcMessages())
	})
}

func TestBackupQCNeedsTheFastRecovery(t *testing.T) {
	s := newScene(t, 4)
	s.c.noFastRecovery = true
	hp := s.happy(4)
	for v := 1; v <= 3; v++ {
		s.propose(hp.props[v-1])
	}
	s.deliver(3, msgQC, hp.qcs[3])
	assert.Equal(t, uint64(3), s.view(), "a QC which is sent is ignored without the fast recovery")
	s.deliver(0, msgQC, hp.qcs[3])
	s.deliver(2, msgVote, s.voteMsg(2, 3, hp.blocks[3].Hash()))
	assert.Empty(t, s.qcMessages())
}

// The leader of the view 3 sends its QC to the one of the view 4, which is this validator: it goes to the view 4 and proposes.
func TestQCFromTheLeaderMovesTheViewAndTheNextLeaderProposes(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s := newSceneOf(t, 4, bls)
		hp := s.happy(3)
		for v := 1; v <= 3; v++ {
			s.propose(hp.props[v-1])
		}
		assert.Equal(t, uint64(3), s.view())
		s.deliver(3, msgQC, hp.qcs[3])
		assert.Equal(t, uint64(4), s.view())
		need := s.c.Snapshot().Need
		require.NotNil(t, need, "the leader of the view after the QC has a block to make")
		assert.Equal(t, uint64(3), need.QC.View)
		assert.Equal(t, uint64(3), s.c.Snapshot().HighQC.View)
	})
}

func TestQCWhichDoesNotHoldIsRefused(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s := newSceneOf(t, 4, bls)
		hp := s.happy(3)
		for v := 1; v <= 3; v++ {
			s.propose(hp.props[v-1])
		}
		two := s.qc(hp.blocks[3], 3, 0, 1) // two signers of four
		assert.Error(t, s.try(3, msgQC, two))
		assert.Equal(t, uint64(3), s.view())
		assert.Equal(t, uint64(2), s.c.Snapshot().HighQC.View)
	})
}

// A QC which this validator has nothing to do with is not checked: it is not the leader of the view of the QC, nor the one of the next, and it
// is not sent by the leader of the view.
func TestQCOfAStrangerIsNotChecked(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(2)
	// the view 1 is led by validator 1 and the view 2 by validator 2: validator 3 sends the QC of the view 1 and this validator (in the view 1)
	// has no part in it
	require.Equal(t, uint64(1), s.view())
	assert.NoError(t, s.try(3, msgQC, hp.qcs[1]))
	assert.Equal(t, uint64(1), s.view(), "not looked at, so not taken")
	assert.Empty(t, s.c.qcChecks)
	// the same QC from its leader is checked and taken
	assert.NoError(t, s.try(1, msgQC, hp.qcs[1]))
	assert.Equal(t, uint64(2), s.view())
}

func TestQCOfAnotherViewFarOffIsNotChecked(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(3)
	// the leader of the view sends it: the sender is right, the view is not
	farView := s.c.view + maxAhead + 1
	leader := int(farView % 4)
	far := &types.MonadQC{View: farView, BlockHash: hp.blocks[3].Hash()}
	assert.NoError(t, s.try(leader, msgQC, far))
	assert.Empty(t, s.c.qcChecks, "no verification was paid for")
}

// A validator pays for six QCs in a view of this one, and no more.
func TestQCBudgetOfASender(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(3)
	for v := 1; v <= 3; v++ {
		s.propose(hp.props[v-1])
	}
	// the QCs of the view 3, of which validator 3 is the leader, with signatures which are not
	errs := 0
	for i := 0; i < 10; i++ {
		bad := &types.MonadQC{View: 3, BlockHash: common.BytesToHash([]byte{byte(i + 1)}), Sigs: hp.qcs[3].Sigs}
		if err := s.try(3, msgQC, bad); err != nil {
			errs++
		}
	}
	assert.Equal(t, qcBudget, errs, "the first of them are checked and refused, the rest are not looked at")
	for _, n := range s.c.qcChecks {
		assert.LessOrEqual(t, n, qcBudget)
	}
	assert.Equal(t, uint64(3), s.view())
	// a validator which was refused does not use up the budget of another
	assert.NoError(t, s.try(0, msgQC, hp.qcs[3]))
}

// A QC with a field of the other form (here empty BLS fields on a chain with signatures) is refused with its certificate, and the encoding of a
// QC has no second form which decodes to the same QC: what is decoded is encoded to the bytes it came in (the relay keys what it passed on by
// the bytes).
func TestQCOfTheOtherFormIsRefused(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(3)
	for v := 1; v <= 3; v++ {
		s.propose(hp.props[v-1])
	}
	qc := *hp.qcs[3]
	qc.Agg, qc.Signers = []byte{}, []byte{}
	assert.Error(t, s.try(3, msgQC, &qc))
	assert.Equal(t, uint64(3), s.view())
	data, err := rlp.EncodeToBytes(hp.qcs[3])
	require.NoError(t, err)
	var back types.MonadQC
	require.NoError(t, rlp.DecodeBytes(data, &back))
	again, err := rlp.EncodeToBytes(&back)
	require.NoError(t, err)
	assert.Equal(t, data, again)
}

// 2f+1 timeouts of one tip are a QC of the view of the timeouts, and it comes before the TC. The second timeout makes this validator time out
// (f+1 of them), and its own timeout is the third.
func TestQCOfTipVotesComesBeforeTheTC(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s := newSceneOf(t, 4, bls)
		hp := s.happy(1)
		s.propose(hp.props[0])
		require.Equal(t, uint64(1), s.view())
		tip := s.tip(hp.props[0])
		s.deliver(1, msgTimeout, s.timeout(1, 1, tip, nil, s.genesisQC(), nil))
		assert.Equal(t, uint64(1), s.view())
		s.deliver(2, msgTimeout, s.timeout(2, 1, tip, nil, s.genesisQC(), nil))
		assert.Equal(t, uint64(2), s.view())
		high := s.c.Snapshot().HighQC
		assert.Equal(t, uint64(1), high.View, "the QC of the tip votes is the high QC")
		assert.Equal(t, hp.blocks[1].Hash(), high.BlockHash)
		assert.NoError(t, s.mc.VerifyQC(high), "and it holds for every other validator")
		assert.Nil(t, s.lastTC(), "no TC was made of the timeouts")
	})
}

func TestTCOfTimeoutsWithoutTheFastRecovery(t *testing.T) {
	s := newScene(t, 4)
	s.c.noFastRecovery = true
	hp := s.happy(1)
	s.propose(hp.props[0])
	tip := s.tip(hp.props[0])
	s.deliver(1, msgTimeout, s.timeout(1, 1, tip, nil, s.genesisQC(), nil))
	s.deliver(2, msgTimeout, s.timeout(2, 1, tip, nil, s.genesisQC(), nil))
	assert.Equal(t, uint64(2), s.view())
	assert.Equal(t, uint64(0), s.c.Snapshot().HighQC.View, "a TC, and no QC")
	require.NotNil(t, s.lastTC())
	assert.Equal(t, uint64(1), s.lastTC().View)
}

// Tips of two blocks of the view are not a quorum for either: the TC is made, as before.
func TestTipVotesOfTwoBlocksMakeATCAndNoQC(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(1)
	s.propose(hp.props[0])
	alt := s.block(s.h.genesis, 1, s.genesisQC())
	altHeader := alt.Header()
	altHeader.Time++
	extra, err := types.ExtractMonadExtra(altHeader)
	require.NoError(t, err)
	extra.Seal = nil
	require.NoError(t, types.SetMonadExtra(altHeader, extra))
	hash, err := types.MonadSealHash(altHeader)
	require.NoError(t, err)
	extra.Seal, err = crypto.Sign(hash.Bytes(), s.key(1))
	require.NoError(t, err)
	require.NoError(t, types.SetMonadExtra(altHeader, extra))
	alt = alt.WithSeal(altHeader)
	require.NotEqual(t, alt.Hash(), hp.blocks[1].Hash())
	tipA := s.tip(hp.props[0]) // the tip of this validator too: it times out with it when f+1 others have
	tipB := s.tip(s.proposal(alt, 1, nil, nil))
	s.deliver(1, msgTimeout, s.timeout(1, 1, tipA, nil, s.genesisQC(), nil))
	s.deliver(2, msgTimeout, s.timeout(2, 1, tipB, nil, s.genesisQC(), nil))
	assert.Equal(t, uint64(0), s.c.Snapshot().HighQC.View, "two tip votes for one block and one for the other are no QC")
	assert.Equal(t, uint64(2), s.view(), "the timeouts make the TC")
	require.NotNil(t, s.lastTC())
}

// A tip vote which is not the validator's is refused with its timeout and is not counted.
func TestTipVoteOfAnotherValidatorIsNotCounted(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(1)
	s.propose(hp.props[0])
	tip := s.tip(hp.props[0])
	m1 := s.timeout(1, 1, tip, nil, s.genesisQC(), nil)
	m3 := s.timeout(3, 1, tip, nil, s.genesisQC(), nil)
	m3.TipVote = m1.TipVote // the vote of validator 1 in the timeout of validator 3
	s.deliver(1, msgTimeout, m1)
	assert.Error(t, s.try(3, msgTimeout, m3))
	assert.Equal(t, uint64(1), s.view())
	assert.Equal(t, uint64(0), s.c.Snapshot().HighQC.View)
}

// timeoutViews runs a network of n validators of which the first is silent (the leader of every n-th view) until the others have blocks, and
// returns the views in which anybody timed out and the highest view of the chain.
func timeoutViews(t *testing.T, n int, off bool, blocks uint64) (views map[uint64]bool, top uint64) {
	h := newNetwork(t, n)
	for _, f := range h.hosts {
		f.b.noFastRecovery = off // before the core starts
	}
	var mu sync.Mutex
	views = map[uint64]bool{}
	h.drop = func(from, to int, payload []byte) bool {
		var env envelope
		if rlp.DecodeBytes(payload, &env) != nil || env.Code != msgTimeout {
			return false
		}
		var m timeoutMsg
		if rlp.DecodeBytes(env.Data, &m) == nil {
			mu.Lock()
			views[m.View] = true
			mu.Unlock()
		}
		return false
	}
	h.isolate(0, true)
	h.startAll(t)
	alive := all(n)[1:]
	waitFor(t, "blocks", 120*time.Second, func() bool { return h.minHead(alive...) >= blocks })
	for _, i := range alive {
		if v := h.hosts[i].b.core.Snapshot().View; v > top {
			top = v
		}
	}
	mu.Lock()
	defer mu.Unlock()
	out := map[uint64]bool{}
	for v := range views {
		out[v] = true
	}
	return out, top
}

// The cost of a silent leader (Theorem 0.A.6 of the paper): with the backup QC the view of the silent leader costs one timeout, and without it
// the view before costs one too, since its votes go to the silent leader and no QC of it is made: two.
func TestSilentLeaderCostsOneTimeoutWithTheBackupQC(t *testing.T) {
	n := 5
	silent := func(top uint64) int {
		c := 0
		for v := uint64(1); v < top; v++ {
			if int(v%uint64(n)) == 0 {
				c++
			}
		}
		return c
	}
	var on, off map[uint64]bool
	var topOn, topOff uint64
	t.Run("with", func(t *testing.T) { on, topOn = timeoutViews(t, n, false, 30) })
	t.Run("without", func(t *testing.T) { off, topOff = timeoutViews(t, n, true, 30) })
	t.Logf("with: %d views timed out, %d silent leaders (top view %d); without: %d, %d (top view %d)", len(on), silent(topOn), topOn, len(off), silent(topOff), topOff)
	assert.LessOrEqual(t, len(on), silent(topOn)+2, "one timeout for each silent leader")
	assert.GreaterOrEqual(t, len(off), 2*silent(topOff)-2, "two timeouts for each silent leader")
}

// quorumHead is the head which a quorum of the validators has reached.
func (h *hub) quorumHead() uint64 {
	var heads []uint64
	for _, f := range h.hosts {
		heads = append(heads, f.headBlock().NumberU64())
	}
	sort.Slice(heads, func(i, j int) bool { return heads[i] > heads[j] })
	return heads[types.JolteonQuorum(len(heads))-1]
}

// A network which loses messages (a seeded share of them, each one on its own): the backup QC is sent to a validator which may not get it, the
// QC of the tip votes may be one which some validators never made, and the same QC arrives by the votes, the backup QC and the tip votes in
// any order. The chains never differ, no validator is accused (the cleanup of the network looks), and a quorum of the validators goes on. A
// validator which lost the blocks of a few proposals stays behind here, since the test network has no downloader (lagCap): so it is a quorum
// which has to reach the blocks, and the chains of all are compared up to the shortest.
func TestLossyNetwork(t *testing.T) {
	for _, c := range []struct {
		n     int
		loss  int // in a hundred
		seeds int64
	}{{4, 10, 2}, {7, 10, 1}, {4, 25, 1}} {
		c := c
		for seed := int64(1); seed <= c.seeds; seed++ {
			seed := seed
			t.Run(fmt.Sprintf("n%d-loss%d-seed%d", c.n, c.loss, seed), func(t *testing.T) {
				h := newNetwork(t, c.n)
				for _, f := range h.hosts {
					f.b.noFastRecovery = os.Getenv("MONADBFT_TEST_OFF") != "" // before the core starts (to compare: the same network without the fast recovery)
				}
				rng := rand.New(rand.NewSource(seed))
				var mu sync.Mutex
				qcs := 0
				h.drop = func(from, to int, payload []byte) bool {
					var env envelope
					mu.Lock()
					defer mu.Unlock()
					if rlp.DecodeBytes(payload, &env) == nil && env.Code == msgQC {
						qcs++
					}
					return rng.Intn(100) < c.loss
				}
				h.startAll(t)
				waitFor(t, "15 blocks on a quorum", 90*time.Second, func() bool { return h.quorumHead() >= 15 })
				h.sameChains(t, all(c.n), 3)
				mu.Lock()
				t.Logf("%d QCs sent, quorum head %d", qcs, h.quorumHead())
				if os.Getenv("MONADBFT_TEST_OFF") == "" {
					assert.NotZero(t, qcs, "the backup QCs were sent")
				}
				mu.Unlock()
			})
		}
	}
}

// A tail fork attempt: the leader of the view after a QC makes its block on the QC before (dropping the block of the view of the QC) and sends
// it with no TC. The others refuse it and do not vote: it is not after the QC of the view before, and it has no TC. Nothing is kept as
// evidence: a proposal with no TC and no NEC may have been stripped of them.
func TestProposalOnTheGrandparentIsRefused(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s := newSceneOf(t, 4, bls)
		s.h.evidenceOK = false
		hp := s.happy(4)
		for v := 1; v <= 3; v++ {
			s.propose(hp.props[v-1])
		}
		s.deliver(3, msgQC, hp.qcs[3]) // the view 4
		s.rec.take(msgVote)
		// view 4 is this validator's; the proposal of the view 5 is the one of validator 1, made on the QC of the view 3 instead of the one of the view 4
		b4 := hp.blocks[4]
		require.NoError(t, s.rec.StoreBlock(b4))
		s.deliver(1, msgQC, s.qc(b4, 4, s.quorum()...))
		require.Equal(t, uint64(5), s.view())
		fork := s.block(hp.blocks[3], 5, hp.qcs[3])
		assert.Error(t, s.try(1, msgProposal, s.proposal(fork, 5, nil, nil)))
		assert.Empty(t, s.votes(), "no vote for the block which drops the tail")
		assert.Equal(t, uint64(5), s.view())
		// the proposal on the QC of the view 4 is voted for
		good := s.block(b4, 5, s.qc(b4, 4, s.quorum()...))
		s.propose(s.proposal(good, 5, nil, nil))
		assert.NotEmpty(t, s.votes())
		assert.Empty(t, s.h.stores[0].All(), "nothing is kept against the leader")
	})
}

// The QC of the view 3 comes before the proposal of the view 3: this validator is in the view 4 and takes the block of the proposal, which the
// hash of the QC says is the right one, and asks nobody for it.
func TestProposalAfterItsQCGivesTheBlock(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s := newSceneOf(t, 4, bls)
		hp := s.happy(3)
		for v := 1; v <= 2; v++ {
			s.propose(hp.props[v-1])
		}
		s.votes()
		s.deliver(3, msgQC, hp.qcs[3]) // before the proposal of the view 3
		require.Equal(t, uint64(4), s.view())
		assert.Nil(t, s.rec.GetBlock(hp.blocks[3].Hash()), "the block of the QC is not here yet")
		assert.NotEmpty(t, s.rec.take(msgGetBlock), "it is asked for")
		s.propose(hp.props[2])
		assert.NotNil(t, s.rec.GetBlock(hp.blocks[3].Hash()), "the proposal brought it")
		assert.Empty(t, s.votes(), "the view is over: no vote")
	})
}

// A QC which the leader and a forwarder both send is checked once.
func TestQCFromTwoSendersIsCheckedOnce(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(3)
	for v := 1; v <= 3; v++ {
		s.propose(hp.props[v-1])
	}
	s.c.mu.Lock()
	before := s.c.qcChecks[checkKey{view: s.c.view, from: s.h.addrs[3]}]
	s.c.mu.Unlock()
	require.Zero(t, before)
	s.deliver(3, msgQC, hp.qcs[3])
	s.deliver(2, msgQC, hp.qcs[3])
	s.deliver(1, msgQC, hp.qcs[3])
	assert.Equal(t, uint64(4), s.view())
	s.c.mu.Lock()
	total := 0
	for _, n := range s.c.qcChecks {
		total += n
	}
	s.c.mu.Unlock()
	assert.LessOrEqual(t, total, 1, "the others are the same QC")
}

// A relay: a vote goes to the leader of its view too (the backup QC), a QC which was checked is passed on once, as the QC and not the bytes which
// came, and it is taken from a validator which is not its leader.
func TestRelayPassesABackupQCOn(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s := newRelaySceneOf(t, 4, true, bls, 1, 2, 3)
		hp := s.happy(3)
		for v := 1; v <= 3; v++ {
			s.propose(hp.props[v-1])
		}
		s.rec.passedOn(msgQC)
		// the QC of the view 3 (leader: validator 3) comes through validator 2
		require.NoError(t, s.c.HandleMessage(s.h.addrs[2], s.envelope(msgQC, hp.qcs[3])))
		assert.Equal(t, uint64(4), s.view(), "a QC proves itself: it does not matter who delivered it")
		f := s.rec.passedOn(msgQC)
		require.Len(t, f, 1, "passed on")
		assert.Equal(t, []common.Address{s.h.addrs[2]}, f[0].except)
		require.NoError(t, s.c.HandleMessage(s.h.addrs[1], s.envelope(msgQC, hp.qcs[3])))
		assert.Empty(t, s.rec.passedOn(msgQC), "once")
	})
}

// Without the key a QC is not passed on and not taken from a validator which is not its leader nor involved.
func TestQCIsLeftAloneWithoutTheRelay(t *testing.T) {
	s := newRelayScene(t, 4, false, 1, 2, 3)
	hp := s.happy(2)
	s.propose(hp.props[0])
	require.NoError(t, s.c.HandleMessage(s.h.addrs[3], s.envelope(msgQC, hp.qcs[1])))
	assert.Empty(t, s.rec.passedOn(msgQC))
	assert.Equal(t, uint64(1), s.view())
}

// A QC which was made by the votes is sent to the leader of the next view when this validator leads the view, and not twice.
func TestBackupQCIsBroadcastOnce(t *testing.T) {
	s := newScene(t, 4)
	hp := s.toView4()
	b4 := hp.blocks[4]
	require.NoError(t, s.rec.StoreBlock(b4))
	for i := 1; i <= 3; i++ {
		s.deliver(i, msgVote, s.voteMsg(i, 4, b4.Hash()))
	}
	assert.Len(t, s.qcMessages(), 1)
	// the same votes again, and the QC again from the forwarders: nothing more goes out
	for i := 1; i <= 3; i++ {
		s.deliver(i, msgVote, s.voteMsg(i, 4, b4.Hash()))
		s.deliver(i, msgQC, s.qc(b4, 4, s.quorum()...))
	}
	assert.Empty(t, s.qcMessages())
}

// Votes and tip votes are not added together: two votes and one tip vote for a block are not a quorum of three.
func TestVotesAndTipVotesAreNotPooled(t *testing.T) {
	s := newScene(t, 4)
	hp := s.toView4()
	b4 := hp.blocks[4]
	require.NoError(t, s.rec.StoreBlock(b4))
	s.deliver(1, msgVote, s.voteMsg(1, 4, b4.Hash()))
	s.deliver(2, msgVote, s.voteMsg(2, 4, b4.Hash()))
	// validator 3 timed out in the view 4 with the block of the view 4 as its tip
	tip := &types.MonadTip{Header: b4.Header(), View: 4, Sig: s.proposal(b4, 4, nil, nil).Sig}
	s.deliver(3, msgTimeout, s.timeout(3, 4, tip, nil, hp.qcs[3], nil))
	assert.Equal(t, uint64(4), s.view())
	assert.Equal(t, uint64(3), s.c.Snapshot().HighQC.View, "two votes and a tip vote make no QC")
	s.c.mu.Lock()
	// the own vote of this validator for the view 3 comes by a goroutine, so the table may hold it: the votes of the view 4 are looked at
	voted := len(s.c.votes[types.MonadProposalID(b4.Hash(), 4)])
	tipped := len(s.c.tipVotes)
	s.c.mu.Unlock()
	assert.Equal(t, 2, voted)
	assert.LessOrEqual(t, tipped, 1)
}

// A QC which the leader of its view sends is passed to the leader of the next view, unless that one has proposed already.
func TestBackupQCGoesToTheNextLeaderUnlessItProposed(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(4)
	for v := 1; v <= 2; v++ {
		s.propose(hp.props[v-1])
	}
	// the view 3 is led by validator 3, the view 4 by this validator; the QC of the view 2 (led by validator 2) comes from its leader
	s.rec.take(msgQC)
	s.deliver(2, msgQC, hp.qcs[2])
	sent := s.rec.take(msgQC)
	require.Len(t, sent, 1, "to the leader of the view 3")
	assert.Equal(t, s.h.addrs[3], sent[0].to)

	s2 := newScene(t, 4)
	hp2 := s2.happy(4)
	s2.propose(hp2.props[0])
	s2.propose(hp2.props[1])
	s2.propose(hp2.props[2]) // the proposal of the view 3 is here before the QC of the view 2 from its leader is
	s2.rec.take(msgQC)
	s2.deliver(2, msgQC, hp2.qcs[2])
	assert.Empty(t, s2.rec.take(msgQC), "the leader of the next view has proposed: the QC is not sent to it")
}

// The next leader gets the same QC by the votes and by the backup QC: the second does not make another need (the worker would be told again).
func TestSameQCIsOneNeed(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(3)
	for v := 1; v <= 3; v++ {
		s.propose(hp.props[v-1])
	}
	s.deliver(3, msgQC, hp.qcs[3])
	need := s.c.Snapshot().Need
	require.NotNil(t, need)
	changed := s.c.Changed()
	s.deliver(2, msgQC, hp.qcs[3])
	for i := 1; i <= 3; i++ {
		s.deliver(i, msgVote, s.voteMsg(i, 3, hp.blocks[3].Hash()))
	}
	select {
	case <-changed:
		t.Fatal("the QC again changed the need")
	default:
	}
	assert.Equal(t, need.QC.BlockHash, s.c.Snapshot().Need.QC.BlockHash)
}

// The tip votes count for the window of the tip block (with validators which change by votes): a timeout of a validator which is in the head
// window and not in the window of the block is checked but its tip vote is not counted, so the QC holds for every validator.
func TestTipVoteOfAValidatorOutsideTheBlocksWindow(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		// the head window has five validators, the window of the block of the view 1 four of them
		s, stub := newWinScene(t, 5, bls, func(s *scene) *Win { return winOf(t, s, newList) })
		hp := s.happy(1)
		stub.setOf(hp.blocks[1].Hash(), winOf(t, s, oldList))
		stub.setAfter(hp.blocks[1].Hash(), 1, winOf(t, s, oldList))
		s.propose(hp.props[0])
		tip := s.tip(hp.props[0])
		// validator 4 is not in the window of the block: its tip vote is the one which would make a QC with an outsider in it
		s.deliver(4, msgTimeout, s.timeout(4, 1, tip, nil, s.genesisQC(), nil))
		s.deliver(1, msgTimeout, s.timeout(1, 1, tip, nil, s.genesisQC(), nil)) // with it validator 0 times out: 0, 1 and 4 are three tips
		assert.Zero(t, s.c.Snapshot().HighQC.View, "two of the window and one outside: not a QC")
		s.deliver(2, msgTimeout, s.timeout(2, 1, tip, nil, s.genesisQC(), nil))
		qc := s.c.Snapshot().HighQC
		require.Equal(t, uint64(1), qc.View, "the tip votes of 0, 1 and 2 are a QC")
		assert.NoError(t, s.c.chain.VerifyQC(qc), "which holds by the window of the block, without the outsider")
		if !bls {
			assert.Len(t, qc.Sigs, 3)
		}
	})
}

// A QC of tip votes for a block of a branch which the final block is not on is not taken (the view does not move): the timeouts still make the
// TC, as they would without it.
func TestTipVotesOfACutBranchStillMakeATC(t *testing.T) {
	s, stub := newWinScene(t, 4, false, func(s *scene) *Win { return winOf(t, s, oldList) })
	hp := s.happy(1)
	s.propose(hp.props[0])
	stub.mu.Lock()
	stub.cut[hp.blocks[1].Hash()] = true
	stub.mu.Unlock()
	tip := s.tip(hp.props[0])
	s.deliver(1, msgTimeout, s.timeout(1, 1, tip, nil, s.genesisQC(), nil))
	s.deliver(2, msgTimeout, s.timeout(2, 1, tip, nil, s.genesisQC(), nil))
	assert.Zero(t, s.c.Snapshot().HighQC.View, "the QC of a cut branch is not the high QC")
	assert.Equal(t, uint64(2), s.view(), "the TC was made")
	require.NotNil(t, s.lastTC())
}

func (s *scene) lastTC() *types.MonadTC {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	return s.c.lastTC
}

// The tip votes are checked with the timeouts under the window of the head, and the QC they make is judged under the window of its block: a
// validator whose BLS key differs between the two (voted out and in again with another key) makes an aggregate which does not hold, and that is
// no QC (it would be persisted and sent, and the peers would refuse it).
func TestTipVotesUnderAnotherKeyAreNoQC(t *testing.T) {
	s, stub := newWinScene(t, 4, true, func(s *scene) *Win { return winOf(t, s, oldList) })
	hp := s.happy(1)
	keys := map[common.Address][]byte{}
	for a, k := range s.h.cfg.BLSKeys {
		keys[a] = k.Key
	}
	keys[s.h.addrs[1]] = keys[s.h.addrs[2]] // the key of validator 1 in the older window is another one
	var ls [][]common.Address
	ls = append(ls, s.h.addrs)
	certs, err := monadcert.NewWindow(ls, func(a common.Address) []byte { return keys[a] }, s.h.genesis.Hash(), testChainConfig.ChainID, s.h.addrs[0], s.h.secrets[0])
	require.NoError(t, err)
	other := &Win{Chain: types.MonadChain{Validators: s.h.addrs, Genesis: s.h.genesis.Hash(), Certs: certs}, Certs: certs}
	stub.setOf(hp.blocks[1].Hash(), other)
	stub.setAfter(hp.blocks[1].Hash(), 1, other)
	s.propose(hp.props[0])
	tip := s.tip(hp.props[0])
	for _, i := range []int{1, 2} {
		s.deliver(i, msgTimeout, s.timeout(i, 1, tip, nil, s.genesisQC(), nil))
	}
	assert.Zero(t, s.c.Snapshot().HighQC.View, "the aggregate does not hold under the window of the block")
}

// The genesis QC (view 0) is nobody's to send: it is not looked at, whoever sends it.
func TestGenesisQCIsNotChecked(t *testing.T) {
	s := newScene(t, 4)
	require.Equal(t, uint64(1), s.view())
	for from := 0; from < 4; from++ {
		_ = s.try(from, msgQC, s.genesisQC())
	}
	assert.Empty(t, s.c.qcChecks)
	assert.Empty(t, s.c.qcSent)
	assert.Equal(t, uint64(1), s.view())
}

// A QC with more signatures than any window can need is left alone before it is hashed or fetched, and its sender is not dropped.
func TestOversizedQCIsLeftAlone(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(2)
	qc := *hp.qcs[1]
	for len(qc.Sigs) < 4*4+17 {
		qc.Sigs = append(qc.Sigs, qc.Sigs[0])
	}
	assert.NoError(t, s.try(1, msgQC, &qc))
	assert.Empty(t, s.c.qcChecks)
	assert.Equal(t, uint64(1), s.view())
	assert.NoError(t, s.try(1, msgQC, hp.qcs[1]))
	assert.Equal(t, uint64(2), s.view(), "the QC of its size is taken")
}
