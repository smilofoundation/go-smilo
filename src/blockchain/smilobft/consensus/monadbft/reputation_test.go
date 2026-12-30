package monadbft

import (
	"errors"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// modelLeader is the leader reputation written the long way, from the chain by the parent hashes, to check the engine against: the
// leader of the view after the parent, with the window w and the weights 10 and 1.
func modelLeader(header func(number uint64) *types.Header, w uint64, parent uint64, list []common.Address, view uint64) common.Address {
	k := w / 4
	if k == 0 {
		k = 1
	}
	anchor := parent / k * k
	active := map[common.Address]bool{}
	for i := anchor; i >= 1 && i+w > anchor; i-- {
		active[header(i).Coinbase] = true
	}
	var total uint64
	weights := make([]uint64, len(list))
	for i, v := range list {
		weights[i] = 1
		if active[v] {
			weights[i] = 10
		}
		total += weights[i]
	}
	// the schedule written out: at each place every validator gains its weight, the one with the most leads and loses the total
	gain := make([]int64, len(list))
	place := view % total
	chosen := 0
	for k := uint64(0); k <= place; k++ {
		chosen = 0
		for i := range list {
			gain[i] += int64(weights[i])
			if gain[i] > gain[chosen] {
				chosen = i
			}
		}
		gain[chosen] -= int64(total)
	}
	return list[chosen]
}

func repOf(w uint64) func(*params.MonadBFTConfig) {
	return func(c *params.MonadBFTConfig) { c.LeaderReputation = &params.LeaderReputation{Window: w} }
}

// attachModel makes the leaders of the test chain the ones of the model.
func attachModel(n *voteNet, w uint64) {
	n.leaderFn = func(parent *types.Block, qcView, view uint64) common.Address {
		list := n.vals
		if n.b.sets != nil {
			st := n.b.sets.Genesis()
			if parent.NumberU64() > 0 {
				st = n.stateOf(parent)
			}
			list = n.b.sets.Preview(st, qcView).Eff.Addrs
		}
		// the ancestors of the parent by their parent hashes (the engine owns the head: the canonical numbers are not what is read)
		byNumber := map[uint64]*types.Header{}
		for h := parent.Header(); h != nil && h.Number.Sign() > 0; h = n.chain.GetHeaderByHash(h.ParentHash) {
			byNumber[h.Number.Uint64()] = h
		}
		return modelLeader(func(i uint64) *types.Header { return byNumber[i] }, w, parent.NumberU64(), list, view)
	}
}

// viewOfBlock is the view a block was made in.
func viewOfBlock(t *testing.T, b *types.Block) uint64 {
	e, err := types.ExtractMonadExtra(b.Header())
	require.NoError(t, err)
	return e.BlockView
}

// nextBlock is the block after the parent (made in the view parentView) by the leader of the model, in the first view after it whose leader is
// not one of the validators in dead (which are down: a header does not need a certificate for the views skipped).
func (n *voteNet) nextBlock(t *testing.T, parent *types.Block, parentView uint64, dead map[common.Address]bool) *types.Block {
	view := parentView + 1
	for dead[n.leaderFn(parent, parentView, view)] {
		view++
	}
	return n.block(parent, parentView, view, nil, nil)
}

// A chain of fixed validators with a leader reputation: every header is checked by the rules of the engine, and the leader is the one of the
// model. A block of the rotation leader is refused when it is not the model's, and so is one of a validator which does not lead.
func TestReputationFixedChainHeaders(t *testing.T) {
	n := newVoteNetWith(t, false, false, repOf(12))
	attachModel(n, 12)
	dead := map[common.Address]bool{n.vals[3]: true}
	parent, view := n.genesis, uint64(0)
	rotationDiffers, skipped := 0, 0
	for i := 0; i < 60; i++ {
		b := n.nextBlock(t, parent, view, dead)
		if n.vals[(view+1)%4] != b.Coinbase() {
			rotationDiffers++
		}
		require.NoError(t, n.insert(b), "block %d", b.NumberU64())
		if i >= 40 && viewOfBlock(t, b) != view+1 {
			skipped++
		}
		parent, view = b, viewOfBlock(t, b)
	}
	assert.Greater(t, rotationDiffers, 10, "the reputation is not the rotation")
	assert.LessOrEqual(t, skipped, 4, "after the window the validator which is down leads rarely: with the rotation one view in four is skipped")
	// a wrong leader
	next := view + 1
	right := n.leaderFn(parent, view, next)
	for _, v := range n.vals {
		if v == right {
			continue
		}
		wrong := n.gen(parent, func(h *types.Header) {
			h.Coinbase = v
			extra := &types.MonadExtra{BlockView: next, QC: n.qc(parent, view)}
			require.NoError(t, types.SetMonadExtra(h, extra))
			hash, err := types.MonadSealHash(h)
			require.NoError(t, err)
			extra.Seal, err = crypto.Sign(hash.Bytes(), n.keys[v])
			require.NoError(t, err)
			require.NoError(t, types.SetMonadExtra(h, extra))
		})
		err := n.insert(wrong)
		require.Error(t, err)
		assert.True(t, errors.Is(err, errInvalidLeader), "validator %s: %v", v.Hex(), err)
	}
	// and the right one passes
	require.NoError(t, n.insert(n.block(parent, view, next, nil, nil)))
}

// A header which is checked with its predecessors in a batch, before they are in the chain, gets the leader the chain gives: the walk of the
// window reads the batch first.
func TestReputationBatchOfHeadersAgrees(t *testing.T) {
	n := newVoteNetWith(t, false, false, repOf(12))
	attachModel(n, 12)
	dead := map[common.Address]bool{n.vals[3]: true}
	parent, view := n.genesis, uint64(0)
	var headers []*types.Header
	for i := 0; i < 50; i++ {
		b := n.nextBlock(t, parent, view, dead)
		require.NoError(t, n.insert(b))
		headers = append(headers, b.Header())
		parent, view = b, viewOfBlock(t, b)
	}
	for i := 12; i < len(headers); i++ {
		batch := headers[i-12 : i] // the 12 before it: all of the window that is not an old header of the chain
		hide := map[common.Hash]bool{}
		for _, h := range batch {
			hide[h.Hash()] = true
		}
		// the engine of another node which has none of them in the database but what is before the batch
		fresh := &hidingChain{ChainReader: n.chain, hide: hide}
		b := n.b
		b.repOnce, b.rep = sync.Once{}, nil // a reader which has read nothing
		require.NoError(t, b.verifyHeader(fresh, headers[i], batch), "header %d", headers[i].Number)
	}
}

type hidingChain struct {
	consensus.ChainReader
	hide map[common.Hash]bool
}

func (h *hidingChain) GetHeader(hash common.Hash, number uint64) *types.Header {
	if h.hide[hash] {
		return nil
	}
	return h.ChainReader.GetHeader(hash, number)
}

func (h *hidingChain) GetHeaderByHash(hash common.Hash) *types.Header {
	if h.hide[hash] {
		return nil
	}
	return h.ChainReader.GetHeaderByHash(hash)
}

// The same with the validators changing by votes (the leader is read from the list in effect after the parent, with the view of the QC),
// across the checkpoints.
func TestReputationVotingChainHeaders(t *testing.T) {
	n := newVoteNetWith(t, true, false, repOf(12))
	attachModel(n, 12)
	dead := map[common.Address]bool{n.vals[3]: true}
	parent, view := n.genesis, uint64(0)
	for i := 0; i < 40; i++ {
		b := n.nextBlock(t, parent, view, dead)
		require.NoError(t, n.insert(b), "block %d", b.NumberU64())
		parent, view = b, viewOfBlock(t, b)
	}
	// a leader which is not the one of the model is refused
	next := view + 1
	right := n.leaderFn(parent, view, next)
	var other common.Address
	for _, v := range n.vals {
		if v != right {
			other = v
			break
		}
	}
	wrong := n.gen(parent, func(h *types.Header) {
		h.Coinbase = other
		extra := &types.MonadExtra{BlockView: next, QC: n.qc(parent, view)}
		extra.Vote, extra.Key, extra.Proof, extra.Checkpoint = n.b.sets.Prepare(n.stateOf(parent), view, other)
		require.NoError(t, types.SetMonadExtra(h, extra))
		hash, err := types.MonadSealHash(h)
		require.NoError(t, err)
		extra.Seal, err = crypto.Sign(hash.Bytes(), n.keys[other])
		require.NoError(t, err)
		require.NoError(t, types.SetMonadExtra(h, extra))
	})
	err := n.insert(wrong)
	require.Error(t, err)
	assert.True(t, errors.Is(err, errInvalidLeader), "%v", err)
}

// The Win of a chain with a leader reputation does not give a leader by rotation: a place which was missed shows as nobody leading.
func TestReputationWinHasNoRotationLeader(t *testing.T) {
	w := &Win{RepOn: true}
	w.Chain.Validators = []common.Address{{1}, {2}}
	assert.Equal(t, common.Address{}, w.Leader(1))
	w.RepOn = false
	assert.Equal(t, common.Address{2}, w.Leader(1))
	w.LeaderFn = func(uint64) common.Address { return common.Address{9} }
	assert.Equal(t, common.Address{9}, w.Leader(1), "a window made for a block has the leader of the block")
}

// A network of four with a leader reputation makes blocks, every block is by the leader of the model, and the validators have one chain.
func TestReputationNetwork(t *testing.T) {
	h := newNetworkWith(t, 4, false, repOf(12))
	for _, f := range h.hosts {
		f.start(t)
	}
	waitFor(t, "30 blocks", 60*time.Second, func() bool { return h.hosts[0].FinalizedNumber() >= 30 })
	f := h.hosts[0]
	head := f.headBlock()
	byNumber := map[uint64]*types.Block{}
	for b := head; b.NumberU64() > 0; b = f.GetBlock(b.ParentHash()) {
		byNumber[b.NumberU64()] = b
	}
	rotation := 0
	for i := uint64(1); i <= head.NumberU64(); i++ {
		b := byNumber[i]
		view := viewOfBlock(t, b)
		want := modelLeader(func(k uint64) *types.Header { return byNumber[k].Header() }, 12, i-1, h.addrs, view)
		assert.Equal(t, want, b.Coinbase(), "block %d view %d", i, view)
		if h.addrs[view%4] != b.Coinbase() {
			rotation++
		}
	}
	assert.Greater(t, rotation, 3, "the blocks are not the ones of the rotation")
	// one chain: the other validators have the same block at the height which all of them finalized
	low := h.hosts[0].FinalizedNumber()
	for _, o := range h.hosts[1:] {
		if x := o.FinalizedNumber(); x < low {
			low = x
		}
	}
	for _, o := range h.hosts[1:] {
		for b := o.headBlock(); b != nil && b.NumberU64() > 0; b = o.GetBlock(b.ParentHash()) {
			if b.NumberU64() <= low {
				assert.Equal(t, byNumber[b.NumberU64()].Hash(), b.Hash())
				break
			}
		}
	}
}

// blocksWithOneDown is the number of blocks the three live validators of four finalize in the time, and the view the first of them reached:
// the fourth is never started.
func blocksWithOneDown(t *testing.T, mutate func(*params.MonadBFTConfig), d time.Duration) (blocks, views uint64) {
	h := newNetworkWith(t, 4, false, mutate)
	for _, f := range h.hosts[:3] {
		f.start(t)
	}
	time.Sleep(d)
	f := h.hosts[0]
	c := f.b.core
	c.mu.Lock()
	views = c.view
	c.mu.Unlock()
	return f.FinalizedNumber(), views
}

// With one validator of four down, the rotation gives it every fourth view, and each is a timeout. With the reputation it leads one view in
// about thirty once its window has no block of it, so the same time makes more blocks.
func TestReputationSilentValidatorLeadsRarely(t *testing.T) {
	if testing.Short() {
		t.Skip("takes seconds")
	}
	rot, rotViews := blocksWithOneDown(t, nil, 6*time.Second)
	rep, repViews := blocksWithOneDown(t, repOf(12), 6*time.Second)
	t.Logf("rotation %d blocks in %d views, reputation %d blocks in %d views", rot, rotViews, rep, repViews)
	assert.Greater(t, rep*10, rot*12, "the reputation makes at least 20%% more blocks: %d against %d", rep, rot)
}

// The leader the host gives the core (LeaderAfter, from the chain by hash) is the one the header rules use and the one of the model, for the
// blocks of a chain and any view after them, on a chain of fixed validators and on one whose validators vote.
func TestReputationLeaderAfterIsTheLeaderOfTheHeaders(t *testing.T) {
	for _, voting := range []bool{false, true} {
		n := newVoteNetWith(t, voting, false, repOf(12))
		attachModel(n, 12)
		host := &chainBackend{n.b}
		require.True(t, host.ReputationOn())
		dead := map[common.Address]bool{n.vals[3]: true}
		parent, view := n.genesis, uint64(0)
		for i := 0; i < 40; i++ {
			for v := view + 1; v < view+6; v++ {
				got, ok := host.LeaderAfter(parent.Hash(), view, v)
				require.True(t, ok)
				require.Equal(t, n.leaderFn(parent, view, v), got, "voting %v, block %d, view %d", voting, parent.NumberU64(), v)
			}
			b := n.nextBlock(t, parent, view, dead)
			require.NoError(t, n.insert(b))
			parent, view = b, viewOfBlock(t, b)
		}
		// a block which is not known has no leader
		_, ok := host.LeaderAfter(common.Hash{1}, 0, 3)
		assert.False(t, ok)
		if voting {
			// the window of a chain with a reputation names nobody by rotation: the leader is the one of the ancestors
			w, ok := dynWindows{n.b}.After(parent.Hash(), view)
			require.True(t, ok)
			assert.Equal(t, common.Address{}, w.Leader(view+1), "a window of a chain with a reputation has no rotation leader")
		}
	}
}

// newSceneRep is newScene on a network whose genesis has the leader reputation.
func newSceneRep(t *testing.T, n int, w uint64) *scene {
	h := newNetworkWith(t, n, false, repOf(w))
	rec := &recorder{fakeHost: h.hosts[0]}
	cfg := Config{RoundTimeout: time.Hour}
	mc := types.MonadChain{Validators: h.addrs, Genesis: h.genesis.Hash()}
	c := NewCore(rec, cfg)
	require.NoError(t, c.Start(h.genesis))
	t.Cleanup(c.Stop)
	return &scene{t: t, h: h, rec: rec, c: c, mc: mc}
}

func (s *scene) index(a common.Address) int {
	for i, x := range s.h.addrs {
		if x == a {
			return i
		}
	}
	return -1
}

// The core of a chain with a leader reputation takes the proposal of the leader of the schedule and not the one of the rotation, and
// votes to the leader of the view after the block, which is the schedule's too. The first three blocks are the rotation (the window of
// the children of a block below the first checkpoint has no author: equal weights); after the third the validator 0 has made none and
// weighs 1 where the others weigh 10.
func TestReputationCoreFollowsTheScheduledLeader(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	parent, qc := s.h.genesis, s.genesisQC()
	view := uint64(0)
	for ; view < 4; view++ {
		v := view + 1
		a, ok := s.rec.LeaderAfter(parent.Hash(), qc.View, v)
		require.True(t, ok)
		l := s.index(a)
		require.NotZero(t, l, "view %d: the schedule gives the validator under test the view, which this test cannot send", v)
		b := s.blockBy(l, parent, v, qc)
		s.rec.fakeHost.mu.Lock()
		s.rec.fakeHost.blocks[b.Hash()] = b
		s.rec.fakeHost.mu.Unlock()
		s.deliver(l, msgProposal, s.proposalBy(l, b, v, nil, nil))
		require.Equal(t, v, s.c.Snapshot().View-0, "the core took the proposal of view %d", v)
		_ = s.votes()
		parent, qc = b, s.qc(b, v, s.quorum()...)
	}
	// the core is now in view 4 or 5 depending on how it advanced: look at the view after the QC
	next := qc.View + 1
	a, ok := s.rec.LeaderAfter(parent.Hash(), qc.View, next)
	require.True(t, ok)
	drawn := s.index(a)
	rotation := int(next % 4)
	t.Logf("view %d: the schedule gives validator %d, the rotation %d", next, drawn, rotation)
	require.NotEqual(t, drawn, rotation, "the test needs a view where the schedule is not the rotation")
	require.NotZero(t, drawn)
	if rotation != 0 {
		wrong := s.blockBy(rotation, parent, next, qc)
		s.deliver(rotation, msgProposal, s.proposalBy(rotation, wrong, next, nil, nil))
		assert.Empty(t, s.votes(), "a proposal of a validator which is not the one of the schedule gets no vote")
	}
	right := s.blockBy(drawn, parent, next, qc)
	s.deliver(drawn, msgProposal, s.proposalBy(drawn, right, next, nil, nil))
	votes := s.rec.take(msgVote)
	require.NotEmpty(t, votes, "the proposal of the validator of the schedule is voted for")
	nextLeader, ok := s.rec.LeaderAfter(right.Hash(), next, next+1)
	require.True(t, ok)
	found := false
	for _, v := range votes {
		if v.to == nextLeader {
			found = true
		}
	}
	if nextLeader != s.h.addrs[0] {
		assert.True(t, found, "the vote goes to the leader the schedule gives for the view after the block")
	}
}

// repChain is the blocks of the views 1..n on the genesis, each made by the leader of the schedule (the views 1 to 3 are the rotation:
// validators 1, 2, 3), with the QC of the one before; the blocks are in the host of the core.
func (s *scene) repChain(n int) (blocks []*types.Block, qcs []*types.MonadQC, leaders []int) {
	blocks, qcs = []*types.Block{s.h.genesis}, []*types.MonadQC{s.genesisQC()}
	for v := 1; v <= n; v++ {
		a, ok := s.rec.LeaderAfter(blocks[v-1].Hash(), qcs[v-1].View, uint64(v))
		require.True(s.t, ok)
		l := s.index(a)
		b := s.blockBy(l, blocks[v-1], uint64(v), qcs[v-1])
		blocks = append(blocks, b)
		qcs = append(qcs, s.qc(b, uint64(v), s.quorum()...))
		leaders = append(leaders, l)
		s.rec.fakeHost.mu.Lock()
		s.rec.fakeHost.blocks[b.Hash()] = b
		s.rec.fakeHost.mu.Unlock()
	}
	return
}

// A proposal whose parent is not here waits for it on a chain with a leader reputation too: the leader of its view is read from the
// headers of the ancestors, which are not here either.
func TestReputationProposalWaitsForItsParent(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	blocks, qcs, leaders := s.repChain(2)
	require.NotZero(t, leaders[0])
	require.NotZero(t, leaders[1])
	// this node has neither block: take them out of its chain
	s.rec.fakeHost.mu.Lock()
	delete(s.rec.fakeHost.blocks, blocks[1].Hash())
	delete(s.rec.fakeHost.blocks, blocks[2].Hash())
	s.rec.fakeHost.mu.Unlock()
	s.deliver(leaders[1], msgProposal, s.proposalBy(leaders[1], blocks[2], 2, nil, nil))
	assert.Empty(t, s.votes(), "no vote: the parent is not here")
	assert.Len(t, s.c.pending, 1)
	s.deliver(leaders[0], msgBlock, blocks[1])
	_ = s.try(leaders[0], msgProposal, s.proposalBy(leaders[0], blocks[1], 1, nil, nil))
	assert.NotEmpty(t, s.votes(), "the parent is here: the proposal is checked and voted for")
	_ = qcs
}

// A validator which sends proposals of blocks which do not exist fills its share of the table of the proposals which wait, no more: with
// a leader reputation the proposals wait for the headers of the ancestors, and the share keeps one validator from filling the table.
func TestReputationJunkProposalsHaveAShare(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	junk := func(i int) *proposalMsg {
		parent := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(int64(5 + i)), Time: uint64(i), Difficulty: big.NewInt(1), GasLimit: 1})
		qc := &types.MonadQC{View: 1, BlockHash: parent.Hash(), Sigs: [][]byte{{1}}}
		return s.proposalBy(2, s.blockBy(2, parent, 2, qc), 2, nil, nil)
	}
	share := maxPending / (s.c.f() + 1)
	if share < 2 {
		share = 2
	}
	for i := 0; i < 3*maxPending; i++ {
		s.deliver(2, msgProposal, junk(i))
	}
	assert.Equal(t, share, len(s.c.pending), "one validator fills its share and no more")
	s.deliver(3, msgProposal, junk(1000))
	assert.Equal(t, share+1, len(s.c.pending), "the share of one validator is not the room of the others")
}

