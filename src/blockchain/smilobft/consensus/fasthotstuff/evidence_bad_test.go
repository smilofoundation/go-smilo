package fasthotstuff

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/jevid"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// ---------------------------------------------------------------------------------------------------------------------
// Bad proposals: a block sealed by the leader of its round whose proof does not hold (the QC, the TC, the round).

// broken is the QC with one bit of its signature (of its aggregate, with BLS keys) changed.
func broken(qc *types.FastHotStuffQC) *types.FastHotStuffQC {
	out := *qc
	if len(out.Agg) > 0 {
		out.Agg = append([]byte{}, out.Agg...)
		out.Agg[len(out.Agg)/2] ^= 1
		return &out
	}
	out.Sigs = append([][]byte{}, out.Sigs...)
	out.Sigs[0] = append([]byte{}, out.Sigs[0]...)
	out.Sigs[0][10] ^= 1
	return &out
}

// badScene is a core which has two good blocks (rounds 1 and 2): the next proposal is one round ahead of the core.
func badScene(t *testing.T, bls bool) (*scene, *jevid.Store, []*types.Block) {
	s, store := newEvScene(t, 4, bls)
	blocks := s.upTo(2)
	require.Empty(t, store.All(), "honest blocks leave nothing")
	return s, store, blocks
}

func (s *scene) onlyBad(store *jevid.Store, round uint64, leader int) *jevid.Evidence {
	all := s.kept(store)
	require.Len(s.t, all, 1)
	assert.Equal(s.t, jevid.KindBadProposal, all[0].Kind)
	assert.Equal(s.t, round, all[0].Round)
	assert.Equal(s.t, []common.Address{s.h.addrs[leader]}, all[0].Validators)
	return all[0]
}

func TestBadProposalQCWithAWrongSignature(t *testing.T) {
	for _, bls := range []bool{false, true} {
		s, store, blocks := badScene(t, bls)
		good := s.qcOf(blocks[1], 2, s.quorum()...)
		s.propose(s.block(blocks[1], 3, broken(good), nil))
		s.onlyBad(store, 3, 3)
	}
}

func TestBadProposalQCOfTooFewValidators(t *testing.T) {
	s, store, blocks := badScene(t, false)
	s.propose(s.block(blocks[1], 3, s.qc(blocks[1], 2, 0, 1), nil)) // quorum is 3 of 4
	s.onlyBad(store, 3, 3)
}

func TestBadProposalQCOfAnotherBlock(t *testing.T) {
	s, store, blocks := badScene(t, false)
	// the QC is a good one, for the block of round 1, but the block extends the block of round 2
	s.propose(s.block(blocks[1], 3, s.qc(blocks[0], 1, s.quorum()...), nil))
	s.onlyBad(store, 3, 3)
}

// A good QC of the round before, for another block of that round (a sibling of the parent): the round follows from it, the QC is not the
// parent's.
func TestBadProposalQCOfASiblingOfTheParent(t *testing.T) {
	s, store, blocks := badScene(t, false)
	sibling := s.reblock(blocks[1], blocks[1].Time()+1)
	s.propose(s.block(blocks[1], 3, s.qc(sibling, 2, s.quorum()...), nil))
	var bad []*jevid.Evidence
	for _, e := range s.kept(store) {
		if e.Kind == jevid.KindBadProposal {
			bad = append(bad, e)
		}
	}
	require.Len(t, bad, 1)
	assert.Equal(t, []common.Address{s.h.addrs[3]}, bad[0].Validators)
}

func TestBadProposalRoundDoesNotFollowTheQC(t *testing.T) {
	s, store, blocks := badScene(t, false)
	s.propose(s.block(blocks[1], 4, s.qc(blocks[1], 2, s.quorum()...), nil)) // round 4 after the QC of round 2, no TC
	s.onlyBad(store, 4, 0)
}

