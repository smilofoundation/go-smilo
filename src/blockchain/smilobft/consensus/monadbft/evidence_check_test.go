package monadbft

import (
	"errors"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/jevid"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// The checks of an entry of a bad proposal which a third party makes of the Bind and of what is bound.
func TestCheckEvidenceBadProposalBind(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, store := newEvScene(t, 4, bls)
		hp := s.happy(1)
		s.propose(hp.props[0])
		bad := s.proposal(s.block(hp.blocks[1], 2, hp.qcs[1]), 2, s.badTC(2, hp.qcs[1]), nil)
		_ = s.try(2, msgProposal, bad)
		all := s.kept(store)
		require.Len(t, all, 1)
		e := all[0]
		r := s.c.resolver()
		clone := func() *jevid.Evidence {
			c := *e
			c.Validators = append([]common.Address{}, e.Validators...)
			for i := range c.Sigs {
				c.Sigs[i] = append([]byte{}, e.Sigs[i]...)
				c.QCs[i] = append([]byte{}, e.QCs[i]...)
			}
			return &c
		}
		th, nh := types.MonadAttachmentHashes(bad.TC, nil)
		id := types.MonadProposalID(bad.Block.Hash(), 2)
		bind := func(k int, id, th, nh common.Hash) []byte {
			sig, err := crypto.Sign(types.MonadBindHash(id, th, nh).Bytes(), s.key(k))
			require.NoError(t, err)
			return sig
		}
		c := clone()
		c.Sigs[1] = bind(2, id, th, nh)
		assert.NoError(t, CheckEvidence(c, r), "the control: the leader's own Bind")
		c = clone()
		c.Sigs[1] = bind(3, id, th, nh)
		assert.Error(t, CheckEvidence(c, r), "a Bind of another validator")
		c = clone()
		c.Sigs[1] = bind(2, id, nh, th)
		assert.Error(t, CheckEvidence(c, r), "a Bind of other hashes")
		c = clone()
		c.Sigs[1] = nil
		assert.Error(t, CheckEvidence(c, r), "a TC and no Bind")
		c = clone()
		c.QCs[0] = nil
		assert.Error(t, CheckEvidence(c, r), "the Bind of a TC, and no TC")
		c = clone()
		c.QCs[0] = append(c.QCs[0], 0)
		assert.Error(t, CheckEvidence(c, r), "a TC with a byte more")

		// no TC and no NEC: nothing to bind, and a Bind is not allowed
		b2 := s.block(hp.blocks[1], 2, s.qc(hp.blocks[1], 2, 0, 1, 2)) // the QC of view 2 in view 2: broken without any attachment
		p := s.proposal(b2, 2, nil, nil)
		enc, err := rlp.EncodeToBytes(p.Block.Header())
		require.NoError(t, err)
		plain := &jevid.Evidence{Kind: jevid.KindBadProposal, Round: 2, Validators: []common.Address{s.h.addrs[2]},
			Hashes: [2]common.Hash{p.Block.Hash(), {}}, Headers: [2]hexutil.Bytes{enc, nil}, Sigs: [2]hexutil.Bytes{p.Sig, nil}}
		assert.NoError(t, CheckEvidence(plain, r), "the control: a proposal broken by its QC, no attachments")
		plain.Sigs[1] = bind(2, id, common.Hash{}, common.Hash{})
		assert.Error(t, CheckEvidence(plain, r), "a Bind where there is nothing bound")
	})
}

// A certificate entry has to name the blocks of its QCs and exactly the validators in both.
func TestCheckEvidenceCertificateFields(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, store := newEvScene(t, 4, bls)
		b1 := s.block(s.h.genesis, 1, s.genesisQC())
		b1x := s.reblock(b1, b1.Time()+1)
		qc1, qc2 := s.qc(b1, 1, 0, 1, 2), s.qc(b1x, 1, 1, 2, 3)
		s.c.mu.Lock()
		require.NoError(t, s.c.verifyQC(qc1))
		require.NoError(t, s.c.verifyQC(qc2))
		s.c.processQCLocked(qc1, s.h.addrs[1])
		s.c.processQCLocked(qc2, s.h.addrs[1])
		s.c.mu.Unlock()
		all := s.kept(store)
		require.Len(t, all, 1)
		e, r := all[0], s.c.resolver()
		require.Len(t, e.Validators, 2)
		clone := func() *jevid.Evidence {
			c := *e
			c.Validators = append([]common.Address{}, e.Validators...)
			return &c
		}
		c := clone()
		c.Hashes[0] = common.Hash{9}
		assert.Error(t, CheckEvidence(c, r), "a hash which is not the block of the QC")
		c = clone()
		c.Validators = c.Validators[:1]
		assert.Error(t, CheckEvidence(c, r), "one of the two validators in both")
		c = clone()
		c.Validators = append(c.Validators, s.h.addrs[0])
		assert.Error(t, CheckEvidence(c, r), "one validator more")
		c = clone()
		c.Validators[0], c.Validators[1] = c.Validators[1], c.Validators[0]
		assert.Error(t, CheckEvidence(c, r), "not in the order of the entry")
		c = clone()
		c.Round = 2
		assert.Error(t, CheckEvidence(c, r), "another view")
	})
}

