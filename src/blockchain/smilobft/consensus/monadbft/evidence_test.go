package monadbft

import (
	"encoding/json"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/jevid"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethdb/memorydb"
)

// ---------------------------------------------------------------------------------------------------------------------
// Evidence: what the core keeps when a validator signs two things where one is allowed (evidence.go).

func newStore() *jevid.Store {
	return jevid.NewStore(memorydb.New(), []byte("test-evidence"), log.New())
}

func newEvScene(t *testing.T, n int, bls bool) (*scene, *jevid.Store) {
	store := newStore()
	s := newSceneOf(t, n, bls)
	s.c.cfg.Evidence = store
	return s, store
}

// kept is what the store has, each entry of which must check against the windows of the core.
func (s *scene) kept(store *jevid.Store) []*jevid.Evidence {
	all := store.All()
	for _, e := range all {
		assert.NoError(s.t, CheckEvidence(e, s.c.resolver()), e.Kind)
	}
	return all
}

// reblock is the block again with another time, sealed again by the leader of its view: a second block of the view.
func (s *scene) reblock(b *types.Block, time uint64) *types.Block {
	h := b.Header()
	e, err := types.ExtractMonadExtra(h)
	require.NoError(s.t, err)
	h.Time = time
	e.Seal = nil
	require.NoError(s.t, types.SetMonadExtra(h, e))
	hash, err := types.MonadSealHash(h)
	require.NoError(s.t, err)
	e.Seal, err = crypto.Sign(hash.Bytes(), s.key(int(e.BlockView%uint64(len(s.h.hosts)))))
	require.NoError(s.t, err)
	require.NoError(s.t, types.SetMonadExtra(h, e))
	return b.WithSeal(h)
}

// upTo makes the core take the blocks of the views 1..n by the happy path and returns them.
func (s *scene) upTo(n int) *happy {
	hp := s.happy(n)
	for i := 0; i < n; i++ {
		s.propose(hp.props[i])
		s.deliver(1, msgProposal, hp.props[i]) // the same again changes nothing
	}
	return hp
}

func TestEvidenceTwoProposalsOfAView(t *testing.T) { forms(t, testTwoProposals) }

func testTwoProposals(t *testing.T, bls bool) {
	s, store := newEvScene(t, 4, bls)
	b1 := s.block(s.h.genesis, 1, s.genesisQC())
	s.propose(s.proposal(b1, 1, nil, nil))
	assert.Empty(t, store.All(), "one proposal is nothing")
	b1x := s.reblock(b1, b1.Time()+1)
	s.propose(s.proposal(b1x, 1, nil, nil))
	all := s.kept(store)
	require.Len(t, all, 1)
	assert.Equal(t, jevid.KindProposal, all[0].Kind)
	assert.Equal(t, uint64(1), all[0].Round)
	assert.Equal(t, []common.Address{s.h.addrs[1]}, all[0].Validators, "the leader of view 1 is validator 1")
	assert.Equal(t, [2]common.Hash{b1.Hash(), b1x.Hash()}, all[0].Hashes)

	// the same pair again, and a third block, are the same evidence
	s.propose(s.proposal(b1x, 1, nil, nil))
	s.propose(s.proposal(s.reblock(b1, b1.Time()+2), 1, nil, nil))
	assert.Len(t, store.All(), 1)

	// it is what the RPC says: it survives its JSON, and checks again
	data, err := json.Marshal(store.All())
	require.NoError(t, err)
	var back []*jevid.Evidence
	require.NoError(t, json.Unmarshal(data, &back))
	require.Len(t, back, 1)
	assert.NoError(t, CheckEvidence(back[0], s.c.resolver()))
}

// The second proposal of a view comes after the QC of the first has moved the view on, or from a validator which is not the leader: the
// signature is the leader's whoever sends it.
func TestEvidenceSecondProposalOfAnOldViewOrFromAnotherSender(t *testing.T) {
	s, store := newEvScene(t, 4, false)
	hp := s.upTo(3)
	require.Equal(t, uint64(3), s.view())
	require.Empty(t, store.All())
	s.deliver(0, msgProposal, s.proposal(s.reblock(hp.blocks[3], hp.blocks[3].Time()+1), 3, nil, nil)) // view 3, from a validator which is not its leader
	assert.Len(t, s.kept(store), 1)
	s.propose(s.proposal(s.reblock(hp.blocks[2], hp.blocks[2].Time()+1), 2, nil, nil)) // view 2, one view old
	assert.Len(t, s.kept(store), 2)
	s.propose(s.proposal(s.reblock(hp.blocks[1], hp.blocks[1].Time()+1), 1, nil, nil)) // view 1: two views old, still compared
	assert.Len(t, store.All(), 3)
	// and 4 views back is no more
	more := s.happy(8)
	for i := 3; i < 8; i++ {
		s.propose(more.props[i])
	}
	before := len(store.All())
	s.propose(s.proposal(s.reblock(hp.blocks[1], hp.blocks[1].Time()+5), 1, nil, nil))
	assert.Len(t, store.All(), before, "a view which is long gone is not looked at")
}