// The leader of the view after a TC is the one of the schedule after the block of its high QC, not the rotation's.
func TestReputationTCLeaderIsTheScheduled(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	blocks, qcs, _ := s.repChain(3)
	tc := s.tcOf(4, map[int][2]uint64{0: {0, 3}, 1: {0, 3}, 2: {0, 3}})
	tc.HighQC = qcs[3]
	want, ok := s.rec.LeaderAfter(blocks[3].Hash(), 3, 5)
	require.True(t, ok)
	assert.Equal(t, want, s.c.tcLeader(tc))
	assert.NotEqual(t, s.h.addrs[5%4], want, "the view 5 is not the rotation's: the test would not tell the two apart")
	// a TC whose high tip has no QC view that can be read has no leader
	assert.Equal(t, common.Address{}, s.c.tcLeader(&types.MonadTC{View: 4}))
}

// The windows the evidence is checked with give the leader of the schedule for a block, and none for a block whose headers are not here.
func TestReputationEvidenceWindowsHaveTheScheduledLeader(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	blocks, _, _ := s.repChain(3)
	r := s.c.resolver()
	w, ok := r.Wins.After(blocks[3].Hash(), 3)
	require.True(t, ok)
	for v := uint64(4); v < 12; v++ {
		want, _ := s.rec.LeaderAfter(blocks[3].Hash(), 3, v)
		assert.Equal(t, want, w.Leader(v), "view %d", v)
	}
	_, ok = r.Wins.After(common.Hash{7}, 3)
	assert.False(t, ok)
}