// A TC is there and the round is after the QC, not after the TC: the header rule refuses it, so it is a bad proposal whether or not
// the TC holds.
func TestBadProposalTCAttachedButTheRoundFollowsTheQC(t *testing.T) {
	s, store, blocks := badScene(t, false)
	high := s.qc(blocks[1], 2, s.quorum()...)
	tc := s.tc(5, high, map[int]uint64{0: 2, 1: 2, 2: 2})
	s.propose(s.block(blocks[1], 3, high, tc))
	s.onlyBad(store, 3, 3)
}

func TestBadProposalTCOfTooFewValidators(t *testing.T) {
	s, store, blocks := badScene(t, false)
	high := s.qc(blocks[1], 2, s.quorum()...)
	tc := s.tc(3, high, map[int]uint64{0: 2, 1: 2}) // two of four
	s.propose(s.block(blocks[1], 4, high, tc))
	s.onlyBad(store, 4, 0)
}

func TestBadProposalTCWithAWrongSignature(t *testing.T) {
	s, store, blocks := badScene(t, false)
	high := s.qc(blocks[1], 2, s.quorum()...)
	tc := s.tc(3, high, map[int]uint64{0: 2, 1: 2, 2: 2})
	tc.Entries[0].Sig = append([]byte{}, tc.Entries[0].Sig...)
	tc.Entries[0].Sig[10] ^= 1
	s.propose(s.block(blocks[1], 4, high, tc))
	s.onlyBad(store, 4, 0)
}

func TestBadProposalTCWithABrokenHighestQC(t *testing.T) {
	s, store, blocks := badScene(t, false)
	high := s.qc(blocks[1], 2, s.quorum()...)
	tc := s.tc(3, broken(high), map[int]uint64{0: 2, 1: 2, 2: 2})
	s.propose(s.block(blocks[1], 4, high, tc))
	s.onlyBad(store, 4, 0)
}

// The QC of the block is below the highest QC which the TC holds: the leader extends a block below what a quorum has seen.
func TestBadProposalExtendsBelowTheHighestQCOfTheTC(t *testing.T) {
	s, store, blocks := badScene(t, false)
	high := s.qc(blocks[1], 2, s.quorum()...)
	tc := s.tc(3, high, map[int]uint64{0: 2, 1: 2, 2: 2})
	s.propose(s.block(blocks[0], 4, s.qc(blocks[0], 1, s.quorum()...), tc))
	s.onlyBad(store, 4, 0)
}

// What an honest leader sends is never evidence: the happy path, and a TC of the round before.
func TestBadProposalNotForAnHonestLeader(t *testing.T) {
	for _, bls := range []bool{false, true} {
		s, store, blocks := badScene(t, bls)
		high := s.qcOf(blocks[1], 2, s.quorum()...)
		var tc *types.FastHotStuffTC
		if bls {
			tc = s.tcBLS(3, high, map[int]uint64{0: 2, 1: 2, 2: 2})
		} else {
			tc = s.tc(3, high, map[int]uint64{0: 2, 1: 2, 2: 2})
		}
		s.propose(s.block(blocks[1], 4, high, tc))
		s.propose(s.block(blocks[1], 3, high, nil)) // an older round, the happy path
		assert.Empty(t, store.All())
		// the same through the check, for a header which holds
		h := s.block(blocks[1], 4, high, tc).Header()
		ev := &jevid.Evidence{Kind: jevid.KindBadProposal, Round: 4, Validators: []common.Address{h.Coinbase}, Hashes: [2]common.Hash{h.Hash(), {}}}
		enc, _ := rlp.EncodeToBytes(h)
		ev.Headers[0] = enc
		assert.Equal(t, jevid.ErrNotEvidence, ev.Check(s.c.resolver()), "a header which holds is no proof")
	}
}