// A proposal which is not signed by the leader of its view does not take the place of the first one, and a block which is proposed again
// in a later view (another proposal id) is no second proposal.
func TestEvidenceSignatureDecidesNotArrival(t *testing.T) {
	s, store := newEvScene(t, 4, false)
	b1 := s.block(s.h.genesis, 1, s.genesisQC())
	junk := s.proposal(b1, 1, nil, nil)
	junk.Sig = append([]byte{}, junk.Sig...)
	junk.Sig[3] ^= 0x01 // not the leader's
	s.deliver(1, msgProposal, junk)
	b1x := s.reblock(b1, b1.Time()+1)
	s.propose(s.proposal(b1x, 1, nil, nil))
	assert.Empty(t, store.All(), "the first proposal which counts is the one with the leader's signature")
	// signed by a validator which is not the leader of the view
	other := s.proposalBy(2, b1, 1, nil, nil)
	s.deliver(2, msgProposal, other)
	assert.Empty(t, store.All(), "a validator which is not the leader signs no proposal of the view, and is not named for it")
	s.propose(s.proposal(b1, 1, nil, nil))
	assert.Len(t, s.kept(store), 1, "the real one now: two of the leader")
}

func TestEvidenceTwoVotesOfAView(t *testing.T) { forms(t, testTwoVotes) }

func testTwoVotes(t *testing.T, bls bool) {
	// validator 0 leads view 4: the votes of view 3 reach it
	s, store := newEvScene(t, 4, bls)
	x, y := common.Hash{1}, common.Hash{2}
	s.deliver(2, msgVote, s.voteMsg(2, 3, x))
	assert.Empty(t, store.All())
	s.deliver(2, msgVote, s.voteMsg(2, 3, x))
	assert.Empty(t, store.All(), "the same vote again")
	s.deliver(2, msgVote, s.voteMsg(2, 3, y))
	all := s.kept(store)
	require.Len(t, all, 1)
	assert.Equal(t, jevid.KindVote, all[0].Kind)
	assert.Equal(t, uint64(3), all[0].Round)
	assert.Equal(t, []common.Address{s.h.addrs[2]}, all[0].Validators)
	assert.Equal(t, [2]common.Hash{x, y}, all[0].Hashes)

	// a vote which is not the validator's is no evidence against it
	forged := s.voteMsg(1, 3, common.Hash{3})
	forged.Signer = s.h.addrs[2]
	_ = s.try(1, msgVote, forged)
	assert.Len(t, store.All(), 1)
}

// The vote of a validator which was not in the quorum comes when the view has its QC already: it is compared too.
func TestEvidenceLateVotes(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, store := newEvScene(t, 4, bls)
		x, y := common.Hash{1}, common.Hash{2}
		for _, i := range []int{1, 2, 3} {
			s.deliver(i, msgVote, s.voteMsg(i, 3, x)) // a quorum: the QC of view 3 is made, the view moves
		}
		require.GreaterOrEqual(t, s.c.Snapshot().HighQC.View, uint64(3))
		require.Empty(t, store.All())
		s.deliver(0, msgVote, s.voteMsg(0, 3, x)) // its own vote, late
		s.deliver(0, msgVote, s.voteMsg(0, 3, y))
		all := s.kept(store)
		require.Len(t, all, 1, "a vote for another block, after the QC")
		assert.Equal(t, []common.Address{s.h.addrs[0]}, all[0].Validators)
	})
}

// The TipVote of a timeout is a vote in the view of the timeout: for another block than the vote the validator gave in that view it
// is the fault; for the block of its tip (which can be of an older view) it is not.
func TestEvidenceTipVoteOfATimeout(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, store := newEvScene(t, 4, bls)
		hp := s.upTo(2)
		tip := s.tip(hp.props[1])
		// validator 2 voted for the block of view 2 in view 2 (the core counts the votes of view 2 as the leader of view 3 if it were: it is
		// not, so the vote is looked at by the timeout alone): a timeout of view 3 with the TipVote of the older tip is a vote in view 3
		s.deliver(2, msgTimeout, s.timeout(2, 3, tip, nil, hp.qcs[2], nil))
		assert.Empty(t, store.All(), "a tip of an older view, voted in the view of the timeout, once")
		again := s.timeout(2, 3, s.tip(hp.props[0]), nil, hp.qcs[2], nil)
		_ = s.try(3, msgTimeout, again) // another timeout of the same view, sent by another peer in the name of validator 2: not its own message
		s.c.mu.Lock()
		s.c.noteVoteLocked(s.h.addrs[2], 3, hp.blocks[1].Hash(), again.TipVote)
		s.c.mu.Unlock()
		all := s.kept(store)
		require.Len(t, all, 1, "two votes of view 3 for two blocks")
		assert.Equal(t, jevid.KindVote, all[0].Kind)
	})
}

