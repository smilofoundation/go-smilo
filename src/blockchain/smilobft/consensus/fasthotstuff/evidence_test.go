package fasthotstuff

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/jevid"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethdb/memorydb"
)

// ---------------------------------------------------------------------------------------------------------------------
// Evidence: what the core keeps when a validator signs two things where one is allowed (consensus/jevid).

func newStore() *jevid.Store {
	return jevid.NewStore(memorydb.New(), []byte("test-evidence"), log.New())
}

func newEvScene(t *testing.T, n int, bls bool, opts ...func(*Config)) (*scene, *jevid.Store) {
	store := newStore()
	var s *scene
	if bls {
		s = newSceneBLS(t, n, false)
	} else {
		s = newScene(t, n)
	}
	s.c.cfg.Evidence = store
	for _, o := range opts {
		o(&s.c.cfg)
	}
	return s, store
}

func (s *scene) sorted(idx ...int) []common.Address {
	var out []common.Address
	for _, i := range idx {
		out = append(out, s.h.addrs[i])
	}
	return jevid.Both(out, out)
}

// the evidence the store has, and each of it must check against the windows of the core
func (s *scene) kept(store *jevid.Store) []*jevid.Evidence {
	all := store.All()
	for _, e := range all {
		assert.NoError(s.t, e.Check(s.c.resolver()), e.Kind)
	}
	return all
}

// qcOf is a QC of the block in the form of the chain.
func (s *scene) qcOf(b *types.Block, round uint64, who ...int) *types.FastHotStuffQC {
	if s.c.certs.BLS() {
		return s.qcBLS(b, round, who...)
	}
	return s.qc(b, round, who...)
}

// a chain of blocks through the core up to the round, each with the QC of a quorum; the core votes for them
func (s *scene) upTo(round uint64) []*types.Block {
	var out []*types.Block
	parent := s.h.genesis
	for r := uint64(1); r <= round; r++ {
		parent = s.block(parent, r, s.qcOf(parent, r-1, s.quorum()...), nil)
		s.propose(parent)
		out = append(out, parent)
	}
	return out
}

func TestEvidenceTwoProposalsOfARound(t *testing.T) {
	s, store := newEvScene(t, 4, false)
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	assert.Empty(t, store.All(), "one proposal is nothing")
	s.propose(s.reblock(b1, b1.Time()+1))
	all := s.kept(store)
	require.Len(t, all, 1)
	assert.Equal(t, jevid.KindProposal, all[0].Kind)
	assert.Equal(t, uint64(1), all[0].Round)
	assert.Equal(t, []common.Address{s.h.addrs[1]}, all[0].Validators, "the leader of round 1 is validator 1")

	// the same pair again is the same evidence
	s.propose(s.reblock(b1, b1.Time()+2))
	assert.Len(t, store.All(), 1)
}

// The second proposal comes when the QC of the first has moved the round on.
func TestEvidenceSecondProposalOfAnOldRound(t *testing.T) {
	s, store := newEvScene(t, 4, false)
	blocks := s.upTo(3)
	require.Equal(t, uint64(3), s.round())
	require.Empty(t, store.All())
	s.propose(s.reblock(blocks[2], blocks[2].Time()+1)) // round 3, the current one
	assert.Len(t, store.All(), 1)
	s.propose(s.reblock(blocks[1], blocks[1].Time()+1)) // round 2, one round old
	assert.Len(t, s.kept(store), 2)
	s.propose(s.reblock(blocks[0], blocks[0].Time()+1)) // round 1: two rounds old, still compared
	assert.Len(t, store.All(), 3)
}

// The sibling comes as the answer to a request (the next leader asks for the block of a vote it does not have): the leader
// sealed two blocks, and this node saw the first as a proposal.
func TestEvidenceSiblingFetchedAsABlock(t *testing.T) {
	s, store := newEvScene(t, 4, false)
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b1x := s.reblock(b1, b1.Time()+1)
	s.c.mu.Lock()
	s.c.wanted[b1x.Hash()] = s.c.now()
	s.c.mu.Unlock()
	s.feed(1, msgBlock, b1x)
	all := s.kept(store)
	require.Len(t, all, 1)
	assert.Equal(t, jevid.KindProposal, all[0].Kind)
	assert.Equal(t, []common.Address{s.h.addrs[1]}, all[0].Validators)
}