// A proposal which waited for its parent is judged with the leader of the window of its own parent, and not with the one after this node's
// high QC: the view 5 is led by validator 3 in the schedule after the block of the view 4 and by validator 1 after the genesis (the rotation).
func TestReputationParkedProposalIsJudgedByItsOwnParent(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	blocks, _, leaders := s.repChain(5)
	require.Equal(t, 3, leaders[4], "the view 5 is led by validator 3")
	s.rec.fakeHost.mu.Lock()
	for _, b := range blocks[1:] {
		delete(s.rec.fakeHost.blocks, b.Hash())
	}
	s.rec.fakeHost.mu.Unlock()
	s.deliver(leaders[4], msgProposal, s.proposalBy(leaders[4], blocks[5], 5, nil, nil))
	require.Len(t, s.c.pending, 1)
	s.rec.fakeHost.mu.Lock()
	for _, b := range blocks[1:4] {
		s.rec.fakeHost.blocks[b.Hash()] = b
	}
	s.rec.fakeHost.mu.Unlock()
	s.deliver(leaders[3], msgBlock, blocks[4]) // the one which was asked for
	assert.Empty(t, s.c.pending, "the parent is here")
	assert.NotEmpty(t, s.rec.take(msgVote), "the proposal was voted for with the leader of its own parent's window")
}