// What the hooks keep is bounded: views out of the window are not tabled, and the tables are reset at their size limit.
func TestEvidenceTablesAreBounded(t *testing.T) {
	s, _ := newEvScene(t, 4, false)
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	v := s.c.view
	h := common.Hash{1}
	s.c.noteVoteLocked(s.h.addrs[1], v+maxAhead+1, h, []byte{1})
	s.c.noteVoteLocked(s.h.addrs[1], 0, h, []byte{1})
	assert.Empty(t, s.c.ballots, "a vote of a view too far ahead, or of view 0")
	s.c.noteVoteLocked(s.h.addrs[1], v+1, h, []byte{1})
	assert.Len(t, s.c.ballots, 1)
	hdr := s.h.genesis.Header()
	s.c.noteTipLocked(&types.MonadTip{Header: hdr, View: v + maxAhead + 1})
	assert.Empty(t, s.c.props)
	for i := 0; i < maxSealed+50; i++ {
		s.c.noteSignedLocked(hdr, uint64(1000+i), []byte{1}, s.h.addrs[i%4])
	}
	assert.LessOrEqual(t, len(s.c.props), maxSealed)
	// views which are long gone are dropped
	s.c.view = v + 100
	s.c.pruneEvidenceLocked(s.c.view)
	assert.Empty(t, s.c.ballots)
	assert.LessOrEqual(t, len(s.c.props), maxSealed)
	for k := range s.c.props {
		assert.GreaterOrEqual(t, k.view+evidenceViews+1, s.c.view)
	}
}

// The proposals of a view which do not hold are checked at most badBudget times, whatever the leader sends.
func TestEvidenceBadProposalBudget(t *testing.T) {
	s, store := newEvScene(t, 4, false)
	hp := s.happy(1)
	s.propose(hp.props[0])
	for i := 0; i < badBudget+6; i++ {
		b := s.reblock(s.block(hp.blocks[1], 2, hp.qcs[1]), 100+uint64(i))
		_ = s.try(2, msgProposal, s.proposal(b, 2, s.badTC(2, hp.qcs[1]), nil))
	}
	s.c.mu.Lock()
	n := s.c.badChecks[checkKey{2, s.h.addrs[2]}]
	s.c.mu.Unlock()
	assert.LessOrEqual(t, n, badBudget, "the checks of the bad proposals of a view are bounded (the store keeps one entry for a leader and a view, so the budget is reached only by proposals which are not kept)")
	assert.NotEmpty(t, store.All())
}

// The second proposal of a view can reach a node as the high tip of a TC or as the tip of a timeout: a tip holds the signature of its
// proposal, and it is compared with the first proposal of its view.
func TestEvidenceTipsAreSources(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		for _, via := range []string{"the high tip of a TC", "the tip of a timeout"} {
			s, store := newEvScene(t, 4, bls)
			hp := s.happy(1)
			s.propose(hp.props[0]) // the first proposal of view 1
			other := s.proposal(s.reblock(hp.blocks[1], hp.blocks[1].Time()+1), 1, nil, nil)
			tip := s.tip(other)
			switch via {
			case "the high tip of a TC":
				tc := s.tcOf(1, map[int][2]uint64{1: {1, 0}, 2: {1, 0}, 3: {1, 0}})
				tc.HighTip = tip
				require.NoError(t, tc.Verify(s.mc))
				s.deliver(2, msgTC, tc)
			default:
				s.deliver(2, msgTimeout, s.timeout(2, 2, tip, nil, hp.qcs[1], nil))
			}
			all := s.kept(store)
			require.Len(t, all, 1, via)
			assert.Equal(t, jevid.KindProposal, all[0].Kind, via)
			assert.Equal(t, []common.Address{s.h.addrs[1]}, all[0].Validators, via)
		}
	})
}