func TestEvidenceNotForWhatAnHonestLeaderDoes(t *testing.T) {
	s, store := newEvScene(t, 4, false)
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	s.propose(b1)

	// a second encoding of the same block: a trailing empty field gives another header hash and the same seal
	h := b1.Header()
	payload := h.Extra[types.BFTExtraVanity:]
	h.Extra = append(append([]byte{}, h.Extra[:types.BFTExtraVanity]...), growListWith(payload, 0xc0)...)
	copied := types.NewBlockWithHeader(h)
	require.NotEqual(t, b1.Hash(), copied.Hash())
	s.propose(copied)
	assert.Empty(t, store.All(), "the same block in another encoding is not a second block")

	// the same validator proposes in another round: nothing to compare (validator 1 leads round 5 too)
	b2 := s.block(b1, 2, s.qc(b1, 1, s.quorum()...), nil)
	s.propose(b2)
	b5 := s.block(b2, 5, s.qc(b2, 2, s.quorum()...), s.tc(4, s.qc(b2, 2, s.quorum()...), map[int]uint64{1: 2, 2: 2, 3: 2}))
	s.propose(b5)
	assert.Empty(t, store.All())
}

// A validator which is not the leader of the round and seals two blocks of it makes no evidence (its blocks are refused anyway:
// nobody is accused of what the rules already refuse). The blocks come as old ones, which only the evidence looks at.
func TestEvidenceNeedsTheLeaderOfTheRound(t *testing.T) {
	s, store := newEvScene(t, 4, false)
	blocks := s.upTo(3)
	sealedBy := func(i int, tm uint64) *types.Block {
		h := blocks[0].Header() // round 1, whose leader is validator 1
		h.Coinbase, h.Time = s.h.addrs[i], tm
		e, err := types.ExtractFastHotStuffExtra(h)
		require.NoError(t, err)
		e.Seal = nil
		require.NoError(t, types.SetFastHotStuffExtra(h, e))
		seal, err := types.FastHotStuffSealHash(h)
		require.NoError(t, err)
		e.Seal = signWith(t, s, i, seal)
		require.NoError(t, types.SetFastHotStuffExtra(h, e))
		return types.NewBlockWithHeader(h)
	}
	s.propose(sealedBy(2, 11))
	s.propose(sealedBy(2, 12))
	assert.Empty(t, store.All(), "validator 2 does not lead round 1")
	// the same two blocks sealed by the leader are evidence
	s.propose(sealedBy(1, 11))
	s.propose(sealedBy(1, 12))
	all := s.kept(store)
	require.Len(t, all, 1)
	assert.Equal(t, []common.Address{s.h.addrs[1]}, all[0].Validators)
}

func TestEvidenceTwoVotesOfARound(t *testing.T) {
	for _, bls := range []bool{false, true} {
		s, store := newEvScene(t, 4, bls)
		blocks := s.upTo(3) // the core leads round 4: it counts the votes of round 3
		b3 := blocks[2]
		b3x := s.reblock(b3, b3.Time()+1)
		require.NoError(t, s.rec.StoreBlock(b3x))
		s.vote(1, 3, b3)
		assert.Empty(t, store.All())
		s.vote(1, 3, b3) // the same vote again
		assert.Empty(t, store.All(), "bls=%v: a vote sent twice is not a second vote", bls)
		s.vote(1, 3, b3x)
		all := s.kept(store)
		require.Len(t, all, 1, "bls=%v", bls)
		assert.Equal(t, jevid.KindVote, all[0].Kind)
		assert.Equal(t, []common.Address{s.h.addrs[1]}, all[0].Validators)
	}
}

// A second vote which comes when the QC of the round exists is compared too, while the round is kept.
func TestEvidenceSecondVoteAfterTheQC(t *testing.T) {
	for _, bls := range []bool{false, true} {
		s, store := newEvScene(t, 4, bls)
		blocks := s.upTo(3)
		b3 := blocks[2]
		b3x := s.reblock(b3, b3.Time()+1)
		require.NoError(t, s.rec.StoreBlock(b3x))
		s.vote(1, 3, b3)
		s.vote(2, 3, b3)
		s.vote(3, 3, b3)
		s.vote(2, 3, b3x)
		all := s.kept(store)
		require.Len(t, all, 1, "bls=%v", bls)
		assert.Equal(t, []common.Address{s.h.addrs[2]}, all[0].Validators)
	}
}