// Two QCs of one view for two blocks: the validators in both signed twice.
func TestEvidenceTwoQCsOfAView(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, store := newEvScene(t, 4, bls)
		b1 := s.block(s.h.genesis, 1, s.genesisQC())
		b1x := s.reblock(b1, b1.Time()+1)
		qc1 := s.qc(b1, 1, 0, 1, 2)
		qc2 := s.qc(b1x, 1, 1, 2, 3)
		s.c.mu.Lock()
		require.NoError(t, s.c.verifyQC(qc1))
		s.c.processQCLocked(qc1, s.h.addrs[1])
		assert.Empty(t, store.All())
		require.NoError(t, s.c.verifyQC(qc2))
		s.c.processQCLocked(qc2, s.h.addrs[1])
		s.c.mu.Unlock()
		all := s.kept(store)
		require.Len(t, all, 1)
		assert.Equal(t, jevid.KindCertificate, all[0].Kind)
		assert.ElementsMatch(t, []common.Address{s.h.addrs[1], s.h.addrs[2]}, all[0].Validators, "only the validators in both")
		// disjoint quorums are no evidence (they cannot both be quorums of 4)
		s2, store2 := newEvScene(t, 7, bls)
		c1 := s2.block(s2.h.genesis, 1, s2.genesisQC())
		c1x := s2.reblock(c1, c1.Time()+1)
		qa, qb := s2.qc(c1, 1, 0, 1, 2, 3, 4), s2.qc(c1x, 1, 2, 3, 4, 5, 6)
		s2.c.mu.Lock()
		require.NoError(t, s2.c.verifyQC(qa))
		require.NoError(t, s2.c.verifyQC(qb))
		s2.c.processQCLocked(qa, s2.h.addrs[1])
		s2.c.processQCLocked(qb, s2.h.addrs[1])
		s2.c.mu.Unlock()
		assert.Len(t, s2.kept(store2), 1)
		assert.ElementsMatch(t, []common.Address{s2.h.addrs[2], s2.h.addrs[3], s2.h.addrs[4]}, store2.All()[0].Validators)
	})
}

// A QC which was not verified is not looked at: it would take the place of the first one.
func TestEvidenceUnverifiedQCIsIgnored(t *testing.T) {
	s, store := newEvScene(t, 4, false)
	b1 := s.block(s.h.genesis, 1, s.genesisQC())
	junk := &types.MonadQC{View: 1, BlockHash: b1.Hash(), Sigs: [][]byte{{1}}}
	s.c.mu.Lock()
	s.c.sawQCLocked(junk)
	s.c.mu.Unlock()
	good := s.qc(b1, 1, 0, 1, 2)
	other := s.qc(s.reblock(b1, b1.Time()+1), 1, 1, 2, 3)
	s.c.mu.Lock()
	require.NoError(t, s.c.verifyQC(good))
	require.NoError(t, s.c.verifyQC(other))
	s.c.sawQCLocked(good)
	s.c.sawQCLocked(other)
	s.c.mu.Unlock()
	assert.Len(t, s.kept(store), 1)
}

// ---------------------------------------------------------------------------------------------------------------------
// Bad proposals and the Bind.

// badTC is a TC which does not hold (no timeouts) for the view before.
func (s *scene) badTC(view uint64, qc *types.MonadQC) *types.MonadTC {
	return &types.MonadTC{View: view - 1, HighQC: qc}
}

func TestEvidenceBadProposal(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, store := newEvScene(t, 4, bls)
		hp := s.happy(1)
		s.propose(hp.props[0])
		s.votes()
		// view 2, after the QC of view 1: the proposal has no TC; the leader (validator 2) attaches one which does not hold, and binds it
		b2 := s.block(hp.blocks[1], 2, hp.qcs[1])
		bad := s.proposal(b2, 2, s.badTC(2, hp.qcs[1]), nil)
		err := s.try(2, msgProposal, bad)
		require.Error(t, err)
		all := s.kept(store)
		require.Len(t, all, 1)
		assert.Equal(t, jevid.KindBadProposal, all[0].Kind)
		assert.Equal(t, []common.Address{s.h.addrs[2]}, all[0].Validators)
		assert.Equal(t, uint64(2), all[0].Round)
		assert.NotEmpty(t, all[0].Sigs[1], "the Bind")
		assert.Empty(t, s.votes(), "a proposal which does not hold is not voted for")

		// an NEC of the wrong shape, in another view
		b3 := s.block(hp.blocks[1], 3, hp.qcs[1])
		nec := &types.MonadNEC{View: 3, HighTipQCView: 3}
		_ = s.try(3, msgProposal, s.proposal(b3, 3, nil, nec))
		assert.Len(t, s.kept(store), 2)

		// the valid proposals of the same leaders are nothing
		s2, store2 := newEvScene(t, 4, bls)
		hp2 := s2.upTo(4)
		assert.NotNil(t, hp2)
		assert.Empty(t, store2.All(), "an honest chain keeps no evidence")
	})
}

