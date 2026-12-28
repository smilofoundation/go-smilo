package monadbft

import (
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/monadcert"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// stubWins is the windows of a host in a test: what a block has is what the test says (default: the window of the genesis for every
// block, unless strict), the blocks which are not on the branch of the final block are cut, and the windows after a block are asked with
// the view of the QC.
type stubWins struct {
	mu     sync.Mutex
	def    *Win
	of     map[common.Hash]*Win
	after  map[afterKey2]*Win
	unk    map[common.Hash]bool // blocks the host does not know
	cut    map[common.Hash]bool // blocks which are not the final block or one of its descendants
	head   *Win
	asked  []afterKey2
	strict bool
}

type afterKey2 struct {
	hash   common.Hash
	qcView uint64
}

func newStubWins(w *Win) *stubWins {
	return &stubWins{def: w, head: w, of: map[common.Hash]*Win{}, after: map[afterKey2]*Win{}, unk: map[common.Hash]bool{}, cut: map[common.Hash]bool{}}
}

func (s *stubWins) Of(h common.Hash) (*Win, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.unk[h] {
		return nil, false
	}
	if w, ok := s.of[h]; ok {
		return w, true
	}
	return s.def, !s.strict
}

func (s *stubWins) After(h common.Hash, qcView uint64) (*Win, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, afterKey2{h, qcView})
	if s.unk[h] {
		return nil, false
	}
	if w, ok := s.after[afterKey2{h, qcView}]; ok {
		return w, true
	}
	return s.def, !s.strict
}

func (s *stubWins) Head() *Win {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.head
}

func (s *stubWins) Descends(h common.Hash) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.cut[h]
}

func (s *stubWins) unknown(h common.Hash, on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.unk[h] = on
}

func (s *stubWins) setAfter(h common.Hash, qcView uint64, w *Win) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.after[afterKey2{h, qcView}] = w
}

func (s *stubWins) setOf(h common.Hash, w *Win) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.of[h] = w
}

// winHost is the recorder with windows: the core takes them from the host.
type winHost struct {
	*recorder
	*stubWins
}

// winOf is a window of lists of the validators (indexes of the network), the first list in effect, in the form of the scene.
func winOf(t *testing.T, s *scene, lists ...[]int) *Win {
	var ls [][]common.Address
	for _, l := range lists {
		var as []common.Address
		for _, i := range l {
			as = append(as, s.h.addrs[i])
		}
		ls = append(ls, as)
	}
	chain := types.MonadChain{Validators: ls[0], Genesis: s.h.genesis.Hash()}
	if len(ls) > 1 {
		chain.Lists = ls
	}
	w := &Win{Chain: chain}
	if s.bls {
		keys := map[common.Address][]byte{}
		for a, k := range s.h.cfg.BLSKeys {
			keys[a] = k.Key
		}
		certs, err := monadcert.NewWindow(ls, func(a common.Address) []byte { return keys[a] }, s.h.genesis.Hash(), testChainConfig.ChainID, s.h.addrs[0], s.h.secrets[0])
		require.NoError(t, err)
		w.Certs, w.Chain.Certs = certs, certs
	}
	return w
}

// newWinScene is a network of n validators with the core of validator 0 on the windows of the stub: first, every block has the window w.
func newWinScene(t *testing.T, n int, bls bool, w func(s *scene) *Win) (*scene, *stubWins) {
	h := newNetworkOf(t, n, bls)
	h.hosts[0].noVerify = true // the header rules are not what is tested here
	rec := &recorder{fakeHost: h.hosts[0]}
	s := &scene{t: t, h: h, rec: rec, bls: bls}
	win := w(s)
	stub := newStubWins(win)
	host := &winHost{recorder: rec, stubWins: stub}
	cfg := Config{RoundTimeout: time.Hour}
	if bls {
		cfg.Certs = h.certs[0]
	}
	c := NewCore(host, cfg)
	require.NoError(t, c.Start(h.genesis))
	t.Cleanup(c.Stop)
	s.c = c
	s.mc = types.MonadChain{Validators: h.addrs, Genesis: h.genesis.Hash()}
	return s, stub
}

var (
	oldList = []int{0, 1, 2, 3}
	newList = []int{0, 1, 2, 3, 4}
)

