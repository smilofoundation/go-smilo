package fasthotstuff

import (
	"errors"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/jcert"
	"go-smilo/src/blockchain/smilobft/consensus/jevid"
	"go-smilo/src/blockchain/smilobft/consensus/jvals"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// modelLeader is the leader reputation written the long way, from the canonical headers of the chain, to check the engine against: the
// leader of the round after the parent, with the window w and the weights 10 and 1.
func modelLeader(header func(number uint64) *types.Header, w uint64, parent uint64, list []common.Address, round uint64) common.Address {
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
	place := (round) % total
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

func repOf(w uint64) func(*params.FastHotStuffConfig) {
	return func(c *params.FastHotStuffConfig) { c.LeaderReputation = &params.LeaderReputation{Window: w} }
}

// attachModel makes the leaders of the test chain the ones of the model.
func attachModel(n *voteNet, w uint64) {
	n.leaderFn = func(parent *types.Block, round uint64) common.Address {
		list := n.vals
		if n.b.sets != nil {
			st := n.b.sets.Genesis()
			if parent.NumberU64() > 0 {
				st = n.stateOf(parent)
			}
			list = n.b.sets.Preview(st, round).Eff.Addrs
		}
		// the ancestors of the parent by their parent hashes (the engine owns the head: the canonical numbers are not what is read)
		byNumber := map[uint64]*types.Header{}
		for h := parent.Header(); h != nil && h.Number.Sign() > 0; h = n.chain.GetHeaderByHash(h.ParentHash) {
			byNumber[h.Number.Uint64()] = h
		}
		return modelLeader(func(i uint64) *types.Header { return byNumber[i] }, w, parent.NumberU64(), list, round)
	}
}

// A chain of fixed validators with a leader reputation: every header is checked by the rules of the engine, and the leader is the one of
// the model. A block of the rotation leader is refused when it is not the model's, and so is one of a validator which does not lead.
func TestReputationFixedChainHeaders(t *testing.T) {
	n := newVoteNetWith(t, false, false, repOf(12))
	attachModel(n, 12)
	dead := map[common.Address]bool{n.vals[3]: true}
	parent, round := n.genesis, uint64(0)
	rotationDiffers, lateTCs := 0, 0
	for i := 0; i < 60; i++ {
		b := n.nextBlock(t, parent, round, dead)
		if n.vals[(round+1)%4] != b.Coinbase() {
			rotationDiffers++
		}
		require.NoError(t, n.insert(b), "block %d", b.NumberU64())
		if e, err := types.ExtractFastHotStuffExtra(b.Header()); err == nil && e.TC != nil && i >= 40 {
			lateTCs++
		}
		parent, round = b, roundOfBlock(t, b)
	}
	assert.Greater(t, rotationDiffers, 10, "the reputation is not the rotation")
	assert.LessOrEqual(t, lateTCs, 4, "after the window the validator which is down leads rarely: with the rotation a block in three or four comes after a TC")
	// a wrong leader
	next := round + 1
	right := n.leaderFn(parent, next)
	for _, v := range n.vals {
		if v == right {
			continue
		}
		wrong := n.gen(parent, func(h *types.Header) {
			h.Coinbase = v
			extra := &types.FastHotStuffExtra{Round: next, QC: n.qc(parent, round)}
			require.NoError(t, types.SetFastHotStuffExtra(h, extra))
			hash, err := types.FastHotStuffSealHash(h)
			require.NoError(t, err)
			extra.Seal, err = crypto.Sign(hash.Bytes(), n.keys[v])
			require.NoError(t, err)
			require.NoError(t, types.SetFastHotStuffExtra(h, extra))
		})
		err := n.insert(wrong)
		require.Error(t, err)
		assert.True(t, errors.Is(err, errInvalidLeader), "validator %s: %v", v.Hex(), err)
	}
	// and the right one passes
	require.NoError(t, n.insert(n.block(parent, round, next, nil, func(e *types.FastHotStuffExtra) {
		if next != round+1 {
			e.TC = n.timeoutCert(parent, round, next-1, dead)
		}
	})))
}

// A header which is checked with its predecessors in a batch, before they are in the chain, gets the leader the chain gives: the
// walk of the window reads the batch first.
func TestReputationBatchOfHeadersAgrees(t *testing.T) {
	for _, voting := range []bool{false, true} {
		n := newVoteNetWith(t, voting, false, repOf(12))
		attachModel(n, 12)
		dead := map[common.Address]bool{n.vals[3]: true}
		parent, round := n.genesis, uint64(0)
		var headers []*types.Header
		for i := 0; i < 50; i++ {
			b := n.nextBlock(t, parent, round, dead)
			require.NoError(t, n.insert(b))
			headers = append(headers, b.Header())
			parent, round = b, roundOfBlock(t, b)
		}
		for i := 12; i < len(headers); i++ {
			batch := headers[i-12 : i] // the 12 before it: all of the window that is not an old header of the chain
			hide := map[common.Hash]bool{}
			for _, h := range batch {
				hide[h.Hash()] = true
			}
			// the engine of another node which has none of them in the database but the genesis and what is before the batch
			fresh := &hidingChain{ChainReader: n.chain, hide: hide}
			fresh.b = n.b
			b := n.b
			b.repOnce, b.rep = sync.Once{}, nil // a reader which has read nothing
			// the walk goes back to the anchor and 12 more: the headers before the batch are in the chain, those of the batch are given
			require.NoError(t, b.verifyHeader(fresh, headers[i], batch), "voting %v, header %d", voting, headers[i].Number)
		}
	}
}

type hidingChain struct {
	consensus.ChainReader
	hide map[common.Hash]bool
	b    *Backend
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

// The same with the validators changing by votes (the leader is drawn from the list in effect after the parent), across the checkpoints.
func TestReputationVotingChainHeaders(t *testing.T) {
	n := newVoteNetWith(t, true, false, repOf(12))
	attachModel(n, 12)
	dead := map[common.Address]bool{n.vals[3]: true}
	parent, round := n.genesis, uint64(0)
	for i := 0; i < 40; i++ {
		b := n.nextBlock(t, parent, round, dead)
		require.NoError(t, n.insert(b), "block %d", b.NumberU64())
		parent, round = b, roundOfBlock(t, b)
	}
	// the rotation leader is refused where it is not the drawn one
	next := round + 1
	right := n.leaderFn(parent, next)
	var other common.Address
	for _, v := range n.vals {
		if v != right {
			other = v
			break
		}
	}
	wrong := n.gen(parent, func(h *types.Header) {
		h.Coinbase = other
		extra := &types.FastHotStuffExtra{Round: next, QC: n.qc(parent, round)}
		extra.Vote, extra.Key, extra.Proof, extra.Checkpoint = n.b.sets.Prepare(n.stateOf(parent), next, other)
		require.NoError(t, types.SetFastHotStuffExtra(h, extra))
		hash, err := types.FastHotStuffSealHash(h)
		require.NoError(t, err)
		extra.Seal, err = crypto.Sign(hash.Bytes(), n.keys[other])
		require.NoError(t, err)
		require.NoError(t, types.SetFastHotStuffExtra(h, extra))
	})
	err := n.insert(wrong)
	require.Error(t, err)
	assert.True(t, errors.Is(err, errInvalidLeader), "%v", err)
}

// The Win of a chain with a leader reputation does not give a leader by rotation: a place which was missed shows as nobody leading.
func TestReputationWinHasNoRotationLeader(t *testing.T) {
	w := &Win{Eff: []common.Address{{1}, {2}}, RepOn: true}
	assert.Equal(t, common.Address{}, w.Leader(1))
	w.RepOn = false
	assert.Equal(t, common.Address{2}, w.Leader(1))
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
		e, err := types.ExtractFastHotStuffExtra(b.Header())
		require.NoError(t, err)
		want := modelLeader(func(k uint64) *types.Header { return byNumber[k].Header() }, 12, i-1, h.addrs, e.Round)
		assert.Equal(t, want, b.Coinbase(), "block %d round %d", i, e.Round)
		if h.addrs[e.Round%4] != b.Coinbase() {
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

// blocksWithOneDown is the number of blocks the three live validators of four finalize in the time, and the number of rounds which the
// first of them went through: the fourth is never started.
func blocksWithOneDown(t *testing.T, mutate func(*params.FastHotStuffConfig), d time.Duration) (blocks, rounds uint64) {
	h := newNetworkWith(t, 4, false, mutate)
	for _, f := range h.hosts[:3] {
		f.start(t)
	}
	time.Sleep(d)
	f := h.hosts[0]
	c := f.b.core
	c.mu.Lock()
	rounds = c.round
	c.mu.Unlock()
	return f.FinalizedNumber(), rounds
}

// With one validator of four down, the rotation gives it every fourth round, and each is a timeout. With the reputation it is drawn
// one round in about thirty once its window has no block of it, so the same time makes more blocks.
func TestReputationSilentValidatorLeadsRarely(t *testing.T) {
	if testing.Short() {
		t.Skip("takes seconds")
	}
	// the genesis, the keys' order and the draw are the same in each run, so one run says it (the harness has one genesis block)
	rot, rotRounds := blocksWithOneDown(t, nil, 6*time.Second)
	rep, repRounds := blocksWithOneDown(t, repOf(12), 6*time.Second)
	t.Logf("rotation %d blocks in %d rounds, reputation %d blocks in %d rounds", rot, rotRounds, rep, repRounds)
	assert.Greater(t, rep*10, rot*12, "the reputation makes at least 20%% more blocks: %d against %d", rep, rot)
}

// The leader the host gives the core (LeaderAfter, from the chain by hash) is the one the header rules use and the one of the model, for
// the blocks of a chain and any round after them, on a chain of fixed validators and on one whose validators vote.
func TestReputationLeaderAfterIsTheLeaderOfTheHeaders(t *testing.T) {
	for _, voting := range []bool{false, true} {
		n := newVoteNetWith(t, voting, false, repOf(12))
		attachModel(n, 12)
		host := &chainBackend{n.b}
		require.True(t, host.ReputationOn())
		dead := map[common.Address]bool{n.vals[3]: true}
		parent, round := n.genesis, uint64(0)
		for i := 0; i < 40; i++ {
			for r := round + 1; r < round+6; r++ {
				got, ok := host.LeaderAfter(parent.Hash(), r)
				require.True(t, ok)
				require.Equal(t, n.leaderFn(parent, r), got, "voting %v, block %d, round %d", voting, parent.NumberU64(), r)
			}
			b := n.nextBlock(t, parent, round, dead)
			require.NoError(t, n.insert(b))
			parent, round = b, roundOfBlock(t, b)
		}
		// a block which is not known has no leader
		_, ok := host.LeaderAfter(common.Hash{1}, 3)
		assert.False(t, ok)
	}
}

// newSceneRep is newScene on a network whose genesis has the leader reputation.
func newSceneRep(t *testing.T, n int, window uint64) *scene {
	h := newNetworkWith(t, n, false, repOf(window))
	rec := &recorder{fakeHost: h.hosts[0]}
	c := NewCore(rec, Config{BlockPeriod: 0, RoundTimeout: time.Hour})
	require.NoError(t, c.Start(h.genesis))
	t.Cleanup(c.Stop)
	return &scene{t: t, h: h, rec: rec, c: c, byRound: map[uint64]*types.Block{0: h.genesis}}
}

// blockBy is block, made by the validator i.
func (s *scene) blockBy(i int, parent *types.Block, round uint64, qc *types.FastHotStuffQC, tc *types.FastHotStuffTC, later ...uint64) *types.Block {
	header := &types.Header{ParentHash: parent.Hash(), Number: new(big.Int).Add(parent.Number(), big.NewInt(1)), GasLimit: parent.GasLimit(), Root: parent.Root(),
		Coinbase: s.h.addrs[i], MixDigest: types.FastHotStuffDigest, TxHash: types.EmptyTxsHash, Difficulty: big.NewInt(1), UncleHash: nilUncleHash,
		Time: parent.Time(), Extra: make([]byte, types.BFTExtraVanity)}
	for _, l := range later {
		header.Time += l // another block of the same leader and round
	}
	extra := &types.FastHotStuffExtra{Round: round, QC: qc, TC: tc}
	require.NoError(s.t, types.SetFastHotStuffExtra(header, extra))
	hash, err := types.FastHotStuffSealHash(header)
	require.NoError(s.t, err)
	extra.Seal, err = crypto.Sign(hash.Bytes(), s.h.hosts[i].key)
	require.NoError(s.t, err)
	require.NoError(s.t, types.SetFastHotStuffExtra(header, extra))
	return types.NewBlockWithHeader(header)
}

func (s *scene) send(from common.Address, code uint8, v interface{}) {
	data, err := rlp.EncodeToBytes(v)
	require.NoError(s.t, err)
	env, _ := rlp.EncodeToBytes(&envelope{Code: code, Data: data})
	require.NoError(s.t, s.c.HandleMessage(from, env))
}

// chainBy gives the host n blocks, each by the validator i, in the rounds 1 to n (the core has no say in them): the window of the reputation
// then has only that validator as an author.
func (s *scene) chainBy(i, n int) *types.Block {
	f := s.h.hosts[0]
	parent := s.h.genesis
	for k := 1; k <= n; k++ {
		b := s.blockBy(i, parent, uint64(k), s.qc(parent, uint64(k-1), 0, 1, 2), nil)
		f.mu.Lock()
		f.blocks[b.Hash()] = b
		f.mu.Unlock()
		parent = b
	}
	return parent
}

// The core of a chain with a leader reputation takes the proposal of the drawn leader and not the one of the rotation, and votes to the
// leader of the next round which is drawn for the block it voted for. The four blocks before are all by validator 1, so after them it
// has the weight 10 and the others 1 (the anchor of the children of the block 4 is the block 3).
func TestReputationCoreFollowsTheDrawnLeader(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	s.h.hosts[0].noVerify = true // the core on its own: the proposals skip rounds without a TC
	tip := s.chainBy(1, 4)
	qc := s.qc(tip, 4, 0, 1, 2)
	// a round whose drawn leader is not validator 0 (the core under test) and not the rotation leader
	var round uint64
	var drawn int
	for r := uint64(5); r < 200; r++ {
		a, ok := s.rec.LeaderAfter(tip.Hash(), r)
		require.True(t, ok)
		d := s.index(a)
		if d != 0 && d != int(r%4) {
			round, drawn = r, d
			break
		}
	}
	require.NotZero(t, round)
	require.Equal(t, 1, drawn, "validator 1 has the weight 10")
	s.c.mu.Lock()
	s.c.round = round // the core is in that round, as if the rounds before had timed out
	s.c.mu.Unlock()
	rotation := int(round % 4)
	if rotation == 0 {
		rotation = 2
	}
	var tc *types.FastHotStuffTC // the round after the QC needs none, a later one needs the TC of the round before
	if round > 5 {
		tc = s.tc(round-1, qc, map[int]uint64{0: 4, 1: 4, 2: 4, 3: 4})
	}
	// the proposal of the rotation leader is not taken
	wrong := s.blockBy(rotation, tip, round, qc, tc)
	s.send(s.h.addrs[rotation], msgProposal, wrong)
	assert.Empty(t, s.rec.take(msgVote), "a proposal of a validator which was not drawn is not voted for")
	// the one of the drawn leader is
	right := s.blockBy(drawn, tip, round, qc, tc)
	s.send(s.h.addrs[drawn], msgProposal, right)
	votes := s.rec.take(msgVote)
	next, ok := s.rec.LeaderAfter(right.Hash(), round+1)
	require.True(t, ok)
	if next == s.h.addrs[0] {
		// the leader of the next round is this validator: the vote is its own, counted and not sent
		s.c.mu.Lock()
		voted := s.c.lastVote
		s.c.mu.Unlock()
		assert.Equal(t, round, voted, "the proposal of the drawn leader is voted for")
		assert.Empty(t, votes)
	} else {
		require.Len(t, votes, 1, "the proposal of the drawn leader is voted for")
		assert.Equal(t, next, votes[0].to, "the vote goes to the leader drawn for the next round")
	}
}

// A vote for a block this node does not have waits (the leader of the next round is drawn from the ancestors of the block); on a fixed
// chain without a reputation it is passed on at once, as before.
func TestReputationVoteForAnUnknownBlockWaits(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	unknown := common.Hash{7}
	v := &voteMsg{Round: 1, Hash: unknown} // the signature names the validator (no BLS keys)
	sig, err := crypto.Sign(types.FastHotStuffVoteHash(1, unknown).Bytes(), s.h.hosts[1].key)
	require.NoError(t, err)
	v.Sig = sig
	s.send(s.h.addrs[1], msgVote, v)
	s.c.mu.Lock()
	parked := len(s.c.early[unknown])
	s.c.mu.Unlock()
	assert.Equal(t, 1, parked, "the vote waits for the block")
}

// A proposal on a parent this node does not have waits for it, with a leader reputation too (the leader needs the parent's ancestors).
func TestReputationProposalOnAnUnknownParentWaits(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	parent := s.blockBy(1, s.h.genesis, 1, s.qc(s.h.genesis, 0), nil) // never given to the core
	child := s.blockBy(2, parent, 2, s.qc(parent, 1, 0, 1, 2), nil)
	s.send(s.h.addrs[2], msgProposal, child)
	s.c.mu.Lock()
	waiting := len(s.c.unchecked)
	s.c.mu.Unlock()
	assert.Equal(t, 1, waiting)
	assert.Empty(t, s.rec.take(msgVote))
}

// Evidence under a leader reputation: two proposals of one round by the leader which is drawn for it are kept, and they check against the
// windows of the core; two by a validator which is not the drawn leader are not (it was no leader: nothing it signed is a proposal).
func TestReputationEvidenceOfTheDrawnLeader(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	store := newStore()
	s.c.cfg.Evidence = store
	s.h.hosts[0].noVerify = true
	// after four blocks of validator 1 it weighs 10 and the others 1: a round where the drawn leader is not the rotation's (the schedule
	// and the rotation are the same on the genesis, so a test there says nothing of the leader of the evidence)
	tip := s.chainBy(1, 4)
	qc := s.qc(tip, 4, 0, 1, 2)
	var round uint64
	var drawn int
	for r := uint64(5); r < 200; r++ {
		a, ok := s.rec.LeaderAfter(tip.Hash(), r)
		require.True(t, ok)
		if d := s.index(a); d != 0 && d != int(r%4) && int(r%4) != 0 {
			round, drawn = r, d
			break
		}
	}
	require.NotZero(t, round)
	rotation := int(round % 4)
	var tc *types.FastHotStuffTC // the round after the QC needs none, a later one needs the TC of the round before
	if round > 5 {
		tc = s.tc(round-1, qc, map[int]uint64{0: 4, 1: 4, 2: 4, 3: 4})
	}
	s.send(s.h.addrs[drawn], msgProposal, s.blockBy(drawn, tip, round, qc, tc))
	s.send(s.h.addrs[drawn], msgProposal, s.blockBy(drawn, tip, round, qc, tc, 1))
	all := s.kept(store)
	require.Len(t, all, 1, "two proposals of the drawn leader")
	assert.Equal(t, []common.Address{s.h.addrs[drawn]}, all[0].Validators)
	// the rotation leader of that round is not the leader: two proposals of it are nobody's fault
	store2 := newStore()
	s.c.cfg.Evidence = store2
	s.send(s.h.addrs[rotation], msgProposal, s.blockBy(rotation, tip, round, qc, tc, 5))
	s.send(s.h.addrs[rotation], msgProposal, s.blockBy(rotation, tip, round, qc, tc, 6))
	assert.Empty(t, store2.All())
}

// The windows of a chain with a leader reputation give no leader by themselves (they are not what the leader comes from), on a chain whose
// validators vote and on one of fixed validators.
func TestReputationWindowsGiveNoRotationLeader(t *testing.T) {
	n := newVoteNetWith(t, true, false, repOf(12))
	w, ok := dynWindows{n.b}.After(n.genesis.Hash())
	require.True(t, ok)
	assert.True(t, w.RepOn)
	assert.Equal(t, common.Address{}, w.Leader(3))
	plain := newVoteNetWith(t, true, false, nil)
	w, ok = dynWindows{plain.b}.After(plain.genesis.Hash())
	require.True(t, ok)
	assert.False(t, w.RepOn)
	assert.NotEqual(t, common.Address{}, w.Leader(3))
	s := newSceneRep(t, 4, 12)
	fw, ok := s.c.wins.After(s.h.genesis.Hash())
	require.True(t, ok)
	assert.Equal(t, common.Address{}, fw.Leader(2), "the fixed window of a core with a reputation")
}

// roundOfBlock is the round of a block.
func roundOfBlock(t *testing.T, b *types.Block) uint64 {
	e, err := types.ExtractFastHotStuffExtra(b.Header())
	require.NoError(t, err)
	return e.Round
}

// timeoutCert is the TC of the round with the QC of the parent as the highest: signed by three of the validators which are not in dead.
func (n *voteNet) timeoutCert(parent *types.Block, parentRound, round uint64, dead map[common.Address]bool) *types.FastHotStuffTC {
	var timeouts []jcert.Timeout
	for _, v := range n.vals {
		if dead[v] || len(timeouts) == types.FastHotStuffQuorum(len(n.vals)) {
			continue
		}
		sig, err := crypto.Sign(types.FastHotStuffTimeoutHash(n.genesis.Hash(), round, parentRound).Bytes(), n.keys[v])
		require.NoError(n.t, err)
		timeouts = append(timeouts, jcert.Timeout{Signer: v, HighQCRound: parentRound, Sig: sig})
	}
	w, err := n.b.window(n.genesis.Hash(), n.stateOfWindow(parent))
	require.NoError(n.t, err)
	tc, err := w.Certs.BuildTC(round, timeouts, n.qc(parent, parentRound).AsJolteon())
	require.NoError(n.t, err)
	return types.FastHotStuffTCOf(tc)
}

// stateOfWindow is the lists of the window of the children of the parent.
func (n *voteNet) stateOfWindow(parent *types.Block) []jvals.List {
	if n.b.sets == nil {
		return []jvals.List{{Addrs: n.vals}}
	}
	if parent.NumberU64() == 0 {
		return n.b.sets.Genesis().Window()
	}
	return n.stateOf(parent).Window()
}

// nextBlock is the block after the parent made by the leader of the model, skipping by a TC the rounds of the validators in dead (which
// are down: they make nothing).
func (n *voteNet) nextBlock(t *testing.T, parent *types.Block, parentRound uint64, dead map[common.Address]bool) *types.Block {
	round := parentRound + 1
	for dead[n.leaderFn(parent, round)] {
		round++
	}
	if round == parentRound+1 {
		return n.block(parent, parentRound, round, nil, nil)
	}
	return n.block(parent, parentRound, round, nil, func(e *types.FastHotStuffExtra) { e.TC = n.timeoutCert(parent, parentRound, round-1, dead) })
}

// Nothing which cannot be right waits for a block on a chain of fixed validators: the tables of the proposals and the votes which wait
// are small, and a message of a key which is no validator, or a vote with a signature which is not one, must not fill them.
func TestReputationJunkDoesNotWait(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	outsider, err := crypto.GenerateKey()
	require.NoError(t, err)
	oaddr := crypto.PubkeyToAddress(outsider.PublicKey)
	parent := s.blockBy(1, s.h.genesis, 1, s.qc(s.h.genesis, 0), nil) // never given to the core
	for r := uint64(2); r < 6; r++ {
		// a proposal of a key which is no validator, sent by a validator, with a parent which the core does not have
		header := &types.Header{ParentHash: parent.Hash(), Number: new(big.Int).Add(parent.Number(), big.NewInt(1)), GasLimit: parent.GasLimit(), Root: parent.Root(),
			Coinbase: oaddr, MixDigest: types.FastHotStuffDigest, TxHash: types.EmptyTxsHash, Difficulty: big.NewInt(1), UncleHash: nilUncleHash,
			Time: parent.Time() + r, Extra: make([]byte, types.BFTExtraVanity)}
		extra := &types.FastHotStuffExtra{Round: r, QC: s.qc(parent, 1, 0, 1, 2)}
		require.NoError(t, types.SetFastHotStuffExtra(header, extra))
		hash, err := types.FastHotStuffSealHash(header)
		require.NoError(t, err)
		extra.Seal, err = crypto.Sign(hash.Bytes(), outsider)
		require.NoError(t, err)
		require.NoError(t, types.SetFastHotStuffExtra(header, extra))
		s.send(s.h.addrs[3], msgProposal, types.NewBlockWithHeader(header))
	}
	// a proposal of a validator which is not the sender, from a sender which is no relay
	child := s.blockBy(2, parent, 2, s.qc(parent, 1, 0, 1, 2), nil)
	s.send(s.h.addrs[3], msgProposal, child)
	// votes for blocks which are not known, signed by the outsider and by nobody
	for r := uint64(1); r < 4; r++ {
		h := common.Hash{byte(r), 9}
		sig, err := crypto.Sign(types.FastHotStuffVoteHash(r, h).Bytes(), outsider)
		require.NoError(t, err)
		s.send(s.h.addrs[1], msgVote, &voteMsg{Round: r, Hash: h, Sig: sig})
		s.send(s.h.addrs[2], msgVote, &voteMsg{Round: r, Hash: h, Sig: sig})
	}
	s.c.mu.Lock()
	unchecked, early := len(s.c.unchecked), len(s.c.early)
	s.c.mu.Unlock()
	assert.Zero(t, unchecked, "no proposal of a key which is no validator waits")
	assert.Zero(t, early, "no vote which is not a validator's waits")
}

// The first timeout of a round goes to the leader of the next round which the schedule gives after the block of the high QC, not to the
// rotation's. Blocks by validator 1 make it the validator with the weight 10; a chain length whose next leader is not the rotation's (and
// not this validator) is looked for, and the round is the one right after the QC (a later one goes to all).
func TestReputationFirstTimeoutGoesToTheScheduledLeader(t *testing.T) {
	for n := 4; n < 40; n++ {
		s := newSceneRep(t, 4, 12)
		tip := s.chainBy(1, n)
		round := uint64(n) + 1
		want, ok := s.rec.LeaderAfter(tip.Hash(), round+1)
		require.True(t, ok)
		if d := s.index(want); d == 0 || d == int((round+1)%4) {
			continue
		}
		s.c.mu.Lock()
		s.c.qcHigh = s.qc(tip, uint64(n), 0, 1, 2)
		s.c.round = round
		s.c.mu.Unlock()
		s.c.onTimer(round)
		first := s.rec.take(msgTimeout)
		require.Len(t, first, 1)
		assert.Equal(t, want, first[0].to, "the first timeout goes to the leader the schedule gives for the next round")
		return
	}
	t.Fatal("no chain length gives a next leader which is not the rotation's")
}

// A proposal whose QC is not the one of its parent is a bad proposal, and the evidence names the drawn leader (the rotation leader of the
// round is not the one, and the evidence is the same function of the parent's headers as the rule of the header).
func TestReputationBadProposalNamesTheDrawnLeader(t *testing.T) {
	s := newSceneRep(t, 4, 12)
	store := newStore()
	s.c.cfg.Evidence = store
	s.h.hosts[0].noVerify = true
	tip := s.chainBy(1, 4)
	older := s.h.hosts[0].GetBlock(tip.ParentHash()) // the block 3
	var round uint64
	var drawn int
	for r := uint64(6); r < 200; r++ {
		x, ok := s.rec.LeaderAfter(tip.Hash(), r)
		require.True(t, ok)
		if i := s.index(x); i != 0 && i != int(r%4) && int(r%4) != 0 {
			round, drawn = r, i
			break
		}
	}
	require.NotZero(t, round)
	s.c.mu.Lock()
	s.c.round = round
	s.c.mu.Unlock()
	// the QC is the one of the block 3, the parent is the block 4
	s.send(s.h.addrs[drawn], msgProposal, s.blockBy(drawn, tip, round, s.qc(older, 3, 0, 1, 2), nil))
	all := s.kept(store)
	require.Len(t, all, 1)
	assert.Equal(t, jevid.KindBadProposal, all[0].Kind)
	assert.Equal(t, []common.Address{s.h.addrs[drawn]}, all[0].Validators)
	// the rotation leader of the round is no leader: the same proposal of it is nobody's fault
	store2 := newStore()
	s.c.cfg.Evidence = store2
	rotation := int(round % 4)
	s.send(s.h.addrs[rotation], msgProposal, s.blockBy(rotation, tip, round, s.qc(older, 3, 0, 1, 2), nil))
	assert.Empty(t, store2.All())
}

// The reputation with BLS aggregate certificates, and with the relay, on networks of four: every block is by the leader of the model.
func TestReputationNetworkWithBLSAndRelay(t *testing.T) {
	for _, form := range []string{"bls", "relay"} {
		form := form
		t.Run(form, func(t *testing.T) {
			h := newNetworkWith(t, 4, form == "bls", func(c *params.FastHotStuffConfig) {
				repOf(12)(c)
				c.Relay = form == "relay"
			})
			for _, f := range h.hosts {
				f.start(t)
			}
			waitFor(t, "25 blocks", 90*time.Second, func() bool { return h.hosts[0].FinalizedNumber() >= 25 })
			f := h.hosts[0]
			byNumber := map[uint64]*types.Block{}
			for b := f.headBlock(); b.NumberU64() > 0; b = f.GetBlock(b.ParentHash()) {
				byNumber[b.NumberU64()] = b
			}
			for i := uint64(1); i <= 25; i++ {
				b := byNumber[i]
				want := modelLeader(func(k uint64) *types.Header { return byNumber[k].Header() }, 12, i-1, h.addrs, roundOfBlock(t, b))
				assert.Equal(t, want, b.Coinbase(), "block %d", i)
			}
		})
	}
}