// A TC or an NEC which the leader did not bind proves nothing against it: the proposal is refused, and nobody is named.
func TestEvidenceAttachmentWithoutABindNamesNobody(t *testing.T) {
	s, store := newEvScene(t, 4, false)
	hp := s.happy(1)
	s.propose(hp.props[0])
	b2 := s.block(hp.blocks[1], 2, hp.qcs[1])
	for name, mutate := range map[string]func(p *proposalMsg){
		"no Bind": func(p *proposalMsg) { p.Bind = nil },
		"the Bind of another": func(p *proposalMsg) {
			p.Bind, _ = crypto.Sign(types.MonadBindHash(types.MonadProposalID(p.Block.Hash(), p.View), common.Hash{9}, common.Hash{}).Bytes(), s.key(2))
		},
		"a Bind by a stranger": func(p *proposalMsg) {
			p.Bind, _ = crypto.Sign(types.MonadBindHash(types.MonadProposalID(p.Block.Hash(), p.View), crypto.Keccak256Hash(), common.Hash{}).Bytes(), s.key(3))
		},
		"another TC than bound": func(p *proposalMsg) {
			p.TC = &types.MonadTC{View: 1, HighQC: hp.qcs[1], Groups: nil, Entries: []types.MonadTimeout{{TipView: 1}}}
		},
	} {
		p := s.proposal(b2, 2, s.badTC(2, hp.qcs[1]), nil)
		mutate(p)
		assert.Error(t, s.try(2, msgProposal, p), name)
	}
	assert.Empty(t, store.All(), "a proposal whose TC the leader did not sign names nobody")
	// a Bind where there is nothing to bind
	p := s.proposal(b2, 2, nil, nil)
	p.Bind = []byte{}
	assert.Error(t, s.try(2, msgProposal, p))
	p.Bind = []byte{1, 2, 3}
	assert.Error(t, s.try(2, msgProposal, p))
	assert.Empty(t, store.All())
}

// The Bind of a proposal covers its id and what it carries: a TC taken from one proposal and put on another is not bound.
func TestBindCoversTheIDAndTheAttachments(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(2)
	tc := s.badTC(3, hp.qcs[2])
	p := s.proposal(hp.blocks[2], 3, tc, nil)
	th, nh := types.MonadAttachmentHashes(tc, nil)
	id := types.MonadProposalID(p.Block.Hash(), 3)
	signer, err := types.JolteonRecover(types.MonadBindHash(id, th, nh), p.Bind)
	require.NoError(t, err)
	assert.Equal(t, s.h.addrs[3], signer)
	// another id, another TC, the NEC place: each is another statement
	for _, other := range []common.Hash{
		types.MonadBindHash(types.MonadProposalID(hp.blocks[1].Hash(), 3), th, nh),
		types.MonadBindHash(id, common.Hash{1}, nh),
		types.MonadBindHash(id, nh, th),
		types.MonadBindHash(id, th, th),
	} {
		who, err := types.JolteonRecover(other, p.Bind)
		assert.True(t, err != nil || who != s.h.addrs[3])
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// CheckEvidence on its own: what a third party does with an entry.

// noWins is a window source which has no block.
type noWins struct{}

func (noWins) Of(common.Hash) (*Win, bool)            { return nil, false }
func (noWins) After(common.Hash, uint64) (*Win, bool) { return nil, false }
func (noWins) Head() *Win                             { return nil }
func (noWins) Descends(common.Hash) bool              { return false }

func TestCheckEvidenceRefusesWhatIsNotProof(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, store := newEvScene(t, 4, bls)
		b1 := s.block(s.h.genesis, 1, s.genesisQC())
		s.propose(s.proposal(b1, 1, nil, nil))
		s.propose(s.proposal(s.reblock(b1, b1.Time()+1), 1, nil, nil))
		s.deliver(2, msgVote, s.voteMsg(2, 3, common.Hash{1}))
		s.deliver(2, msgVote, s.voteMsg(2, 3, common.Hash{2}))
		hp := s.happy(1)
		s.propose(hp.props[0])
		b2 := s.block(hp.blocks[1], 2, hp.qcs[1])
		_ = s.try(2, msgProposal, s.proposal(b2, 2, s.badTC(2, hp.qcs[1]), nil))
		all := s.kept(store)
		kinds := map[string]*jevid.Evidence{}
		for _, e := range all {
			kinds[e.Kind] = e
		}
		for _, k := range []string{jevid.KindProposal, jevid.KindVote, jevid.KindBadProposal} {
			require.Contains(t, kinds, k)
		}
		r := s.c.resolver()
		clone := func(e *jevid.Evidence) *jevid.Evidence {
			c := *e
			c.Validators = append([]common.Address{}, e.Validators...)
			for i := range c.Headers {
				c.Headers[i] = append([]byte{}, e.Headers[i]...)
				c.Sigs[i] = append([]byte{}, e.Sigs[i]...)
				c.QCs[i] = append([]byte{}, e.QCs[i]...)
			}
			return &c
		}
		for kind, e := range kinds {
			e := e
			t.Run(kind, func(t *testing.T) {
				require.NoError(t, CheckEvidence(e, r))
				bad := map[string]func(c *jevid.Evidence){
					"another round":       func(c *jevid.Evidence) { c.Round++ },
					"round 0":             func(c *jevid.Evidence) { c.Round = 0 },
					"no validator":        func(c *jevid.Evidence) { c.Validators = nil },
					"another validator":   func(c *jevid.Evidence) { c.Validators = []common.Address{s.h.addrs[0]} },
					"two validators":      func(c *jevid.Evidence) { c.Validators = append(c.Validators, s.h.addrs[0]) },
					"another kind":        func(c *jevid.Evidence) { c.Kind = "other" },
					"a signature changed": func(c *jevid.Evidence) { c.Sigs[0][4] ^= 1 },
					"the signatures swapped": func(c *jevid.Evidence) {
						c.Sigs[0], c.Sigs[1] = c.Sigs[1], c.Sigs[0]
					},
					"the same twice": func(c *jevid.Evidence) {
						c.Hashes[1], c.Headers[1], c.Sigs[1] = c.Hashes[0], c.Headers[0], c.Sigs[0]
					},
					"a hash changed": func(c *jevid.Evidence) { c.Hashes[0][5] ^= 1 },
				}
				for name, mutate := range bad {
					c := clone(e)
					mutate(c)
					if kind == jevid.KindBadProposal && (name == "the signatures swapped" || name == "the same twice") && c.Sigs[0] != nil && string(c.Sigs[0]) == string(e.Sigs[0]) {
						continue // the same statement of one proposal
					}
					assert.Error(t, CheckEvidence(c, r), name)
				}
				// without the blocks, the windows or the genesis nothing is said
				assert.Error(t, CheckEvidence(e, Resolver{Chain: r.Chain, Wins: noWins{}}), "no window of any block")
				blind := r
				blind.Chain.Genesis = common.Hash{}
				assert.Error(t, CheckEvidence(e, blind), "a chain whose genesis the checker does not know")
				assert.Error(t, CheckEvidence(e, Resolver{Chain: r.Chain}), "no windows")
			})
		}
	})
}