// blockBy is the block of the view on the parent which the validator made, with the QC.
func (s *scene) blockBy(leader int, parent *types.Block, view uint64, qc *types.MonadQC) *types.Block {
	header := &types.Header{ParentHash: parent.Hash(), Number: new(big.Int).Add(parent.Number(), big.NewInt(1)), GasLimit: parent.GasLimit(), Root: parent.Root(),
		Coinbase: s.h.addrs[leader], MixDigest: types.MonadDigest, TxHash: types.EmptyTxsHash, Difficulty: big.NewInt(1), UncleHash: nilUncleHash, Time: parent.Time(),
		Extra: make([]byte, types.BFTExtraVanity)}
	extra := &types.MonadExtra{BlockView: view, QC: qc}
	require.NoError(s.t, types.SetMonadExtra(header, extra))
	hash, err := types.MonadSealHash(header)
	require.NoError(s.t, err)
	extra.Seal, err = crypto.Sign(hash.Bytes(), s.key(leader))
	require.NoError(s.t, err)
	require.NoError(s.t, types.SetMonadExtra(header, extra))
	return types.NewBlockWithHeader(header)
}

func (s *scene) proposalBy(leader int, b *types.Block, view uint64, tc *types.MonadTC, nec *types.MonadNEC) *proposalMsg {
	id := types.MonadProposalID(b.Hash(), view)
	sig, err := crypto.Sign(id.Bytes(), s.key(leader))
	require.NoError(s.t, err)
	p := &proposalMsg{View: view, Block: b, Sig: sig, TC: tc, NEC: nec}
	if tc != nil || nec != nil { // the leader binds what it attaches
		th, nh := types.MonadAttachmentHashes(tc, nec)
		p.Bind, err = crypto.Sign(types.MonadBindHash(id, th, nh).Bytes(), s.key(leader))
		require.NoError(s.t, err)
	}
	return p
}

func (s *scene) voteMsgs(view uint64, hash common.Hash, from ...int) []*voteMsg {
	var out []*voteMsg
	for _, i := range from {
		out = append(out, s.voteMsg(i, view, hash))
	}
	return out
}

// While a change is pending a certificate needs a quorum in the list in effect and in the pending list: three of four is not enough for
// five (a quorum of five is four), and four of the five (three of the old list) is.
func TestWindowQCNeedsEveryList(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, _ := newWinScene(t, 5, bls, func(s *scene) *Win { return winOf(t, s, oldList, newList) })
		// four validators are in effect and validator 0 leads the view 4, so it counts the votes of the view 3
		hash := common.Hash{4}
		for _, v := range s.voteMsgs(3, hash, 1, 2, 3) {
			s.deliver(1, msgVote, v) // the sender is not the signer: refused, so this is not a count
		}
		for i, v := range s.voteMsgs(3, hash, 1, 2, 3) {
			s.deliver(i+1, msgVote, v)
		}
		assert.Zero(t, s.c.Snapshot().HighQC.View, "three of the old four, and none of the fifth: the new list has no quorum")
		s.deliver(4, msgVote, s.voteMsg(4, 3, hash))
		assert.Equal(t, uint64(3), s.c.Snapshot().HighQC.View, "four of five, three of the old four: a quorum of both")
		assert.Equal(t, hash, s.c.Snapshot().HighQC.BlockHash)
	})
}

// A quorum of the list in effect is needed too, whatever the count: seven validators, the list in effect has four of them (a quorum is three)
// and the list pending all seven (five). Five votes of which two are of the list in effect are five of seven and no quorum of four.
func TestWindowQCNeedsAQuorumOfTheListInEffectToo(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, _ := newWinScene(t, 7, bls, func(s *scene) *Win { return winOf(t, s, oldList, []int{0, 1, 2, 3, 4, 5, 6}) })
		hash := common.Hash{3}
		for _, i := range []int{1, 2, 4, 5, 6} {
			s.deliver(i, msgVote, s.voteMsg(i, 3, hash))
		}
		assert.Zero(t, s.c.Snapshot().HighQC.View, "five of seven, two of the four in effect: not a quorum of the list in effect")
		s.deliver(3, msgVote, s.voteMsg(3, 3, hash))
		assert.Equal(t, uint64(3), s.c.Snapshot().HighQC.View, "three of the four in effect and five of seven")
	})
}