// One validator which sends many votes with junk signatures after the QC of their view uses its own budget of checks (the late votes),
// not the one of the others: two late votes of another validator are still compared.
func TestEvidenceLateVoteBudgetIsPerSender(t *testing.T) {
	s, store := newEvScene(t, 4, false)
	x, y := common.Hash{1}, common.Hash{2}
	for _, i := range []int{1, 2, 3} {
		s.deliver(i, msgVote, s.voteMsg(i, 3, x)) // a quorum: the QC of view 3 is made
	}
	require.GreaterOrEqual(t, s.c.Snapshot().HighQC.View, uint64(3))
	for i := 0; i < altBudget+s.c.n+10; i++ {
		junk := s.voteMsg(3, 3, common.BytesToHash([]byte{byte(i), 7}))
		junk.Sig = append([]byte{}, junk.Sig...)
		junk.Sig[7] ^= 1
		_ = s.try(3, msgVote, junk)
	}
	assert.Empty(t, store.All())
	s.c.mu.Lock()
	assert.Equal(t, altBudget+s.c.n, s.c.lateChecks[checkKey{3, s.h.addrs[3]}], "the late votes of one sender which are checked are bounded")
	assert.Zero(t, s.c.lateChecks[checkKey{3, s.h.addrs[0]}])
	s.c.mu.Unlock()
	s.deliver(0, msgVote, s.voteMsg(0, 3, x))
	s.deliver(0, msgVote, s.voteMsg(0, 3, y))
	assert.Len(t, s.kept(store), 1, "the junk of validator 3 did not use the budget of validator 0")
}

// The same for the proposals which a node looks at: a validator which passes on many (with the relay, any validator can) uses its own.
func TestEvidenceProposalBudgetIsPerSender(t *testing.T) {
	s, store := newEvScene(t, 4, false)
	b1 := s.block(s.h.genesis, 1, s.genesisQC())
	s.c.mu.Lock()
	for i := 0; i < propBudget+10; i++ {
		p := s.proposal(s.reblock(b1, b1.Time()+100+uint64(i)), 1, nil, nil)
		p.Sig = append([]byte{}, p.Sig...)
		p.Sig[5] ^= 1
		e, err := types.ExtractMonadExtra(p.Block.Header())
		require.NoError(t, err)
		s.c.sawProposalLocked(s.h.addrs[3], p, e)
	}
	s.c.mu.Unlock()
	assert.Empty(t, store.All())
	s.propose(s.proposal(b1, 1, nil, nil))
	s.propose(s.proposal(s.reblock(b1, b1.Time()+1), 1, nil, nil))
	assert.Len(t, s.kept(store), 1, "the junk which validator 3 passed on did not use the budget of the leader")
}

// The leader of the view is the only validator whose two proposal ids are a proof: two ids signed by another validator are not.
func TestCheckEvidenceProposalsOfAValidatorWhichIsNotTheLeader(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, _ := newEvScene(t, 4, bls)
		b1 := s.block(s.h.genesis, 1, s.genesisQC())
		b1x := s.reblock(b1, b1.Time()+1)
		mk := func(who int) *jevid.Evidence {
			var e jevid.Evidence
			e.Kind, e.Round, e.Validators = jevid.KindProposal, 1, []common.Address{s.h.addrs[who]}
			for i, b := range []*types.Block{b1, b1x} {
				enc, err := rlp.EncodeToBytes(b.Header())
				require.NoError(t, err)
				sig, err := crypto.Sign(types.MonadProposalID(b.Hash(), 1).Bytes(), s.key(who))
				require.NoError(t, err)
				e.Hashes[i], e.Headers[i], e.Sigs[i] = b.Hash(), enc, sig
			}
			return &e
		}
		assert.NoError(t, CheckEvidence(mk(1), s.c.resolver()), "the leader of view 1")
		assert.Error(t, CheckEvidence(mk(2), s.c.resolver()), "validator 2 does not lead view 1")
	})
}

// Junk with a signature which is not the leader's takes no place in the table of first proposals (it could fill it and make the node
// forget the real ones), and the checks of the signatures of one sender are bounded, for each sender alone.
func TestEvidenceJunkTakesNoPlaceAndIsCountedPerSender(t *testing.T) {
	s, _ := newEvScene(t, 4, false)
	b1 := s.block(s.h.genesis, 1, s.genesisQC())
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	for i := 0; i < propBudget+10; i++ {
		p := s.proposal(s.reblock(b1, b1.Time()+100+uint64(i)), 1, nil, nil)
		p.Sig = append([]byte{}, p.Sig...)
		p.Sig[5] ^= 1
		e, err := types.ExtractMonadExtra(p.Block.Header())
		require.NoError(t, err)
		s.c.sawProposalLocked(s.h.addrs[3], p, e)
	}
	assert.Empty(t, s.c.props, "junk takes no place")
	assert.Equal(t, propBudget, s.c.propChecks[checkKey{1, s.h.addrs[3]}], "the checks of one sender are bounded")
	assert.Zero(t, s.c.propChecks[checkKey{1, s.h.addrs[2]}], "and are not the budget of another sender")
}