// A proposal which holds is never proved bad, whatever the checker is given: the valid proposals of every shape of the core's tests.
func TestCheckEvidenceNeverNamesAValidProposal(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, _ := newEvScene(t, 4, bls)
		hp := s.happy(3)
		for i, p := range hp.props {
			enc, err := rlp.EncodeToBytes(p.Block.Header())
			require.NoError(t, err)
			e := &jevid.Evidence{Kind: jevid.KindBadProposal, Round: p.View, Validators: []common.Address{s.h.addrs[(i+1)%4]},
				Hashes: [2]common.Hash{p.Block.Hash(), {}}, Headers: [2]hexutil.Bytes{enc, nil}, Sigs: [2]hexutil.Bytes{p.Sig, nil}}
			assert.Error(t, CheckEvidence(e, s.c.resolver()), "the valid proposal of view %d is not a fault", p.View)
		}
	})
}

// Random bytes never make a proof.
func TestCheckEvidenceOfJunk(t *testing.T) {
	s, _ := newEvScene(t, 4, false)
	r := s.c.resolver()
	seed := crypto.Keccak256([]byte("monadbft evidence junk"))
	for i := 0; i < 400; i++ {
		seed = crypto.Keccak256(seed)
		e := &jevid.Evidence{Kind: []string{jevid.KindProposal, jevid.KindVote, jevid.KindCertificate, jevid.KindBadProposal}[int(seed[0])%4],
			Round: uint64(seed[1]), Validators: []common.Address{common.BytesToAddress(seed[2:22])}}
		for k := 0; k < 2; k++ {
			e.Hashes[k] = common.BytesToHash(seed[k : 32+k-1])
			e.Headers[k] = append([]byte{}, seed[(3*k):(20+3*k)]...)
			e.Sigs[k] = append([]byte{}, seed[(5*k):(15+5*k)]...)
			e.QCs[k] = append([]byte{}, seed[(7*k):(25+7*k)]...)
		}
		assert.Error(t, CheckEvidence(e, r))
	}
}