// The votes for a block which this node does not have yet wait for it on a chain with a leader reputation, and make the QC when it comes:
// the leader of the next view is read from the ancestors of the block, which are not known before the block is.
func TestReputationVotesBeforeTheBlockAreCounted(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	blocks, _, leaders := s.repChain(8)
	// the view 9 is led by validator 0, which is the core under test: it counts the votes of the view 8
	next, ok := s.rec.LeaderAfter(blocks[8].Hash(), 8, 9)
	require.True(t, ok)
	require.Equal(t, s.h.addrs[0], next)
	s.rec.fakeHost.mu.Lock()
	delete(s.rec.fakeHost.blocks, blocks[8].Hash())
	s.rec.fakeHost.mu.Unlock()
	for v := 1; v <= 7; v++ {
		s.deliver(leaders[v-1], msgProposal, s.proposalBy(leaders[v-1], blocks[v], uint64(v), nil, nil))
	}
	require.Equal(t, uint64(7), s.view(), "the core is in the view 7: the proposal of the view 8 is not here")
	for _, i := range []int{1, 2, 3} {
		s.deliver(i, msgVote, s.voteMsg(i, 8, blocks[8].Hash()))
	}
	assert.Equal(t, uint64(6), s.c.Snapshot().HighQC.View, "the block is not here: nothing is counted")
	assert.Equal(t, 3, s.c.earlyN, "the votes wait")
	s.deliver(leaders[7], msgProposal, s.proposalBy(leaders[7], blocks[8], 8, nil, nil))
	assert.Zero(t, s.c.earlyN, "the votes are no longer waiting")
	assert.Equal(t, uint64(8), s.c.Snapshot().HighQC.View, "and they made the QC of the block")
}