// The voters are the validators of the window of the voted block, and the leader the one of the window after it: a validator which is not in
// the window counts for nothing.
func TestWindowVoteOfAValidatorOutsideTheWindow(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, stub := newWinScene(t, 5, bls, func(s *scene) *Win { return winOf(t, s, oldList) })
		stub.head = winOf(t, s, newList) // this node talks to the fifth, the window of the voted block does not have it
		hash := common.Hash{4}
		for _, i := range []int{1, 2, 4} {
			_ = s.try(i, msgVote, s.voteMsg(i, 3, hash))
		}
		assert.Zero(t, s.c.Snapshot().HighQC.View, "the fifth is not in the window: two of four are no quorum")
		s.deliver(3, msgVote, s.voteMsg(3, 3, hash))
		qc := s.c.Snapshot().HighQC
		assert.Equal(t, uint64(3), qc.View)
		assert.NoError(t, s.c.chain.VerifyQC(qc), "the QC holds by the window: the vote of the fifth is not in it")
		if !bls {
			assert.Len(t, qc.Sigs, 3, "the three votes of the window")
		}
	})
}

// A vote for a block which this node does not have is kept, and counted when the block is there (the votes can come before the proposal).
func TestWindowVotesBeforeTheBlockAreCounted(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, stub := newWinScene(t, 5, bls, func(s *scene) *Win { return winOf(t, s, newList) })
		hp := s.happy(4)
		for _, p := range hp.props[:3] {
			s.propose(p)
		}
		b4 := hp.blocks[4]
		stub.unknown(b4.Hash(), true)
		// validator 0 leads the view 5: it counts the votes of the view 4, which come before the proposal of the view 4
		for _, i := range []int{1, 2, 3, 4} {
			s.deliver(i, msgVote, s.voteMsg(i, 4, b4.Hash()))
		}
		assert.Equal(t, uint64(2), s.c.Snapshot().HighQC.View, "the window of the block is not known: nothing is counted")
		assert.Equal(t, 4, s.c.earlyN, "the votes wait")
		stub.unknown(b4.Hash(), false)
		s.propose(hp.props[3])
		assert.Zero(t, s.c.earlyN, "the votes are no longer waiting")
		assert.Equal(t, uint64(4), s.c.Snapshot().HighQC.View, "and they made the QC of the block")
	})
}

// A proposal whose parent this node does not have waits (nothing of it can be judged: the leader and the quorums are the ones of the window
// of the parent), with a share of the table for each validator; the parent which comes lets it through.
func TestWindowProposalWaitsForItsParent(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, _ := newWinScene(t, 5, bls, func(s *scene) *Win { return winOf(t, s, oldList, newList) })
		hp := s.happy(2)
		s.deliver(2, msgProposal, hp.props[1]) // view 2 on the block of the view 1, which this node does not have
		assert.Empty(t, s.votes(), "no vote: the parent is not here")
		assert.Len(t, s.c.pending, 1)
		s.deliver(1, msgBlock, hp.blocks[1]) // the parent was asked for
		_ = s.try(1, msgProposal, hp.props[0])
		assert.NotEmpty(t, s.votes(), "the parent is here: the proposal is checked and voted for")
	})
}

// A validator which sends proposals of blocks which do not exist fills its share of the table of the proposals which wait, no more.
func TestWindowJunkProposalsHaveAShare(t *testing.T) {
	s, _ := newWinScene(t, 5, false, func(s *scene) *Win { return winOf(t, s, oldList, newList) })
	junk := func(i int) *proposalMsg {
		// a block of the view 2 on a parent which does not exist, with a QC which is not of it (nothing is checked before the parent is here)
		parent := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(int64(5 + i)), Time: uint64(i), Difficulty: big.NewInt(1), GasLimit: 1})
		qc := &types.MonadQC{View: 1, BlockHash: parent.Hash(), Sigs: [][]byte{{1}}}
		return s.proposal(s.block(parent, 2, qc), 2, nil, nil)
	}
	share := maxPending / (s.c.f() + 1)
	if share < 2 {
		share = 2
	}
	s.rec.take(msgGetBlock)
	for i := 0; i < share; i++ {
		s.deliver(2, msgProposal, junk(i))
	}
	assert.Equal(t, share, len(s.c.pending))
	asked := len(s.rec.take(msgGetBlock))
	assert.Equal(t, share, asked, "a block is asked for each proposal which is kept")
	for i := share; i < 3*maxPending; i++ {
		s.deliver(2, msgProposal, junk(i))
	}
	assert.Equal(t, share, len(s.c.pending), "one validator fills its share and no more")
	assert.Empty(t, s.rec.take(msgGetBlock), "a proposal which is not kept makes no request: junk would cost a message each")
	s.deliver(3, msgProposal, junk(1000))
	assert.Equal(t, share+1, len(s.c.pending), "the share of one validator is not the room of the others")
}