// FuzzCheckEvidence: whatever an entry says, the check does not panic, and an entry of a chain which is not the one of the checker is no proof.
func FuzzCheckEvidence(f *testing.F) {
	var s *scene
	fixedKeys("fuzz-monadbft", func() { s = newSceneOf(f, 4, false) })
	s.c.Stop()
	hp := s.happy(2)
	enc, err := rlp.EncodeToBytes(hp.blocks[1].Header())
	if err != nil {
		f.Fatal(err)
	}
	f.Add(uint8(0), uint64(1), enc, enc, hp.props[0].Sig, hp.props[0].Sig, []byte{}, []byte{})
	f.Add(uint8(2), uint64(1), []byte{}, []byte{}, []byte{}, []byte{}, []byte{1}, []byte{2})
	f.Add(uint8(3), uint64(2), enc, []byte{}, hp.props[1].Sig, []byte{1}, []byte{1}, []byte{1})
	kinds := []string{jevid.KindProposal, jevid.KindVote, jevid.KindCertificate, jevid.KindBadProposal}
	f.Fuzz(func(t *testing.T, kind uint8, round uint64, h0, h1, s0, s1, q0, q1 []byte) {
		e := &jevid.Evidence{Kind: kinds[int(kind)%len(kinds)], Round: round, Validators: []common.Address{s.h.addrs[1]},
			Hashes:  [2]common.Hash{crypto.Keccak256Hash(h0), crypto.Keccak256Hash(h1)},
			Headers: [2]hexutil.Bytes{h0, h1}, Sigs: [2]hexutil.Bytes{s0, s1}, QCs: [2]hexutil.Bytes{q0, q1}}
		_ = CheckEvidence(e, s.c.resolver())
		e.Hashes = [2]common.Hash{}
		_ = CheckEvidence(e, s.c.resolver())
	})
}

// oldProposal is the proposal of the release before the Bind: the same fields without it.
type oldProposal struct {
	View  uint64
	Block *types.Block
	Sig   []byte
	TC    *types.MonadTC  `rlp:"nil"`
	NEC   *types.MonadNEC `rlp:"nil"`
}

// The wire change which the docs declare: a proposal without a TC or an NEC is the same bytes as before (and is read by both), a proposal
// with a Bind is not read by a node of the release before, and a node of this release refuses a TC or an NEC which has no Bind.
func TestBindIsAWireChangeOnlyWhereItIsUsed(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(2)
	plain := hp.props[1]
	require.Nil(t, plain.Bind, "a proposal with no TC and no NEC has no Bind")
	enc, err := rlp.EncodeToBytes(plain)
	require.NoError(t, err)
	var old oldProposal
	require.NoError(t, rlp.DecodeBytes(enc, &old), "the release before reads a proposal without a Bind")
	back, err := rlp.EncodeToBytes(&old)
	require.NoError(t, err)
	assert.Equal(t, enc, back, "and it is the same bytes")

	bound := s.proposal(hp.blocks[2], 3, s.badTC(3, hp.qcs[2]), nil)
	require.NotEmpty(t, bound.Bind)
	enc, err = rlp.EncodeToBytes(bound)
	require.NoError(t, err)
	assert.Error(t, rlp.DecodeBytes(enc, &oldProposal{}), "the release before does not read a Bind: one element too many")
	var again proposalMsg
	require.NoError(t, rlp.DecodeBytes(enc, &again))
	assert.Equal(t, bound.Bind, again.Bind)

	// the proposal of the release before, with a TC and no Bind, is refused by this one
	oldWire := &oldProposal{View: bound.View, Block: bound.Block, Sig: bound.Sig, TC: bound.TC}
	enc, err = rlp.EncodeToBytes(oldWire)
	require.NoError(t, err)
	var seen proposalMsg
	require.NoError(t, rlp.DecodeBytes(enc, &seen))
	assert.Error(t, s.try(3, msgProposal, &seen), "a TC with no Bind")
}

// The entry of a bad proposal (a header, the signature, the Bind, a TC and an NEC) of the test chain is far under the size the store keeps
// (jevid.MaxEntryBytes); an entry over it is refused by the store (its own tests), which is the bound for a header with a lot of extra data.
func TestBadProposalEntryFitsTheStore(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, store := newEvScene(t, 4, bls)
		hp := s.happy(1)
		s.propose(hp.props[0])
		bad := s.proposal(s.block(hp.blocks[1], 2, hp.qcs[1]), 2, s.badTC(2, hp.qcs[1]), &types.MonadNEC{View: 2, HighTipQCView: 2})
		_ = s.try(2, msgProposal, bad)
		all := store.All()
		require.Len(t, all, 1)
		enc, err := rlp.EncodeToBytes(all[0])
		require.NoError(t, err)
		assert.Less(t, len(enc), jevid.MaxEntryBytes)
		t.Logf("a bad proposal entry (bls=%v): %d bytes", bls, len(enc))
	})
}