// A vote for a block the node does not have, of the wrong round, or in the name of another validator, makes no evidence and
// does not stop the real one.
func TestEvidenceVoteFilters(t *testing.T) {
	s, store := newEvScene(t, 4, true, func(c *Config) { c.Relay = true })
	blocks := s.upTo(3)
	b3 := blocks[2]
	b3x := s.reblock(b3, b3.Time()+1)
	require.NoError(t, s.rec.StoreBlock(b3x))
	s.vote(1, 3, b3)
	// a block this node does not have
	unknown := s.reblock(b3, b3.Time()+2)
	s.vote(1, 3, unknown)
	// a vote for a stored block of another round
	s.vote(1, 3, blocks[0])
	// junk in the name of validator 1 for the real second block (relay: any peer can send it)
	junk := s.voteBLS(2, 3, b3x.Hash())
	junk.Signer = s.h.addrs[1]
	s.feed(2, msgVote, junk)
	assert.Empty(t, store.All())
	s.vote(1, 3, b3x)
	require.Len(t, s.kept(store), 1, "the junk did not use the check of validator 1")
}

// The vote of a validator which is not in the quorum comes after the QC of the round exists: it is not counted, and still it is
// the first vote of the validator, which a second one is compared with (the faulty validator is the one which votes last).
func TestEvidenceVotesAfterTheQC(t *testing.T) {
	for _, bls := range []bool{false, true} {
		s, store := newEvScene(t, 7, bls)
		r := s.roundBeforeMine()
		blocks := s.upTo(r)
		b := blocks[r-1]
		bx := s.reblock(b, b.Time()+1)
		require.NoError(t, s.rec.StoreBlock(bx))
		for i := 1; i <= 5; i++ {
			s.vote(i, r, b)
		}
		require.Equal(t, r, s.c.Snapshot().QCHigh.Round, "bls=%v: the five votes made the QC", bls)
		s.vote(6, r, b) // late: not counted
		assert.Empty(t, store.All())
		s.vote(6, r, bx)
		all := s.kept(store)
		require.Len(t, all, 1, "bls=%v", bls)
		assert.Equal(t, jevid.KindVote, all[0].Kind)
		assert.Equal(t, []common.Address{s.h.addrs[6]}, all[0].Validators)
	}
}

// The second block of a vote is not stored (the node did not vote for it): the vote is parked, the block asked for, and the
// evidence is made when it comes.
func TestEvidenceSecondBlockOfAVoteIsAskedFor(t *testing.T) {
	for _, bls := range []bool{false, true} {
		s, store := newEvScene(t, 4, bls)
		r := s.roundBeforeMine()
		blocks := s.upTo(r)
		b := blocks[r-1]
		bx := s.reblock(b, b.Time()+1)
		s.vote(1, r, b)
		s.rec.take(msgGetBlock)
		s.vote(1, r, bx)
		assert.Empty(t, store.All(), "bls=%v: the block is not here", bls)
		assert.NotEmpty(t, s.rec.take(msgGetBlock), "bls=%v: the block was asked for", bls)
		s.c.mu.Lock()
		s.c.wanted[bx.Hash()] = s.c.now()
		s.c.mu.Unlock()
		s.feed(1, msgBlock, bx)
		// the block is also the second block of its leader: the proposal evidence comes with the vote evidence
		kinds := map[string][]common.Address{}
		for _, e := range s.kept(store) {
			kinds[e.Kind] = e.Validators
		}
		assert.Equal(t, []common.Address{s.h.addrs[1]}, kinds[jevid.KindVote], "bls=%v", bls)
		assert.Len(t, kinds, 2, "bls=%v: a proposal and a vote", bls)
	}
}