// The leader of a view is the one of the window after the block which the new block extends, with the QC it carries: two windows which
// order the validators differently have two leaders for the same view, and a proposal is taken from the one of its own window.
func TestWindowLeaderFollowsTheAnchor(t *testing.T) {
	s, stub := newWinScene(t, 5, false, func(s *scene) *Win { return winOf(t, s, newList) })
	rotated := winOf(t, s, []int{2, 3, 4, 0, 1})
	genesis := s.h.genesis
	// a block of the view 1 on the genesis carrying the genesis QC: the window after (genesis, QC view 0) is the rotated one: its leader of
	// the view 1 is validator 3
	stub.setAfter(genesis.Hash(), 0, rotated)
	wrong := s.blockBy(1, genesis, 1, s.genesisQC())
	s.deliver(1, msgProposal, s.proposalBy(1, wrong, 1, nil, nil))
	assert.Empty(t, s.votes(), "validator 1 leads the view 1 in the other window")
	right := s.blockBy(3, genesis, 1, s.genesisQC())
	s.deliver(3, msgProposal, s.proposalBy(3, right, 1, nil, nil))
	assert.NotEmpty(t, s.votes(), "the leader of the window after the parent")
	// and Snapshot says the same
	assert.Equal(t, s.h.addrs[3], s.c.leader(1))
}

// The leader of a proposal is the one of the window after its own parent with the QC it carries, not the one after the high QC of this node: a
// node which is behind judges a proposal of a later view by the window of the block it extends.
func TestWindowLeaderOfAProposalIsTheOneOfItsOwnParent(t *testing.T) {
	s, stub := newWinScene(t, 5, false, func(s *scene) *Win { return winOf(t, s, newList) })
	hp := s.happy(5)
	for _, p := range hp.props[:4] {
		s.propose(p)
	}
	// the block of the view 5 extends the one of the view 4 with its QC: the window after it orders the validators another way
	rotated := winOf(t, s, []int{2, 3, 4, 0, 1})
	stub.setAfter(hp.blocks[4].Hash(), 4, rotated)
	s.rec.take(msgVote)
	s.propose(hp.props[4]) // by validator 0 (5 mod 5) of the window of the genesis: not the leader of this one (4 is: index 5 mod 5 = 0 of the rotated list is 2)
	assert.Empty(t, s.votes(), "the leader of the view 5 is another validator in the window after the block of the view 4")
	right := s.blockBy(2, hp.blocks[4], 5, hp.qcs[4])
	s.deliver(2, msgProposal, s.proposalBy(2, right, 5, nil, nil))
	assert.NotEmpty(t, s.votes(), "the leader of that window is taken")
}