// The signature of a proposal covers its id only, and the Bind is the only thing which ties a TC or an NEC to the leader: so nothing
// proves that a proposal had none. An honest proposal which needs a TC (or an NEC), stripped of it and of its Bind, fails the shape rule,
// and must not be proof against its leader (found by the review of the plan's code). Neither the check nor a node which gets the
// stripped copy (a peer which passes it on with the relay) keeps it.
func TestEvidenceStrippedProposalNamesNobody(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, store := newEvScene(t, 4, bls)
		hp := s.happy(1)
		s.propose(hp.props[0])
		s.votes()
		tip1 := s.tip(hp.props[0])
		tc := s.tcOf(1, map[int][2]uint64{1: {1, 0}, 2: {1, 0}, 3: {1, 0}})
		tc.HighTip = tip1
		require.NoError(t, tc.Verify(s.mc))
		s.deliver(2, msgTC, tc)
		again := s.proposal(hp.blocks[1], 2, tc, nil) // the honest proposal again of view 2, by its leader (validator 2)
		require.NotEmpty(t, again.Bind)
		strip := func(p *proposalMsg) *proposalMsg {
			c := *p
			c.TC, c.NEC, c.Bind = nil, nil, nil
			return &c
		}
		stripped := strip(again)
		_ = s.try(1, msgProposal, stripped) // passed on by another validator
		assert.Empty(t, store.All(), "a node which gets the proposal without its TC keeps nothing")

		enc, err := rlp.EncodeToBytes(stripped.Block.Header())
		require.NoError(t, err)
		e := &jevid.Evidence{Kind: jevid.KindBadProposal, Round: 2, Validators: []common.Address{s.h.addrs[2]},
			Hashes: [2]common.Hash{stripped.Block.Hash(), {}}, Headers: [2]hexutil.Bytes{enc, nil}, Sigs: [2]hexutil.Bytes{stripped.Sig, nil}}
		assert.Error(t, CheckEvidence(e, s.c.resolver()), "a third party is not shown a proof by the removal of the TC")

		// a fresh block after a TC with a high QC, and one after an NEC
		b3 := s.block(hp.blocks[1], 3, hp.qcs[1])
		for name, p := range map[string]*proposalMsg{
			"a TC with a high QC": s.proposal(b3, 3, &types.MonadTC{View: 2, HighQC: hp.qcs[1]}, nil),
			"an NEC":              s.proposal(b3, 3, nil, s.necOf(3, 1, 1, 2, 3)),
		} {
			p = strip(p)
			enc, err := rlp.EncodeToBytes(p.Block.Header())
			require.NoError(t, err)
			e := &jevid.Evidence{Kind: jevid.KindBadProposal, Round: 3, Validators: []common.Address{s.h.addrs[3]},
				Hashes: [2]common.Hash{p.Block.Hash(), {}}, Headers: [2]hexutil.Bytes{enc, nil}, Sigs: [2]hexutil.Bytes{p.Sig, nil}}
			assert.Error(t, CheckEvidence(e, s.c.resolver()), name)
		}
	})
}

// A vote which could not be written to the safety file is not kept in memory either: the timeout of the view would sign a vote for that
// block (its TipVote) and, after a restart which forgot it, the validator could vote for another block of the view. Both are evidence.
func TestFailedSafetyWriteLeavesNoVoteInMemory(t *testing.T) {
	s, store := newEvScene(t, 4, false)
	hp := s.happy(1)
	s.rec.stateErr = assert.AnError
	s.propose(hp.props[0])
	require.Empty(t, s.votes())
	s.c.mu.Lock()
	assert.Nil(t, s.c.localTip, "the tip of an unsaved vote is not the tip")
	assert.Equal(t, uint64(0), s.c.highestVoted)
	assert.Empty(t, s.c.voted)
	s.c.mu.Unlock()
	s.rec.stateErr = nil
	// the timeout of the view carries no vote for the block which was not saved
	s.c.mu.Lock()
	s.c.timeoutLocked()
	s.c.mu.Unlock()
	for _, m := range s.rec.take(msgTimeout) {
		var tm timeoutMsg
		require.NoError(t, rlp.DecodeBytes(m.raw, &tm))
		assert.Nil(t, tm.Tip)
		assert.Empty(t, tm.TipVote)
	}
	assert.Empty(t, store.All())
}

// One validator which sends many proposals with junk signatures uses its own budget of checks, not the one of the others: the two real
// proposals of the leader are still compared.
func TestEvidenceBudgetIsPerSender(t *testing.T) {
	s, store := newEvScene(t, 4, false)
	b1 := s.block(s.h.genesis, 1, s.genesisQC())
	for i := 0; i < propBudget+10; i++ {
		junk := s.proposal(s.reblock(b1, b1.Time()+100+uint64(i)), 1, nil, nil)
		junk.Sig = append([]byte{}, junk.Sig...)
		junk.Sig[5] ^= 1
		_ = s.try(3, msgProposal, junk)
	}
	assert.Empty(t, store.All())
	s.propose(s.proposal(b1, 1, nil, nil))
	s.propose(s.proposal(s.reblock(b1, b1.Time()+1), 1, nil, nil))
	assert.Len(t, s.kept(store), 1, "the budget of validator 3 did not stop the leader's proposals from being compared")
}