// The leaders of a QC (the one of its view and the one of the next) are the scheduled ones for a block this node has, and are not told for
// a block it does not have.
func TestReputationQCLeaders(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	blocks, qcs, leaders := s.repChain(5)
	s.c.mu.Lock()
	lead, next, ok := s.c.qcLeaders(qcs[5])
	s.c.mu.Unlock()
	require.True(t, ok)
	assert.Equal(t, s.h.addrs[leaders[4]], lead)
	want, _ := s.rec.LeaderAfter(blocks[5].Hash(), 5, 6)
	assert.Equal(t, want, next)
	s.rec.fakeHost.mu.Lock()
	delete(s.rec.fakeHost.blocks, blocks[5].Hash())
	s.rec.fakeHost.mu.Unlock()
	s.c.mu.Lock()
	_, _, ok = s.c.qcLeaders(qcs[5])
	s.c.mu.Unlock()
	assert.False(t, ok, "the block is not here: the leaders are not told")
}

// A proposal which waited for its parent is checked in full when the parent comes, the sender included: the leader of the view could not
// be told before the parent was here, so the proposal of the scheduled leader which another validator sends (no relay) is refused then.
func TestReputationParkedProposalFromAnotherSenderIsRefused(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	blocks, _, leaders := s.repChain(5)
	require.Equal(t, 3, leaders[4])
	s.rec.fakeHost.mu.Lock()
	delete(s.rec.fakeHost.blocks, blocks[4].Hash())
	delete(s.rec.fakeHost.blocks, blocks[5].Hash())
	s.rec.fakeHost.mu.Unlock()
	s.deliver(2, msgProposal, s.proposalBy(3, blocks[5], 5, nil, nil)) // made by the leader, sent by validator 2
	require.Len(t, s.c.pending, 1)
	s.rec.fakeHost.mu.Lock()
	s.rec.fakeHost.blocks[blocks[4].Hash()] = blocks[4]
	s.rec.fakeHost.mu.Unlock()
	s.deliver(leaders[3], msgBlock, blocks[4])
	assert.Empty(t, s.c.pending, "the parent is here")
	assert.Empty(t, s.rec.take(msgVote), "a proposal which the leader did not send is not voted for")
}