// Votes after the QC cost a check each: a peer which sends many with signatures which do not hold is stopped by the budget of
// the round, and the vote of the validator which did sign is not lost for the budget (it is the first one).
func TestEvidenceLateVotesHaveABudget(t *testing.T) {
	for _, bls := range []bool{false, true} {
		s, store := newEvScene(t, 7, bls)
		r := s.roundBeforeMine()
		b := s.upTo(r)[r-1]
		for i := 1; i <= 5; i++ {
			s.vote(i, r, b)
		}
		require.Equal(t, r, s.c.Snapshot().QCHigh.Round)
		for k := 0; k < 3*altBudget; k++ {
			junk := &voteMsg{Round: r, Hash: b.Hash(), Sig: bytes.Repeat([]byte{byte(k + 1)}, 65)}
			if bls {
				junk = s.voteBLS(6, r, b.Hash())
				junk.Sig = append([]byte{}, junk.Sig...)
				junk.Sig[len(junk.Sig)-1] ^= byte(k + 1)
			}
			s.feed(5, msgVote, junk)
		}
		s.c.mu.Lock()
		spent, other := s.c.lateChecks[r], s.c.altChecks[r]
		s.c.mu.Unlock()
		assert.LessOrEqual(t, spent, altBudget+s.c.n, "bls=%v", bls)
		assert.Greater(t, spent, 0, "bls=%v: the junk was looked at", bls)
		assert.Zero(t, other, "bls=%v: late votes do not use the budget of the second votes", bls)
		assert.Empty(t, store.All())
	}
}

// A peer which sends many second votes with signatures which do not hold is stopped by the budget of the round.
func TestEvidenceSecondVotesHaveABudget(t *testing.T) {
	for _, bls := range []bool{false, true} {
		s, store := newEvScene(t, 4, bls, func(c *Config) { c.Relay = true }) // a peer may send the vote of another validator
		r := s.roundBeforeMine()
		blocks := s.upTo(r)
		b := blocks[r-1]
		bx := s.reblock(b, b.Time()+1)
		require.NoError(t, s.rec.StoreBlock(bx))
		s.vote(1, r, b)
		for k := 0; k < 3*altBudget; k++ {
			junk := &voteMsg{Round: r, Hash: bx.Hash(), Sig: bytes.Repeat([]byte{byte(k + 1)}, 65)}
			if bls {
				junk = s.voteBLS(1, r, bx.Hash())
				junk.Sig = append([]byte{}, junk.Sig...)
				junk.Sig[len(junk.Sig)-1] ^= byte(k + 1)
			}
			s.feed(2, msgVote, junk)
		}
		s.c.mu.Lock()
		spent := s.c.altChecks[r]
		s.c.mu.Unlock()
		assert.Greater(t, spent, 0, "bls=%v: the junk was looked at", bls)
		assert.LessOrEqual(t, spent, altBudget, "bls=%v", bls)
		assert.Empty(t, store.All())
	}
}

// A vote which names a validator which is not the peer it came from is not looked at without the relay: no check is spent on it.
func TestEvidenceVoteOfAnotherPeerIsNotChecked(t *testing.T) {
	s, store := newEvScene(t, 4, true)
	r := s.roundBeforeMine()
	b := s.upTo(r)[r-1]
	bx := s.reblock(b, b.Time()+1)
	require.NoError(t, s.rec.StoreBlock(bx))
	s.vote(1, r, b)
	for k := 0; k < 10; k++ {
		junk := s.voteBLS(1, r, bx.Hash()) // the real second vote of validator 1, but sent by validator 2
		s.feed(2, msgVote, junk)
	}
	s.c.mu.Lock()
	spent := s.c.altChecks[r]
	s.c.mu.Unlock()
	assert.Zero(t, spent, "the peer is not the validator which signed")
	assert.Empty(t, store.All())
	s.vote(1, r, bx) // from the validator itself
	assert.Len(t, s.kept(store), 1)
}

// Proposals of rounds which are no longer compared leave nothing in the tables, and the counters of the budgets go with the rounds.
func TestEvidenceOldRoundsLeaveNothing(t *testing.T) {
	s, _ := newEvScene(t, 4, false)
	s.c.mu.Lock()
	s.c.altChecks[1], s.c.lateChecks[1] = 5, 5
	s.c.mu.Unlock()
	blocks := s.upTo(9)
	s.c.mu.Lock()
	s.c.props = map[propKey]*sealedProp{} // only what the old proposal below adds is looked at
	s.c.mu.Unlock()
	s.propose(s.reblock(blocks[0], blocks[0].Time()+1)) // round 1 of a core in round 9
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	for k := range s.c.props {
		assert.GreaterOrEqual(t, k.round+evidenceRounds, s.c.round, "a proposal of round %d is kept in round %d", k.round, s.c.round)
	}
	assert.Empty(t, s.c.altChecks[1])
	assert.Empty(t, s.c.lateChecks[1])
}