// A TC made of the timeouts of the highest QC whose window none of the signers of that QC is in falls back to the QC below, whose window they
// are in. Seven validators (a quorum is five): the QC of the view 2 is held by this validator (which takes it from the timeout of the sixth)
// and by the sixth, and the window after its block is the five others.
func TestWindowTCFallsBackToALowerQC(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		everyone := []int{0, 1, 2, 3, 4, 5, 6}
		s, stub := newWinScene(t, 7, bls, func(s *scene) *Win { return winOf(t, s, everyone) })
		low := s.block(s.h.genesis, 1, s.genesisQC())
		high := s.block(low, 2, s.qc(low, 1, s.quorum()...))
		lowQC, highQC := s.qc(low, 1, s.quorum()...), s.qc(high, 2, s.quorum()...)
		for _, b := range []*types.Block{low, high} {
			s.rec.fakeHost.blocks[b.Hash()] = b
		}
		stub.setAfter(high.Hash(), 2, winOf(t, s, []int{1, 2, 3, 4, 5}))
		// the view 3 failed with a TC of the QC of the view 1; the view 4 times out
		tc3 := s.tcOf(3, map[int][2]uint64{0: {0, 1}, 1: {0, 1}, 2: {0, 1}, 3: {0, 1}, 4: {0, 1}})
		tc3.HighQC = lowQC
		view := uint64(4)
		s.deliver(6, msgTimeout, s.timeout(6, view, nil, highQC, nil, tc3))
		for _, i := range []int{1, 2, 3, 4} {
			s.deliver(i, msgTimeout, s.timeout(i, view, nil, lowQC, nil, tc3))
		}
		require.NotNil(t, s.c.lastTC)
		assert.Equal(t, uint64(3), s.c.lastTC.View, "five timeouts: the highest QC is the one of a window which none of the two which hold it is in, and the QC below has four")
		s.deliver(5, msgTimeout, s.timeout(5, view, nil, lowQC, nil, tc3))
		require.Equal(t, view, s.c.lastTC.View, "a TC is made of the five which the QC of the view 1 allows")
		require.NotNil(t, s.c.lastTC.HighQC)
		assert.Equal(t, uint64(1), s.c.lastTC.HighQC.View)
		assert.NoError(t, s.c.lastTC.Verify(s.c.chain), "and the validators check it by the same windows")
	})
}

// A QC for a block of a branch which the final block is not on is not taken as the high QC, and a proposal which extends such a block is
// not voted for (and the same ones on a branch which is not cut are). The proposal is judged by itself too: this node is in the view of the
// proposal by a TC, so that refusing the QC of the block does not keep it out of the view.
func TestWindowQCOfACutBranchIsNotTaken(t *testing.T) {
	for _, cut := range []bool{true, false} {
		cut := cut
		t.Run(map[bool]string{true: "cut", false: "not cut"}[cut], func(t *testing.T) {
			s, stub := newWinScene(t, 4, false, func(s *scene) *Win { return winOf(t, s, oldList) })
			hp := s.happy(2)
			s.rec.fakeHost.blocks[hp.blocks[1].Hash()] = hp.blocks[1]
			stub.cut[hp.blocks[1].Hash()] = cut
			s.c.mu.Lock()
			s.c.processQCLocked(hp.qcs[1], s.h.addrs[1])
			s.c.mu.Unlock()
			if cut {
				assert.Zero(t, s.c.Snapshot().HighQC.View, "the QC of a cut branch is not the high QC")
			} else {
				assert.Equal(t, uint64(1), s.c.Snapshot().HighQC.View)
			}
			// the view 1 failed, by a TC of the genesis QC: this node is in the view 2 whatever it took of the QC
			tc := s.tcOf(1, map[int][2]uint64{0: {0, 0}, 1: {0, 0}, 2: {0, 0}})
			tc.HighQC = s.genesisQC()
			s.deliver(1, msgTC, tc)
			require.Equal(t, uint64(2), s.view())
			s.rec.take(msgVote)
			s.deliver(2, msgProposal, hp.props[1]) // the block of the view 2 extends the block of the view 1
			if cut {
				assert.Empty(t, s.votes(), "no vote for a block which extends a cut branch")
			} else {
				assert.NotEmpty(t, s.votes(), "a vote for the same block on a branch which is not cut")
			}
		})
	}
}

// The safety file holds certificates of blocks which this node may not have (yet): the validator starts.
func TestWindowSafetyFileWithACertificateOfAnUnknownBlock(t *testing.T) {
	s, stub := newWinScene(t, 4, false, func(s *scene) *Win { return winOf(t, s, oldList) })
	hp := s.happy(2)
	s.c.be.(*winHost).recorder.fakeHost.blocks[hp.blocks[1].Hash()] = hp.blocks[1]
	s.c.be.(*winHost).recorder.fakeHost.blocks[hp.blocks[2].Hash()] = hp.blocks[2]
	s.c.mu.Lock()
	s.c.processQCLocked(hp.qcs[2], s.h.addrs[2])
	s.c.mu.Unlock()
	require.Equal(t, uint64(2), s.c.Snapshot().HighQC.View)
	s.c.Stop()
	stub.unknown(hp.blocks[2].Hash(), true)
	again := NewCore(s.c.be, Config{RoundTimeout: time.Hour})
	require.NoError(t, again.Start(s.h.genesis), "a certificate of a block which the window cannot be found for does not stop a validator which wrote it")
	t.Cleanup(again.Stop)
	assert.Equal(t, uint64(2), again.Snapshot().HighQC.View)
}

