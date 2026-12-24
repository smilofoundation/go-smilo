package chainedhotstuff

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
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
}

func newStubWins(genesis common.Hash, w *Win) *stubWins {
	return &stubWins{of: map[common.Hash]*Win{genesis: w}, after: map[common.Hash]*Win{genesis: w}, head: w, cut: map[common.Hash]bool{}}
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
	certs, err := jcert.NewWindow(ls, nil, s.h.genesis.Hash(), "chainedhotstuff", nil, common.Address{}, nil)
	require.NoError(t, err)
	return &Win{Certs: certs, Eff: ls[0], ID: types.RLPHash(ls)}
}

// newWinScene is a network of five with the core of the validator me on the windows of the stub: first, every block has the window w.
func newWinScene(t *testing.T, me int, w func(s *scene) *Win) (*scene, *stubWins) {
	h := newNetwork(t, 5)
	h.hosts[me].noVerify = true // the header rules are not what is tested here
	rec := &recorder{fakeHost: h.hosts[me]}
	s := &scene{t: t, h: h, rec: rec, byRound: map[uint64]*types.Block{0: h.genesis}}
	win := w(s)
	stub := newStubWins(h.genesis.Hash(), win)
	stub.storedOf, stub.storedAfter = win, win // a block the core stores has the window of the genesis, unless the test says another
	host := &winHost{recorder: rec, stubWins: stub}
	c := NewCore(host, Config{BlockPeriod: 0, RoundTimeout: time.Hour})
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
	s, stub := newWinScene(t, 2, func(s *scene) *Win { return winOf(t, s, oldList) })
	w, _ := stub.After(s.h.genesis.Hash())
	q := s.quorum()
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
	s.propose(b2)
	s.votes()
	b3 := s.block(b2, 3, s.qc(b2, 2, q...), nil) // the votes for it go to the leader of round 4: validator 2, which is the core of this test
	require.Equal(t, s.h.addrs[2], w.Leader(4))
	for _, i := range []int{0, 1, 3} {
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