// A block of a validator which is not the leader of the round proves nothing about the leader.
func TestBadProposalNeedsTheLeader(t *testing.T) {
	s, store, blocks := badScene(t, false)
	b := s.block(blocks[1], 3, broken(s.qc(blocks[1], 2, s.quorum()...)), nil)
	h := b.Header()
	h.Coinbase = s.h.addrs[2] // the leader of round 3 is validator 3
	e, _ := types.ExtractFastHotStuffExtra(h)
	e.Seal = nil
	require.NoError(t, types.SetFastHotStuffExtra(h, e))
	hash, _ := types.FastHotStuffSealHash(h)
	e.Seal = signWith(t, s, 2, hash)
	require.NoError(t, types.SetFastHotStuffExtra(h, e))
	s.propose(types.NewBlockWithHeader(h))
	assert.Empty(t, store.All())
	// and the entry, made by hand for the right leader but with the seal of the other, does not check
	ev := &jevid.Evidence{Kind: jevid.KindBadProposal, Round: 3, Validators: []common.Address{s.h.addrs[3]}, Hashes: [2]common.Hash{h.Hash(), {}}}
	enc, _ := rlp.EncodeToBytes(h)
	ev.Headers[0] = enc
	assert.Error(t, ev.Check(s.c.resolver()))
	// naming the validator which did seal it (not the leader of the round) does not make it a proof against a leader either
	ev.Validators = []common.Address{s.h.addrs[2]}
	assert.Error(t, ev.Check(s.c.resolver()), "validator 2 sealed it, validator 3 leads round 3")
}

// With the relay a proposal comes from any peer: the seal and the leader of the round decide, not the peer.
func TestBadProposalWithTheRelayNeedsTheLeader(t *testing.T) {
	s, store := newEvScene(t, 4, false, func(c *Config) { c.Relay = true })
	blocks := s.upTo(2)
	sibling := s.reblock(blocks[1], blocks[1].Time()+1)
	qc := s.qc(sibling, 2, s.quorum()...) // a good QC, not the parent's
	// blocks of a validator which does not lead round 3 (validator 3 does), more than the budget of the round: they prove nothing and
	// they do not use what the budget keeps for the leader
	for i := uint64(0); i < 2*badBudget; i++ {
		h := s.block(blocks[1], 3, qc, nil).Header()
		h.Coinbase, h.Time = s.h.addrs[2], h.Time+i
		e, _ := types.ExtractFastHotStuffExtra(h)
		e.Seal = nil
		require.NoError(t, types.SetFastHotStuffExtra(h, e))
		hash, _ := types.FastHotStuffSealHash(h)
		e.Seal = signWith(t, s, 2, hash)
		require.NoError(t, types.SetFastHotStuffExtra(h, e))
		data, _ := rlp.EncodeToBytes(types.NewBlockWithHeader(h))
		env, _ := rlp.EncodeToBytes(&envelope{Code: msgProposal, Data: data})
		require.NoError(t, s.c.HandleMessage(s.h.addrs[1], env)) // a peer passes it on
	}
	assert.Empty(t, store.All(), "a block of a validator which does not lead the round proves nothing")
	s.c.mu.Lock()
	assert.Zero(t, s.c.badChecks[3], "and costs nothing of the budget")
	s.c.mu.Unlock()
	// the leader's own, passed on by the same peer
	b := s.block(blocks[1], 3, qc, nil)
	data, _ := rlp.EncodeToBytes(b)
	env, _ := rlp.EncodeToBytes(&envelope{Code: msgProposal, Data: data})
	require.NoError(t, s.c.HandleMessage(s.h.addrs[1], env))
	s.onlyBad(store, 3, 3)
}

// A seal over another header: nobody can put a bad proof under the seal of an honest leader.
func TestBadProposalSealCoversTheProof(t *testing.T) {
	s, store, blocks := badScene(t, false)
	good := s.block(blocks[1], 3, s.qc(blocks[1], 2, s.quorum()...), nil)
	h := good.Header()
	e, _ := types.ExtractFastHotStuffExtra(h)
	e.QC = broken(e.QC) // the seal stays
	require.NoError(t, types.SetFastHotStuffExtra(h, e))
	s.propose(types.NewBlockWithHeader(h))
	assert.Empty(t, store.All(), "the seal of the leader is not on this block")
}