// A proposal with a TC which holds, and a Bind which another validator signed over the right hash, is refused and not voted for.
func TestBindOfAnotherValidatorIsRefused(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s := newSceneOf(t, 4, bls)
		hp := s.happy(1)
		s.propose(hp.props[0])
		s.votes()
		tc := s.tcOf(1, map[int][2]uint64{1: {1, 0}, 2: {1, 0}, 3: {1, 0}})
		tc.HighTip = s.tip(hp.props[0])
		require.NoError(t, tc.Verify(s.mc))
		s.deliver(2, msgTC, tc)
		again := s.proposal(hp.blocks[1], 2, tc, nil)
		th, nh := types.MonadAttachmentHashes(tc, nil)
		var err error
		again.Bind, err = crypto.Sign(types.MonadBindHash(types.MonadProposalID(again.Block.Hash(), 2), th, nh).Bytes(), s.key(3))
		require.NoError(t, err)
		assert.Error(t, s.try(2, msgProposal, again), "a Bind of validator 3 on the proposal of validator 2")
		assert.Empty(t, s.votes())
	})
}

// The tables are pruned as the views go by: after many views they hold the last ones only.
func TestEvidenceTablesStayShortOnALongChain(t *testing.T) {
	s, _ := newEvScene(t, 4, false)
	s.upTo(qcViews + 8)
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	assert.LessOrEqual(t, len(s.c.props), 4*(evidenceViews+2))
	assert.LessOrEqual(t, len(s.c.ballots), evidenceViews+2)
	assert.LessOrEqual(t, len(s.c.qcs), qcViews+2)
	assert.Greater(t, len(s.c.qcs), 0)
}

// Stripped copies of an honest proposal which a validator passes on (with the relay) use the budget of that validator, not the one of the
// leader: a real bad proposal of the leader is still reported afterwards.
func TestEvidenceBadProposalBudgetIsPerSender(t *testing.T) {
	s, store := newEvScene(t, 4, false)
	hp := s.happy(1)
	s.propose(hp.props[0])
	stripped := s.proposal(s.block(hp.blocks[1], 3, hp.qcs[1]), 3, nil, nil)
	s.c.mu.Lock()
	for i := 0; i < 3*badBudget; i++ {
		s.c.sawBadProposalLocked(s.h.addrs[1], stripped, s.h.addrs[3], errors.New("a rule"))
	}
	s.c.mu.Unlock()
	assert.Empty(t, store.All(), "a stripped copy proves nothing")
	_ = s.try(2, msgProposal, s.proposal(s.block(hp.blocks[1], 2, hp.qcs[1]), 2, s.badTC(2, hp.qcs[1]), nil))
	assert.Len(t, s.kept(store), 1, "the leader's bad proposal of the view is reported")
}

// A rule which fails for want of a window the checker does not have is "cannot say": the entry which is a proof once the window of the block
// of its QC is known (a bound TC which does not hold) is no proof before.
func TestCheckEvidenceUnknownWindowIsNoProof(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, stub := newWinScene(t, 4, bls, func(s *scene) *Win { return winOf(t, s, oldList) })
		s.c.cfg.Evidence = newStore()
		stub.strict = true
		hp := s.happy(1)
		w := winOf(t, s, oldList)
		stub.setOf(s.h.genesis.Hash(), w)
		stub.setAfter(hp.blocks[1].Hash(), 1, w) // the leader of the proposal is known: the window of its block is not
		p := s.proposal(s.block(hp.blocks[1], 2, hp.qcs[1]), 2, s.badTC(2, hp.qcs[1]), nil)
		enc, err := rlp.EncodeToBytes(p.Block.Header())
		require.NoError(t, err)
		tcEnc, err := rlp.EncodeToBytes(p.TC)
		require.NoError(t, err)
		e := &jevid.Evidence{Kind: jevid.KindBadProposal, Round: 2, Validators: []common.Address{s.h.addrs[2]},
			Hashes: [2]common.Hash{p.Block.Hash(), {}}, Headers: [2]hexutil.Bytes{enc, nil},
			Sigs: [2]hexutil.Bytes{p.Sig, p.Bind}, QCs: [2]hexutil.Bytes{tcEnc, nil}}
		assert.Error(t, CheckEvidence(e, s.c.resolver()), "the window of the block of the QC is not known here: nothing is proved")
		stub.setOf(hp.blocks[1].Hash(), w)
		assert.NoError(t, CheckEvidence(e, s.c.resolver()), "with the window it is a proof")
	})
}