// sibling is another block of the same view and leader as b (the time differs), sealed by the validator i.
func (s *scene) sibling(b *types.Block, i int, time uint64) *types.Block {
	h := b.Header()
	e, err := types.ExtractMonadExtra(h)
	require.NoError(s.t, err)
	h.Time = time
	e.Seal = nil
	require.NoError(s.t, types.SetMonadExtra(h, e))
	hash, err := types.MonadSealHash(h)
	require.NoError(s.t, err)
	e.Seal, err = crypto.Sign(hash.Bytes(), s.key(i))
	require.NoError(s.t, err)
	require.NoError(s.t, types.SetMonadExtra(h, e))
	return b.WithSeal(h)
}

// A certificate for a block whose headers are not here is not judged and not held against the peer which sent it: with a leader reputation
// the leader of the next view is read from the ancestors of the block. The block is asked for, and the certificate comes again.
func TestReputationTCWithATipOfAnUnknownBlockIsAskedFor(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	blocks, qcs, _ := s.repChain(3)
	a, ok := s.rec.LeaderAfter(blocks[3].Hash(), 3, 4)
	require.True(t, ok)
	l := s.index(a)
	b := s.blockBy(l, blocks[3], 4, qcs[3])
	tip := s.tip(s.proposalBy(l, b, 4, nil, nil))
	tc := s.tcOf(4, map[int][2]uint64{1: {4, 3}, 2: {4, 3}, 3: {4, 3}})
	tc.HighTip = tip
	s.rec.fakeHost.mu.Lock()
	delete(s.rec.fakeHost.blocks, blocks[3].Hash())
	s.rec.fakeHost.mu.Unlock()
	assert.NoError(t, s.try(2, msgTC, tc), "the block of the tip's parent is not here: no verdict, and the peer is not at fault")
	s.c.mu.Lock()
	_, asked := s.c.wanted[blocks[3].Hash()]
	s.c.mu.Unlock()
	assert.True(t, asked, "the block is asked for")
	// and a timeout which carries the tip
	m := s.timeout(1, 4, tip, nil, qcs[3], nil)
	assert.NoError(t, s.try(1, msgTimeout, m))
}