// A proposal which is refused because a block is not known is no proof (the fixed windows of this scene know every block: the
// reason is given to the hook as the core gives it, and a checker which has no window says no, see TestBadProposalEntryShape).
func TestBadProposalUnknownBlockIsNoProof(t *testing.T) {
	s, store, blocks := badScene(t, false)
	b := s.block(blocks[1], 3, broken(s.qc(blocks[1], 2, s.quorum()...)), nil)
	s.c.mu.Lock()
	s.c.sawBadProposalLocked(b, errBlockUnknown)
	s.c.sawBadProposalLocked(b, nil)
	n := s.c.badChecks[3]
	s.c.mu.Unlock()
	assert.Empty(t, store.All())
	assert.Zero(t, n, "not even looked at")
}

// The entry has the shape of one header, nothing else.
func TestBadProposalEntryShape(t *testing.T) {
	s, store, blocks := badScene(t, false)
	s.propose(s.block(blocks[1], 3, broken(s.qc(blocks[1], 2, s.quorum()...)), nil))
	e := s.onlyBad(store, 3, 3)
	r := s.c.resolver()
	require.NoError(t, e.Check(r))
	for name, mut := range map[string]func(x jevid.Evidence) jevid.Evidence{
		"a second hash":   func(x jevid.Evidence) jevid.Evidence { x.Hashes[1] = x.Hashes[0]; return x },
		"a second header": func(x jevid.Evidence) jevid.Evidence { x.Headers[1] = x.Headers[0]; return x },
		"a signature":     func(x jevid.Evidence) jevid.Evidence { x.Sigs[0] = hexutil.Bytes{1}; return x },
		"a qc":            func(x jevid.Evidence) jevid.Evidence { x.QCs[1] = hexutil.Bytes{1}; return x },
		"another round":   func(x jevid.Evidence) jevid.Evidence { x.Round++; return x },
		"another signer":  func(x jevid.Evidence) jevid.Evidence { x.Validators = []common.Address{s.h.addrs[0]}; return x },
		"two signers":     func(x jevid.Evidence) jevid.Evidence { x.Validators = append(x.Validators, s.h.addrs[0]); return x },
		"no header":       func(x jevid.Evidence) jevid.Evidence { x.Headers[0] = nil; return x },
		"another hash":    func(x jevid.Evidence) jevid.Evidence { x.Hashes[0] = common.Hash{1}; return x },
	} {
		m := mut(*e)
		assert.Error(t, m.Check(r), name)
	}
	// the default codec (Jolteon) has no such kind
	assert.Error(t, e.Check(jevid.Resolver{Of: r.Of, After: r.After}))
	// a window the checker does not have is not proof
	assert.Error(t, e.Check(jevid.Resolver{Codec: EvidenceCodec, After: r.After, Of: func(common.Hash) (jevid.Window, bool) { return jevid.Window{}, false }}))
}

// The core looks at four proposals of a round at most.
func TestBadProposalBudget(t *testing.T) {
	s, store, blocks := badScene(t, false)
	good := s.block(blocks[1], 3, s.qc(blocks[1], 2, s.quorum()...), nil)
	s.c.mu.Lock()
	for i := 0; i < 10; i++ {
		s.c.sawBadProposalLocked(good, errRoundRule) // it does not hold as a proof: Check refuses it
	}
	n := s.c.badChecks[3]
	s.c.mu.Unlock()
	assert.Equal(t, badBudget, n)
	assert.Empty(t, store.All())
	// the tables are pruned with the rounds
	s.c.mu.Lock()
	s.c.pruneEvidenceLocked(3 + evidenceRounds + 2)
	left := len(s.c.badChecks)
	s.c.mu.Unlock()
	assert.Zero(t, left)
}

