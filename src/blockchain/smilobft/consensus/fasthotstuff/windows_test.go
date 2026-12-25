package fasthotstuff

import (
	"crypto/ecdsa"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/jcert"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// ---------------------------------------------------------------------------------------------------------------------
// The core on a chain whose validators change: a host which says which window each block has (the validators of the lists in
// effect and pending), so the core is tested on the windows alone, with no chain of headers behind it.

// stubWins is the Windows of a host: the window of a block is what the test says, and a block it has not been told of is unknown.
type stubWins struct {
	mu    sync.Mutex
	of    map[common.Hash]*Win
	after map[common.Hash]*Win
	head  *Win
	cut   map[common.Hash]bool // the blocks which are not the final block or its descendants
	// what a block stored by the core gets, nil for nothing
	storedOf, storedAfter *Win
	// the windows of a block which a test names: what the core stores of it gets these, whatever else is stored
	named map[common.Hash][2]*Win
	clock time.Time
}

func (s *stubWins) now() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.clock
}

func (s *stubWins) advance(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clock = s.clock.Add(d)
}

func newStubWins(genesis common.Hash, w *Win) *stubWins {
	return &stubWins{of: map[common.Hash]*Win{genesis: w}, after: map[common.Hash]*Win{genesis: w}, head: w, cut: map[common.Hash]bool{}, clock: time.Unix(1_700_000_000, 0)}
}

// name says what the core learns of the block when it stores it (and only then: the other blocks keep what they have).
func (s *stubWins) name(hash common.Hash, of, after *Win) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.named == nil {
		s.named = map[common.Hash][2]*Win{}
	}
	s.named[hash] = [2]*Win{of, after}
}

func (s *stubWins) learn(hash common.Hash, of, after *Win) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.of[hash], s.after[hash] = of, after
}