// A certificate which cannot be judged because its block is unknown asks the validator which sent it for the block.
func TestWindowCertificateOfAnUnknownBlockAsksForTheBlock(t *testing.T) {
	s, stub := newWinScene(t, 4, false, func(s *scene) *Win { return winOf(t, s, oldList) })
	stub.strict = true
	hp := s.happy(1)
	stub.setOf(s.h.genesis.Hash(), winOf(t, s, oldList))
	err := s.c.verifyQC(hp.qcs[1])
	assert.Error(t, err, "the window of the block is not known")
	assert.Contains(t, s.c.wanted, hp.blocks[1].Hash(), "the block is asked for")
}

// The no-endorsers are the validators of the window after the parent of the block of the high tip (the window of a block which extends it
// with the QC of the tip): the no-endorsement of a validator which is not in it counts for nothing, and the NEC which the others make holds by
// that window.
func TestWindowNECIsMadeByTheWindowAfterTheParentOfTheTip(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, stub := newWinScene(t, 5, bls, func(s *scene) *Win { return winOf(t, s, []int{0, 1, 2, 3, 4}) })
		hp := s.happy(3)
		s.propose(hp.props[0])
		s.propose(hp.props[1]) // this validator never saw the block of the view 3
		s.votes()
		// a block which extends the block of the view 2 with its QC is judged by the validators 0 to 3 (3 leads the view 3, 0 the view 4): the fifth
		// was voted out there
		stub.setAfter(hp.blocks[2].Hash(), 2, winOf(t, s, []int{0, 1, 2, 3}))
		s.tipTimeouts(3, s.tip(hp.props[2]), hp.qcs[2], 1, 2, 3)
		require.Equal(t, uint64(4), s.view())
		ne := func(i int) *neMsg { return s.neMsg(i, 4, 2) }
		s.deliver(4, msgNE, ne(4))
		s.deliver(1, msgNE, ne(1))
		assert.Nil(t, s.c.Snapshot().Need, "the no-endorsement of the validator which is not in the window is no help: two of four are no quorum of three")
		s.deliver(2, msgNE, ne(2))
		need := s.c.Snapshot().Need
		require.NotNil(t, need, "this validator's own, and the ones of 1 and 2: a quorum of the four")
		require.NotNil(t, need.NEC)
		assert.NoError(t, s.c.chain.VerifyNECAfter(need.NEC, hp.blocks[2].Hash()), "the NEC holds by the window after the parent of the tip")
		b := s.blockBy(0, hp.blocks[2], 4, need.QC)
		assert.NoError(t, s.c.verifyTip(tipOf(s.proposalBy(0, b, 4, need.TC, need.NEC))), "and the tip made with it")
	})
}

// With a relay the votes of several validators come through one peer. Without BLS keys a vote does not name its signer, so the votes which
// wait for their block are told apart by their signature, and all of them count when the block is there; and a vote which waited is not
// passed on as if it were the proposal which made it ready.
func TestWindowRelayedVotesBeforeTheBlockAreAllCounted(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s, stub := newWinScene(t, 5, bls, func(s *scene) *Win { return winOf(t, s, newList) })
		s.c.cfg.Relay = true
		hp := s.happy(4)
		for _, p := range hp.props[:3] {
			s.propose(p)
		}
		b4 := hp.blocks[4]
		stub.unknown(b4.Hash(), true)
		for _, i := range []int{1, 2, 3, 4} {
			s.deliver(1, msgVote, s.voteMsg(i, 4, b4.Hash())) // all of them through the validator 1
		}
		assert.Equal(t, 4, s.c.earlyN, "four votes wait, each with its own signature")
		stub.unknown(b4.Hash(), false)
		s.rec.passedOn(msgVote)
		s.propose(hp.props[3])
		assert.Equal(t, uint64(4), s.c.Snapshot().HighQC.View, "the four votes made the QC of the block")
	})
}