// A bad proposal is kept once for a leader and a round, however many times it comes.
func TestBadProposalKeptOnce(t *testing.T) {
	s, store, blocks := badScene(t, false)
	b := s.block(blocks[1], 3, broken(s.qc(blocks[1], 2, s.quorum()...)), nil)
	s.propose(b)
	s.propose(s.block(blocks[1], 3, s.qc(blocks[0], 1, s.quorum()...), nil)) // another bad block of the same round: a proposal pair too
	kinds := map[string]int{}
	for _, e := range store.All() {
		kinds[e.Kind]++
	}
	assert.Equal(t, 1, kinds[jevid.KindBadProposal])
}

// The check of a bad proposal never says "bad" of a header which the rules of the header accept: every variant of QC, TC and round on
// the same parent, sealed by the leader of its round, goes through badProof and through verifyHeader.
func TestBadProposalAgreesWithTheHeaderRules(t *testing.T) {
	for _, bls := range []bool{false, true} {
		s, _, blocks := badScene(t, bls)
		high := s.qcOf(blocks[1], 2, s.quorum()...)
		tcOf := func(round uint64, hq *types.FastHotStuffQC, r2 uint64) *types.FastHotStuffTC {
			ent := map[int]uint64{0: r2, 1: r2, 2: r2}
			if bls {
				return s.tcBLS(round, hq, ent)
			}
			return s.tc(round, hq, ent)
		}
		short := func() *types.FastHotStuffQC {
			if bls {
				return s.qcBLS(blocks[1], 2, 0, 1)
			}
			return s.qc(blocks[1], 2, 0, 1)
		}
		qcs := map[string]*types.FastHotStuffQC{
			"good": high, "broken": broken(high), "short": short(), "below": s.qcOf(blocks[0], 1, s.quorum()...),
		}
		tcs := map[string]*types.FastHotStuffTC{
			"none": nil, "good": tcOf(3, high, 2), "tc4": tcOf(4, high, 2), "brokenQC": tcOf(3, broken(high), 2),
		}
		rounds := []uint64{3, 4, 5}
		chain := stubChain{h: s.h.hosts[0]}
		var bad, refused, valid int
		for qn, qc := range qcs {
			for tn, tc := range tcs {
				for _, r := range rounds {
					name := qn + "/" + tn
					h := s.block(blocks[1], r, qc, tc).Header()
					got, err := badProof(h, s.c.resolver())
					verr := s.h.hosts[0].b.verifyHeader(chain, h, nil)
					if err == nil && got {
						bad++
						assert.Error(t, verr, "badProof says bad of a header which verifyHeader accepts: %s round %d (bls %v)", name, r, bls)
					}
					if verr != nil {
						refused++
					} else {
						valid++
						assert.False(t, got, "a header which holds: %s round %d (bls %v)", name, r, bls)
					}
				}
			}
		}
		assert.Greater(t, bad, 10, "the variants reach the rules")
		assert.Greater(t, valid, 0, "and some of them hold")
		t.Logf("bls %v: %d bad, %d refused by verifyHeader, %d accepted", bls, bad, refused, valid)
	}
}

// Junk is never evidence, and Check does not panic on it: any kind, any bytes in any field.
func FuzzEvidenceCheck(f *testing.F) {
	f.Add(uint8(0), uint64(3), []byte{1}, []byte{2}, []byte{3})
	f.Add(uint8(3), uint64(1), []byte{0xc0}, []byte{}, []byte{0xc0})
	f.Fuzz(func(t *testing.T, kind uint8, round uint64, a, b, c []byte) {
		kinds := []string{jevid.KindProposal, jevid.KindVote, jevid.KindCertificate, jevid.KindBadProposal, "other"}
		h, hs := common.BytesToHash(a), common.BytesToHash(b)
		e := &jevid.Evidence{Kind: kinds[int(kind)%len(kinds)], Round: round, Validators: []common.Address{common.BytesToAddress(c)},
			Hashes: [2]common.Hash{h, hs}, Headers: [2]hexutil.Bytes{a, b}, Sigs: [2]hexutil.Bytes{b, c}, QCs: [2]hexutil.Bytes{c, a}}
		w := jevid.Window{Has: func(common.Address) bool { return true }, Leader: func(uint64) common.Address { return common.BytesToAddress(c) }}
		r := jevid.Resolver{Codec: EvidenceCodec,
			Of:    func(common.Hash) (jevid.Window, bool) { return w, true },
			After: func(common.Hash) (jevid.Window, bool) { return w, true }}
		if err := e.Check(r); err == nil {
			t.Fatalf("junk is evidence: %+v", e)
		}
	})
}