func (s *stubWins) Of(h common.Hash) (*Win, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.of[h]
	return w, ok
}
func (s *stubWins) After(h common.Hash) (*Win, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.after[h]
	return w, ok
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

// winHost is the recorder with windows: the core takes them from the host.
type winHost struct {
	*recorder
	*stubWins
}

func (w *winHost) StoreBlock(b *types.Block) error {
	if err := w.recorder.StoreBlock(b); err != nil {
		return err
	}
	w.stubWins.mu.Lock()
	of, after := w.storedOf, w.storedAfter
	if n, ok := w.named[b.Hash()]; ok {
		of, after = n[0], n[1]
	}
	w.stubWins.mu.Unlock()
	if of != nil {
		w.learn(b.Hash(), of, after)
	}
	return nil
}

// winOf is a window of lists of the validators (indexes of the network), the first list in effect.
func winOf(t *testing.T, s *scene, lists ...[]int) *Win {
	var ls [][]common.Address
	for _, l := range lists {
		var as []common.Address
		for _, i := range l {
			as = append(as, s.h.addrs[i])
		}
		ls = append(ls, as)
	}
	certs, err := jcert.NewWindow(ls, nil, s.h.genesis.Hash(), "fasthotstuff", nil, common.Address{}, nil)
	require.NoError(t, err)
	certs.UseHashes(jcert.FastHotStuffHashes)
	return &Win{Certs: certs, Eff: ls[0], ID: types.RLPHash(ls)}
}

// newWinScene is a network of five with the core of the validator me on the windows of the stub: first, every block has the window w.
func newWinScene(t *testing.T, me int, w func(s *scene) *Win, opts ...func(*Config)) (*scene, *stubWins) {
	return newWinSceneOf(t, 5, me, w, opts...)
}

// newWinSceneOf is newWinScene on a network of n validators.
func newWinSceneOf(t *testing.T, n, me int, w func(s *scene) *Win, opts ...func(*Config)) (*scene, *stubWins) {
	h := newNetwork(t, n)
	h.hosts[me].noVerify = true // the header rules are not what is tested here
	rec := &recorder{fakeHost: h.hosts[me]}
	s := &scene{t: t, h: h, rec: rec, byRound: map[uint64]*types.Block{0: h.genesis}}
	win := w(s)
	stub := newStubWins(h.genesis.Hash(), win)
	stub.storedOf, stub.storedAfter = win, win // a block the core stores has the window of the genesis, unless the test says another
	host := &winHost{recorder: rec, stubWins: stub}
	cfg := Config{BlockPeriod: 0, RoundTimeout: time.Hour, Now: stub.now}
	for _, o := range opts {
		o(&cfg)
	}
	c := NewCore(host, cfg)
	require.NoError(t, c.Start(h.genesis))
	t.Cleanup(c.Stop)
	s.c = c
	return s, stub
}

var (
	oldList  = []int{0, 1, 2, 3}
	newList  = []int{0, 1, 2, 3, 4}
	noRounds = map[int]uint64{}
)

// While a change is pending a QC needs a quorum in the list in effect and in the pending list: three of four is not enough for
// five (a quorum of five is four), and four of the five (three of the old list) is.
func TestWindowQCNeedsEveryList(t *testing.T) {
	s, _ := newWinScene(t, 0, func(s *scene) *Win { return winOf(t, s, oldList, newList) })
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	require.Len(t, s.votes(), 1)

	short := s.block(b1, 2, s.qc(b1, 1, 0, 1, 2), nil)
	s.propose(short)
	assert.Empty(t, s.votes(), "a QC of a quorum of the old list is not a quorum of the new one")

	b2 := s.block(b1, 2, s.qc(b1, 1, 1, 2, 3, 4), nil)
	s.propose(b2)
	v := s.votes()
	require.Len(t, v, 1, "four of the five hold a quorum in both lists")
	assert.Equal(t, b2.Hash(), v[0].Hash)
}

// The certificates which were checked are remembered with the window: the same QC is checked again against another window.
func TestWindowCacheIsKeyedByWindow(t *testing.T) {
	var small *Win
	s, stub := newWinScene(t, 0, func(s *scene) *Win { small = winOf(t, s, oldList); return small })
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	qc := s.qc(b1, 1, 0, 1, 2)
	stub.learn(b1.Hash(), small, small)
	require.NoError(t, s.c.verifyQC(qc), "three of four")
	require.NoError(t, s.c.verifyQC(qc), "and again, from the cache")

	stub.learn(b1.Hash(), winOf(t, s, oldList, newList), small)
	require.Error(t, s.c.verifyQC(qc), "the cache of the old window does not answer for the joint one")
}

// A QC of a block which this node does not have is an unknown block, not a verdict on the QC.
func TestWindowQCOfAnUnknownBlock(t *testing.T) {
	s, _ := newWinScene(t, 0, func(s *scene) *Win { return winOf(t, s, oldList) })
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	err := s.c.verifyQC(s.qc(b1, 1, 0, 1, 2))
	require.Error(t, err)
	assert.True(t, errors.Is(err, errBlockUnknown))
}

// Votes for a block which is not stored yet are parked, and counted when the block is stored: the QC is formed then.
func TestWindowParkedVotesAreReplayed(t *testing.T) {
	s, stub := newWinScene(t, 0, func(s *scene) *Win { return winOf(t, s, oldList) })
	w, _ := stub.After(s.h.genesis.Hash())
	q := s.quorum()
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
	s.propose(b2)
	s.votes()
	b3 := s.block(b2, 3, s.qc(b2, 2, q...), nil) // the votes for it go to the leader of round 4: validator 0
	require.Equal(t, s.h.addrs[0], w.Leader(4))
	for i := 1; i <= 3; i++ {
		s.feed(i, msgVote, s.voteOf(i, 3, b3))
	}
	assert.Equal(t, uint64(1), s.c.Snapshot().QCHigh.Round, "the block is not known: three votes wait")
	s.propose(b3)
	assert.Equal(t, uint64(3), s.c.Snapshot().QCHigh.Round, "the block is stored: the parked votes make its QC")
}

// A TC of a huge round is no jump: a round far ahead is refused, one a few ahead is taken.
func TestWindowRoundJumpIsBounded(t *testing.T) {
	s, _ := newWinScene(t, 0, func(s *scene) *Win { return winOf(t, s, oldList) })
	g := s.qc(s.h.genesis, 0)
	far := s.tc(maxRoundJump+3, g, map[int]uint64{1: 0, 2: 0, 3: 0})
	s.c.mu.Lock()
	s.c.processTCLocked(far, s.h.addrs[1])
	s.c.mu.Unlock()
	assert.Equal(t, uint64(1), s.round(), "a TC of a round far ahead")
	near := s.tc(5, g, map[int]uint64{1: 0, 2: 0, 3: 0})
	s.c.mu.Lock()
	s.c.processTCLocked(near, s.h.addrs[1])
	s.c.mu.Unlock()
	assert.Equal(t, uint64(6), s.round(), "a TC of round 5")
}

// A certificate of a block which is not the final block or a descendant of it is not taken: the final block is never undone.
func TestWindowCertificatesBelowTheFinalBlockAreRefused(t *testing.T) {
	s, stub := newWinScene(t, 0, func(s *scene) *Win { return winOf(t, s, oldList) })
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	s.votes()
	stub.mu.Lock()
	stub.cut[b1.Hash()] = true
	stub.mu.Unlock()
	b2 := s.block(b1, 2, s.qc(b1, 1, 1, 2, 3), nil)
	s.propose(b2)
	assert.Empty(t, s.votes(), "no vote for a block on a branch which the final block left")
	assert.Equal(t, uint64(0), s.c.Snapshot().QCHigh.Round, "and its QC is not taken")
}

// The timeouts of a TC are checked against the window after the block of its highest QC, and that QC against the window of its
// block: a TC which has the quorum of the old list is a TC for the blocks the old list certifies, not for the others.
func TestWindowTCIsCheckedAgainstTheWindowOfItsBlock(t *testing.T) {
	var old, joint *Win
	s, stub := newWinScene(t, 0, func(s *scene) *Win { old = winOf(t, s, oldList); joint = winOf(t, s, oldList, newList); return old })
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	b2 := s.block(b1, 2, s.qc(b1, 1, 1, 2, 3), nil)
	stub.learn(b1.Hash(), old, old)   // the blocks before the checkpoint
	stub.learn(b2.Hash(), old, joint) // the block which commits it: its children have the joint window
	stub.mu.Lock()
	stub.head = joint
	stub.mu.Unlock()

	onB1 := s.tc(3, s.qc(b1, 1, 1, 2, 3), map[int]uint64{1: 1, 2: 1, 3: 1})
	require.NoError(t, s.c.verifyTC(onB1), "three of the old list, on a block whose children have the old list")
	onB2 := s.tc(3, s.qc(b2, 2, 1, 2, 3), map[int]uint64{1: 2, 2: 2, 3: 2})
	err := s.c.verifyTC(onB2)
	require.Error(t, err, "three of the old list, on a block whose children have the joint window")
	assert.False(t, errors.Is(err, errBlockUnknown))
	both := s.tc(3, s.qc(b2, 2, 1, 2, 3), map[int]uint64{1: 2, 2: 2, 3: 2, 4: 2})
	require.NoError(t, s.c.verifyTC(both), "four of the five: a quorum in both lists")

	unknown := s.block(b2, 3, s.qc(b2, 2, 1, 2, 3), nil)
	err = s.c.verifyTC(s.tc(4, s.qc(unknown, 3, 1, 2, 3), map[int]uint64{1: 3, 2: 3, 3: 3, 4: 3}))
	require.Error(t, err)
	assert.True(t, errors.Is(err, errBlockUnknown), "a TC on a block this node does not have")
}

// A timeout names the hash of a block as its highest QC: the block is asked for, and when a block with a QC which nobody signed comes as
// the answer, it is checked as a proposal when its parent is there: the QC which nobody signed is not taken.
func TestWindowForgedQCViaAWantedBlockIsNotTaken(t *testing.T) {
	s, _ := newWinScene(t, 0, func(s *scene) *Win { return winOf(t, s, oldList) })
	p := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	fake := &types.FastHotStuffQC{Round: 1, Hash: p.Hash(), Sigs: [][]byte{make([]byte, 65), make([]byte, 65), make([]byte, 65)}}
	x := s.block(p, 2, fake, nil)
	s.feed(1, msgTimeout, s.timeoutOf(1, 1, &types.FastHotStuffQC{Round: 0, Hash: x.Hash()}))
	s.feed(1, msgBlock, x) // asked for, and its parent is not known
	s.feed(2, msgBlock, p) // the parent comes
	snap := s.c.Snapshot()
	assert.Equal(t, uint64(0), snap.QCHigh.Round, "a QC with junk signatures is not qc_high")
	assert.Nil(t, s.rec.GetBlock(x.Hash()), "and the block which has it is not stored")
	s.c.mu.Lock()
	assert.Empty(t, s.c.unchecked)
	assert.Empty(t, s.c.pending)
	s.c.mu.Unlock()
}

// The votes for a block which is not stored are parked, and the block is asked for: when it comes the votes make its QC.
func TestWindowParkedVotesAskForTheBlock(t *testing.T) {
	s, _ := newWinScene(t, 0, func(s *scene) *Win { return winOf(t, s, oldList) })
	q := s.quorum()
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
	s.propose(b2)
	s.votes()
	b3 := s.block(b2, 3, s.qc(b2, 2, q...), nil)
	s.rec.take(msgGetBlock)
	for i := 1; i <= 3; i++ {
		s.feed(i, msgVote, s.voteOf(i, 3, b3))
	}
	assert.NotEmpty(t, s.rec.take(msgGetBlock), "the block of the parked votes is asked for")
	s.feed(1, msgBlock, b3)
	assert.Equal(t, uint64(3), s.c.Snapshot().QCHigh.Round, "the block which was asked for is stored and its votes are counted")
}

// What a peer made up does not fill the tables for good: a block asked for long ago, and the votes of rounds which are gone, are
// dropped when the table is full.
func TestWindowJunkDoesNotFillTheTablesForGood(t *testing.T) {
	s, stub := newWinScene(t, 0, func(s *scene) *Win { return winOf(t, s, oldList) })
	for i := 0; i < 200; i++ {
		var h common.Hash
		h[0], h[1], h[2] = byte(i), byte(i>>8), 0xAA
		s.feed(1, msgTimeout, s.timeoutOf(1, 1, &types.FastHotStuffQC{Round: 0, Hash: h}))
	}
	real := common.Hash{0xCC}
	s.c.mu.Lock()
	assert.Equal(t, 4*maxPending, len(s.c.wanted), "the table of blocks asked for is full")
	s.c.wantLocked(s.h.addrs[1], real)
	_, taken := s.c.wanted[real]
	s.c.mu.Unlock()
	assert.False(t, taken, "while it is full of fresh entries a new one waits")
	stub.advance(2 * wantedFor)
	s.c.mu.Lock()
	s.c.wantLocked(s.h.addrs[1], real)
	_, taken = s.c.wanted[real]
	assert.True(t, taken, "and the old ones are dropped when they are old")
	assert.Equal(t, 1, len(s.c.wanted))
	s.c.mu.Unlock()

	// votes of a round for blocks which are not there
	for i := 0; i < 2*maxPending; i++ {
		var h common.Hash
		h[0], h[1] = byte(i), 0xBB
		s.feed(1, msgVote, &voteMsg{Round: 2, Hash: h, Sig: make([]byte, 65)})
	}
	s.c.mu.Lock()
	assert.Equal(t, maxPending, len(s.c.early))
	s.c.processTCLocked(s.tc(5, s.qc(s.h.genesis, 0), map[int]uint64{1: 0, 2: 0, 3: 0}), s.h.addrs[1])
	s.c.mu.Unlock()
	require.Equal(t, uint64(6), s.round())
	var h common.Hash
	h[0] = 0xDD
	s.feed(1, msgVote, &voteMsg{Round: 6, Hash: h, Sig: make([]byte, 65)})
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	assert.Equal(t, 1, len(s.c.early), "the votes of the rounds which are gone made room for this one")
}

// The leader proposes once in its round: a proposal whose TC is of a block which this node does not have waits for the block, and is
// voted for when it comes.
func TestWindowProposalWaitsForTheBlockOfItsTC(t *testing.T) {
	s, _ := newWinScene(t, 0, func(s *scene) *Win { return winOf(t, s, newList) })
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b2 := s.block(b1, 2, s.qc(b1, 1, 1, 2, 3, 4), nil)
	s.propose(b2)
	s.votes()
	y := s.block(b1, 2, s.qc(b1, 1, 1, 2, 3, 4), nil) // another block of round 2: the highest QC of the timeouts
	y.Header().Extra = append([]byte{}, y.Header().Extra...)
	alt := y.Header()
	alt.GasLimit += 2
	require.NoError(t, types.SetFastHotStuffExtra(alt, &types.FastHotStuffExtra{Round: 2, QC: s.qc(b1, 1, 1, 2, 3, 4)}))
	sealHash, err := types.FastHotStuffSealHash(alt)
	require.NoError(t, err)
	sig, err := crypto.Sign(sealHash.Bytes(), keyOfAddr(s, y.Coinbase()))
	require.NoError(t, err)
	require.NoError(t, types.SetFastHotStuffExtra(alt, &types.FastHotStuffExtra{Round: 2, QC: s.qc(b1, 1, 1, 2, 3, 4), Seal: sig}))
	y = types.NewBlockWithHeader(alt)
	tc := s.tc(3, s.qc(y, 2, 1, 2, 3, 4), map[int]uint64{1: 2, 2: 2, 3: 2, 4: 2})
	x := s.block(b2, 4, s.qc(b2, 2, 1, 2, 3, 4), tc)
	s.rec.take(msgGetBlock)
	s.propose(x)
	lastVote := func() uint64 {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		return s.c.lastVote
	}
	assert.Equal(t, uint64(2), lastVote(), "no vote: the block of the TC is not known")
	assert.NotEmpty(t, s.rec.take(msgGetBlock), "it is asked for")
	s.feed(1, msgBlock, y)
	// the vote is for the leader of round 5, which is this validator: it is not sent
	assert.Equal(t, uint64(4), lastVote(), "the proposal is taken again when the block is there, and voted for")
}

// A validator which was dropped does not make this node time out: its timeout (passed on by a validator of the relay) is not counted
// for the f+1 of the others.
func TestWindowEchoCountsOnlyTheValidatorsInEffect(t *testing.T) {
	var wide *Win
	s, stub := newWinScene(t, 0, func(s *scene) *Win { wide = winOf(t, s, newList); return wide }, func(c *Config) { c.Relay = true })
	stub.mu.Lock()
	stub.head = winOf(t, s, oldList) // the head has four: validator 4 is gone, though the old block still has it
	stub.mu.Unlock()
	s.rec.peers = map[common.Address]bool{}
	g := s.qc(s.h.genesis, 0)
	s.feed(1, msgTimeout, s.timeoutOf(3, 1, g))
	s.feed(1, msgTimeout, s.timeoutOf(4, 1, g))
	assert.Empty(t, s.rec.take(msgTimeout), "one validator and one which is gone are not f+1 of four")
	s.feed(1, msgTimeout, s.timeoutOf(2, 1, g))
	assert.NotEmpty(t, s.rec.take(msgTimeout), "two validators are")
}

// keyOfAddr is the key of the validator of the network with this address.
func keyOfAddr(s *scene, a common.Address) *ecdsa.PrivateKey {
	for i, x := range s.h.addrs {
		if x == a {
			return s.h.hosts[i].key
		}
	}
	s.t.Fatalf("no validator %s", a)
	return nil
}

// A peer which names the same made up hashes again and again does not keep the table of blocks asked for full: an entry has the time
// of the first want.
func TestWindowJunkResentIsNotRefreshed(t *testing.T) {
	s, stub := newWinScene(t, 0, func(s *scene) *Win { return winOf(t, s, oldList) })
	send := func() {
		for i := 0; i < 200; i++ {
			var h common.Hash
			h[0], h[1], h[2] = byte(i), byte(i>>8), 0xAA
			s.feed(1, msgTimeout, s.timeoutOf(1, 1, &types.FastHotStuffQC{Round: 0, Hash: h}))
		}
	}
	send()
	stub.advance(40 * time.Second)
	send()
	stub.advance(40 * time.Second)
	real := common.Hash{0xCC}
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	s.c.wantLocked(s.h.addrs[1], real)
	_, taken := s.c.wanted[real]
	assert.True(t, taken, "80 seconds after the first want the junk is old, though it was sent again")
}

// A TC of the round 0 has the genesis QC: a made up hash is an invalid TC, and no block is looked for.
func TestWindowTCOfRoundZeroWithAMadeUpHash(t *testing.T) {
	s, _ := newWinScene(t, 0, func(s *scene) *Win { return winOf(t, s, oldList) })
	tc := s.tc(3, &types.FastHotStuffQC{Round: 0, Hash: common.Hash{7}}, map[int]uint64{1: 0, 2: 0, 3: 0})
	err := s.c.verifyTC(tc)
	require.Error(t, err)
	assert.False(t, errors.Is(err, errBlockUnknown), "an unknown block is no verdict, a made up hash is: %v", err)
}

// In relay mode a proposal which waited for its parent is passed on when it is taken again, as the leader sent it.
func TestWindowReplayedProposalIsRelayed(t *testing.T) {
	s, _ := newWinScene(t, 0, func(s *scene) *Win { return winOf(t, s, oldList) }, func(c *Config) { c.Relay = true })
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	b2 := s.block(b1, 2, s.qc(b1, 1, 1, 2, 3), nil)
	s.propose(b2) // its parent is not known
	assert.Empty(t, s.rec.passedOn(msgProposal))
	s.feed(1, msgBlock, b1)
	got := s.rec.passedOn(msgProposal)
	require.Len(t, got, 1, "the proposal is passed on when it is taken again")
	var env envelope
	require.NoError(t, rlp.DecodeBytes(got[0].raw, &env))
	var b types.Block
	require.NoError(t, rlp.DecodeBytes(env.Data, &b))
	assert.Equal(t, b2.Hash(), b.Hash())
}