// The validator which leads the view after a TC proposes when the block of the TC's high QC is not here at first: it asks for the block, and
// the proposal is made when the block comes.
func TestReputationLeaderOfTheViewAfterATCProposesWhenTheBlockComes(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	blocks, qcs, _ := s.repChain(3)
	var view uint64
	for v := uint64(4); v < 40; v++ {
		a, ok := s.rec.LeaderAfter(blocks[3].Hash(), 3, v+1)
		require.True(t, ok)
		if a == s.h.addrs[0] {
			view = v
			break
		}
	}
	require.NotZero(t, view, "validator 0 leads some view after the block of the view 3")
	s.rec.fakeHost.mu.Lock()
	delete(s.rec.fakeHost.blocks, blocks[3].Hash())
	s.rec.fakeHost.mu.Unlock()
	tc := s.tcOf(view, map[int][2]uint64{1: {0, 3}, 2: {0, 3}, 3: {0, 3}})
	tc.HighQC = qcs[3]
	s.deliver(1, msgTC, tc)
	s.c.mu.Lock()
	require.Equal(t, view+1, s.c.view, "the TC moved the view")
	assert.Nil(t, s.c.need, "no leader is known before the block: nothing to propose yet")
	s.c.mu.Unlock()
	s.rec.fakeHost.mu.Lock()
	s.rec.fakeHost.blocks[blocks[3].Hash()] = blocks[3]
	s.rec.fakeHost.mu.Unlock()
	s.deliver(1, msgBlock, blocks[3])
	s.c.mu.Lock()
	need := s.c.need
	s.c.mu.Unlock()
	require.NotNil(t, need, "the block is here: the proposal of the view is asked of the miner")
	assert.Equal(t, view+1, need.View)
}