// The rule of the round of a proposal is the one of the header in the core as well: with a TC attached the round follows the TC, not the
// QC. The header rules are off here, so only the core's own rule keeps the vote back (a proposal which StoreBlock would refuse is not
// voted for before it is stored either).
func TestNoVoteWhenTheRoundFollowsTheQCAndATCIsAttached(t *testing.T) {
	s, _, blocks := badScene(t, false)
	s.rec.noVerify = true
	high := s.qc(blocks[1], 2, s.quorum()...)
	old := s.tc(1, s.qc(s.h.genesis, 0), map[int]uint64{0: 0, 1: 0, 2: 0}) // a TC of round 1: it does not lead to round 3
	s.propose(s.block(blocks[1], 3, high, old))
	assert.Equal(t, uint64(2), s.lastVote(), "no vote for round 3 after the QC of round 2, with the TC of round 1")
	s.propose(s.block(blocks[1], 3, high, nil))
	assert.Equal(t, uint64(3), s.lastVote(), "the same block without the TC is voted for")
}

// An honest leader is never made to seal a block of a round which does not follow: Propose refuses it (it would be a proof against it).
func TestProposeRefusesARoundWhichDoesNotFollow(t *testing.T) {
	s, _, blocks := badScene(t, false)
	qc2 := s.qc(blocks[1], 2, s.quorum()...)
	s.c.mu.Lock()
	s.c.round = 4 // the core leads round 4, and its highest QC is the one of round 2: no TC, the round does not follow the QC
	s.c.qcHigh = qc2
	s.c.mu.Unlock()
	require.Equal(t, s.h.addrs[0], s.c.leader(4))
	assert.Error(t, s.c.Propose(s.block(blocks[1], 4, qc2, nil)))
	assert.Error(t, s.c.Propose(s.block(blocks[1], 3, qc2, nil)), "round 3 would follow, but it is not the round of the core")
}

// A vote which is not signed asks for no block, and it uses no more than its place in the budget of the round.
func TestEvidenceUnsignedVoteAsksForNothing(t *testing.T) {
	s, store := newEvScene(t, 4, false)
	blocks := s.upTo(2)
	require.Empty(t, store.All())
	// validator 0 (the core) leads the rounds after round 3; it needs a vote counted in a round to compare with: the QC of round 2 was
	// made by the core as the leader of round 3? use the round the core counts
	s.c.mu.Lock()
	round := s.c.round
	s.c.voted[round] = map[common.Address]*ballot{s.h.addrs[1]: {hash: blocks[1].Hash(), sig: []byte{1}}}
	s.c.mu.Unlock()
	before := len(s.rec.take(msgGetBlock))
	_ = before
	junk := &voteMsg{Round: round, Hash: common.Hash{9}, Sig: make([]byte, 65), Signer: common.Address{}}
	s.c.mu.Lock()
	s.c.in = &inbound{from: s.h.addrs[2], payload: []byte{0}}
	s.c.sawVoteLocked(s.h.addrs[2], junk, mustWin(t, s))
	s.c.in = nil
	asked := len(s.c.wanted)
	s.c.mu.Unlock()
	assert.Zero(t, asked, "an unsigned vote asked for a block")
}

func mustWin(t *testing.T, s *scene) *Win {
	w, ok := s.c.wins.Of(s.h.genesis.Hash())
	require.True(t, ok)
	return w
}