// Each rule of a proposal, broken alone by a leader which signs (and binds what it carries), is a proof, kept by the node and checked by
// a third party; and the proposal which holds is not.
func TestEvidenceEachRuleOfABadProposal(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		type bad struct {
			name string
			view uint64
			make func(s *scene, hp *happy) *proposalMsg
		}
		cases := []bad{
			{"the QC is not the parent's", 2, func(s *scene, hp *happy) *proposalMsg {
				return s.proposal(s.block(s.h.genesis, 2, hp.qcs[1]), 2, nil, nil)
			}},
			{"the QC has no quorum", 2, func(s *scene, hp *happy) *proposalMsg {
				return s.proposal(s.block(hp.blocks[1], 2, s.qc(hp.blocks[1], 1, 0)), 2, nil, nil)
			}},
			{"the view is below the view of the block", 2, func(s *scene, hp *happy) *proposalMsg {
				return s.proposalBy(2, s.block(hp.blocks[1], 3, hp.qcs[1]), 2, nil, nil)
			}},
			{"the view is the one of the QC", 2, func(s *scene, hp *happy) *proposalMsg {
				return s.proposal(s.block(hp.blocks[1], 2, s.qc(hp.blocks[1], 2, 0, 1, 2)), 2, nil, nil)
			}},
			{"a TC with no timeouts", 3, func(s *scene, hp *happy) *proposalMsg {
				return s.proposal(s.block(hp.blocks[1], 3, hp.qcs[1]), 3, &types.MonadTC{View: 2, HighQC: hp.qcs[1]}, nil)
			}},
			{"an NEC with no endorsements", 3, func(s *scene, hp *happy) *proposalMsg {
				return s.proposal(s.block(hp.blocks[1], 3, hp.qcs[1]), 3, nil, &types.MonadNEC{View: 3, HighTipQCView: 1})
			}},
			{"a TC which does not hold, on a proposal again", 2, func(s *scene, hp *happy) *proposalMsg {
				return s.proposal(hp.blocks[1], 2, &types.MonadTC{View: 1, HighTip: s.tip(hp.props[0])}, nil)
			}},
			{"the QC of the block is not the QC of the TC", 3, func(s *scene, hp *happy) *proposalMsg {
				tc := s.tcOf(2, map[int][2]uint64{1: {0, 1}, 2: {0, 1}, 3: {0, 1}})
				tc.HighQC = hp.qcs[1]
				return s.proposal(s.block(s.h.genesis, 3, s.genesisQC()), 3, tc, nil)
			}},
			{"a TC after the QC of the view before", 2, func(s *scene, hp *happy) *proposalMsg {
				return s.proposal(s.block(hp.blocks[1], 2, hp.qcs[1]), 2, s.tcOf(1, map[int][2]uint64{1: {0, 1}, 2: {0, 1}, 3: {0, 1}}), nil)
			}},
			{"no TC and no NEC after a view which timed out (it could be an honest proposal which was stripped: no proof)", 3, func(s *scene, hp *happy) *proposalMsg {
				return s.proposal(s.block(hp.blocks[1], 3, hp.qcs[1]), 3, nil, nil)
			}},
		}
		for _, c := range cases {
			c := c
			t.Run(c.name, func(t *testing.T) {
				s, store := newEvScene(t, 4, bls)
				hp := s.happy(1)
				s.propose(hp.props[0])
				s.votes()
				p := c.make(s, hp)
				_ = s.try(int(p.View%4), msgProposal, p)
				all := s.kept(store)
				want := 1
				if c.view == 3 && len(c.name) > 20 && c.name[:5] == "no TC" {
					want = 0
				}
				require.Len(t, all, want)
				for _, e := range all {
					assert.Equal(t, jevid.KindBadProposal, e.Kind)
					assert.Equal(t, []common.Address{s.h.addrs[int(c.view%4)]}, e.Validators)
				}
				assert.Empty(t, s.votes(), "and no vote")
			})
		}
	})
}

// A vote entry which names a key that is not a validator is no proof (two votes of a stranger prove nothing about the validators).
func TestCheckEvidenceVoteOfAStranger(t *testing.T) {
	s, _ := newEvScene(t, 4, false)
	hp := s.upTo(2)
	stranger, err := crypto.GenerateKey()
	require.NoError(t, err)
	sign := func(h common.Hash) []byte {
		sig, err := crypto.Sign(types.MonadVoteHash(2, h).Bytes(), stranger)
		require.NoError(t, err)
		return sig
	}
	a, b := hp.blocks[1].Hash(), hp.blocks[2].Hash()
	e := &jevid.Evidence{Kind: jevid.KindVote, Round: 2, Validators: []common.Address{crypto.PubkeyToAddress(stranger.PublicKey)},
		Hashes: [2]common.Hash{a, b}, Sigs: [2]hexutil.Bytes{sign(a), sign(b)}}
	assert.Error(t, CheckEvidence(e, s.c.resolver()))
	// the same entry with a validator's key is a proof
	sv := func(h common.Hash) []byte {
		sig, err := crypto.Sign(types.MonadVoteHash(2, h).Bytes(), s.key(2))
		require.NoError(t, err)
		return sig
	}
	e = &jevid.Evidence{Kind: jevid.KindVote, Round: 2, Validators: []common.Address{s.h.addrs[2]},
		Hashes: [2]common.Hash{a, b}, Sigs: [2]hexutil.Bytes{sv(a), sv(b)}}
	assert.NoError(t, CheckEvidence(e, s.c.resolver()))
}