// A vote goes to the leader of its view and to the leader of the next one, which are the scheduled ones: after the block of the view 3 the
// leader of the view 4 is validator 2 in the schedule and validator 0 (this one) in the rotation.
func TestReputationVoteGoesToTheScheduledLeaders(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	blocks, _, leaders := s.repChain(3)
	for v := 1; v <= 3; v++ {
		s.deliver(leaders[v-1], msgProposal, s.proposalBy(leaders[v-1], blocks[v], uint64(v), nil, nil))
		if v < 3 {
			s.rec.take(msgVote)
		}
	}
	votes := s.rec.take(msgVote)
	next, ok := s.rec.LeaderAfter(blocks[3].Hash(), 3, 4)
	require.True(t, ok)
	require.Equal(t, s.h.addrs[2], next)
	var to []common.Address
	for _, v := range votes {
		to = append(to, v.to)
	}
	assert.ElementsMatch(t, []common.Address{s.h.addrs[leaders[2]], next}, to, "to the leader of the view 3 and to the one of the view 4")
}

// Two proposals of a view by its scheduled leader are evidence against it (the rotation names another validator for the view 5), and two by
// the rotation's leader are not.
func TestReputationEvidenceOfTwoProposals(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	store := newStore()
	s.c.cfg.Evidence = store
	blocks, qcs, leaders := s.repChain(4)
	_ = leaders
	next, _ := s.rec.LeaderAfter(blocks[4].Hash(), 4, 5)
	d := s.index(next)
	require.NotEqual(t, 5%4, d)
	b5 := s.blockBy(d, blocks[4], 5, qcs[4])
	b5x := s.sibling(b5, d, b5.Time()+1)
	s.deliver(d, msgProposal, s.proposalBy(d, b5, 5, nil, nil))
	assert.Empty(t, store.All())
	s.deliver(d, msgProposal, s.proposalBy(d, b5x, 5, nil, nil))
	all := s.kept(store)
	require.Len(t, all, 1)
	assert.Equal(t, []common.Address{s.h.addrs[d]}, all[0].Validators)
	// the rotation's leader of the view 5
	store2 := newStore()
	s.c.cfg.Evidence = store2
	r := 5 % 4
	r5 := s.blockBy(r, blocks[4], 5, qcs[4])
	s.deliver(r, msgProposal, s.proposalBy(r, r5, 5, nil, nil))
	s.deliver(r, msgProposal, s.proposalBy(r, s.sibling(r5, r, r5.Time()+1), 5, nil, nil))
	assert.Empty(t, store2.All(), "the validator which the rotation names does not lead the view")
}

// The leader of the view after a TC whose high element is a tip is the one of the schedule after the parent of the tip's block, with the QC
// view of the tip: a view on which the rotation and the schedule differ.
func TestReputationTCLeaderOfAHighTip(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	// the block 9 is the first by validator 0: the weights after the block 8 (anchor 6) and after the block 9 (anchor 9) differ
	blocks, qcs, _ := s.repChain(9)
	parentTells, slotTells := 0, 0
	for view := uint64(10); view < 70; view++ {
		want, ok := s.rec.LeaderAfter(blocks[8].Hash(), 8, view+1)
		require.True(t, ok)
		wrongParent, _ := s.rec.LeaderAfter(blocks[9].Hash(), 9, view+1)
		wrongSlot, _ := s.rec.LeaderAfter(blocks[8].Hash(), 8, view)
		if want != wrongParent {
			parentTells++
		}
		if want != wrongSlot {
			slotTells++
		}
		l := s.index(want)
		b := s.blockBy(l, blocks[8], 9, qcs[8]) // a tip of the view 9 on the block of the view 8
		tip := s.tip(s.proposalBy(l, b, 9, nil, nil))
		tc := &types.MonadTC{View: view, HighTip: tip}
		assert.Equal(t, want, s.c.tcLeader(tc), "view %d", view)
	}
	assert.Greater(t, parentTells, 5, "the views tell the parent of the tip's block from the tip's block")
	assert.Greater(t, slotTells, 5, "and the view after the TC from the TC's own")
}