func TestEvidenceTwoQCsOfARound(t *testing.T) {
	for _, bls := range []bool{false, true} {
		s, store := newEvScene(t, 4, bls)
		blocks := s.upTo(2)
		b2 := blocks[1]
		b2x := s.reblock(b2, b2.Time()+1)
		require.NoError(t, s.rec.StoreBlock(b2x))
		qcOf := func(b *types.Block, who ...int) *types.FastHotStuffQC { return s.qcOf(b, 2, who...) }
		// the first QC of round 2 is the one the proposals of round 3 carry
		b3 := s.block(b2, 3, qcOf(b2, 1, 2, 3), nil)
		s.propose(b3)
		assert.Empty(t, store.All())
		// a block of round 3 on the other block of round 2, with a QC signed by validators 0, 1, 2
		b3x := s.block(b2x, 3, qcOf(b2x, 0, 1, 2), nil)
		s.propose(b3x)
		all := s.kept(store)
		var certs []*jevid.Evidence
		for _, e := range all {
			if e.Kind == jevid.KindCertificate {
				certs = append(certs, e)
			}
		}
		require.Len(t, certs, 1, "bls=%v", bls)
		assert.Equal(t, s.sorted(1, 2), certs[0].Validators, "the validators in both QCs")
	}
}

func TestEvidenceOffByDefault(t *testing.T) {
	s := newScene(t, 4)
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	s.propose(s.reblock(b1, b1.Time()+1)) // no store: nothing happens, nothing panics
	assert.Nil(t, s.c.cfg.Evidence)
}

// The tables of the evidence are pruned with the rounds.
func TestEvidenceTablesArePruned(t *testing.T) {
	s, _ := newEvScene(t, 4, false)
	s.upTo(8)
	time.Sleep(10 * time.Millisecond)
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	for k := range s.c.props {
		assert.GreaterOrEqual(t, k.round+evidenceRounds+1, s.c.round)
	}
	for r := range s.c.qcs {
		assert.GreaterOrEqual(t, r+qcRounds, s.c.round)
	}
	for r := range s.c.voted {
		assert.GreaterOrEqual(t, r+1, s.c.round)
	}
}

// ---------------------------------------------------------------------------------------------------------------------

// vote gives the core the vote of validator i for the block in the round, in the form of the chain.
func (s *scene) vote(i int, round uint64, b *types.Block) {
	if s.c.certs.BLS() {
		s.feed(i, msgVote, s.voteBLS(i, round, b.Hash()))
		return
	}
	s.feed(i, msgVote, s.voteOf(i, round, b))
}

func signWith(t *testing.T, s *scene, i int, hash common.Hash) []byte {
	sig, err := crypto.Sign(hash.Bytes(), s.h.hosts[i].key)
	require.NoError(t, err)
	return sig
}

// The RPC shows what the store has: [] when there is nothing, the entries as JSON otherwise.
func TestEvidenceRPC(t *testing.T) {
	s, store := newEvScene(t, 4, false)
	b := s.h.hosts[0].b
	api := &API{b: b}
	b.evidence = nil
	got := api.GetEvidence()
	require.NotNil(t, got)
	assert.Empty(t, got)
	b.evidence = store
	got = api.GetEvidence()
	require.NotNil(t, got, "an empty list is [] on the wire, not null")
	assert.Empty(t, got)
	data, err := json.Marshal(got)
	require.NoError(t, err)
	assert.Equal(t, "[]", string(data))

	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	s.propose(s.reblock(b1, b1.Time()+1))
	assert.Len(t, api.GetEvidence(), 1)
	data, err = json.Marshal(api.GetEvidence())
	require.NoError(t, err)
	var back []*jevid.Evidence
	require.NoError(t, json.Unmarshal(data, &back))
	require.Len(t, back, 1)
	assert.NoError(t, back[0].Check(s.c.resolver()))
	assert.Equal(t, jevid.KindProposal, back[0].Kind)
}
