package fasthotstuff

import (
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// newRelayScene is a scene whose core (validator 0) relays or not, and is a peer of the validators in peers.
func newRelayScene(t *testing.T, n int, relay bool, peers ...int) *scene {
	h := newNetwork(t, n)
	rec := &recorder{fakeHost: h.hosts[0], peers: map[common.Address]bool{}}
	for _, p := range peers {
		rec.peers[h.addrs[p]] = true
	}
	c := NewCore(rec, Config{BlockPeriod: 0, RoundTimeout: time.Hour, Relay: relay})
	require.NoError(t, c.Start(h.genesis))
	t.Cleanup(c.Stop)
	return &scene{t: t, h: h, rec: rec, c: c, byRound: map[uint64]*types.Block{0: h.genesis}}
}

func (s *scene) envelope(code uint8, v interface{}) []byte {
	data, err := rlp.EncodeToBytes(v)
	require.NoError(s.t, err)
	env, err := rlp.EncodeToBytes(&envelope{Code: code, Data: data})
	require.NoError(s.t, err)
	return env
}

func (s *scene) voteOf(i int, round uint64, b *types.Block) *voteMsg {
	sig, err := crypto.Sign(types.FastHotStuffVoteHash(round, b.Hash()).Bytes(), s.h.hosts[i].key)
	require.NoError(s.t, err)
	return &voteMsg{Round: round, Hash: b.Hash(), Sig: sig}
}

// leaderOtherThanThis is the index of the leader of the round, which must not be this validator.
func (s *scene) leaderOtherThanThis(round uint64) int {
	l := s.index(s.c.leader(round))
	require.NotEqual(s.t, 0, l, "round %d is led by this validator", round)
	return l
}

// aPeerOtherThan is a validator which is not this one and not any of the given.
func aPeerOtherThan(n int, not ...int) int {
	for i := 1; i < n; i++ {
		if !containsInt(not, i) {
			return i
		}
	}
	return -1
}

// A proposal which was checked is passed on once, to the peers except the one it came from and its leader.
func TestRelayPassesAProposalOn(t *testing.T) {
	s := newRelayScene(t, 4, true, 1, 2, 3)
	l := s.leaderOtherThanThis(2)
	b := s.block(s.h.genesis, 2, s.qc(s.h.genesis, 0), s.tc(1, s.qc(s.h.genesis, 0), map[int]uint64{1: 0, 2: 0, 3: 0}))
	s.propose(b) // from its leader
	f := s.rec.passedOn(msgProposal)
	require.Len(t, f, 1)
	assert.Equal(t, []common.Address{s.h.addrs[l], s.h.addrs[l]}, f[0].except, "not back to the peer, nor to the leader")
	// the same block again, from another peer: handled once, passed on once
	require.NoError(t, s.c.HandleMessage(s.h.addrs[aPeerOtherThan(4, l)], s.envelope(msgProposal, b)))
	assert.Empty(t, s.rec.passedOn(msgProposal))
	assert.Len(t, s.votes(), 1, "one vote")
}

// Without the key nothing is passed on, and a proposal which a peer other than the leader delivers is not taken, as before.
func TestNoRelayWithoutTheKey(t *testing.T) {
	s := newRelayScene(t, 4, false, 1, 2, 3)
	l := s.leaderOtherThanThis(2)
	b := s.block(s.h.genesis, 2, s.qc(s.h.genesis, 0), s.tc(1, s.qc(s.h.genesis, 0), map[int]uint64{1: 0, 2: 0, 3: 0}))
	require.NoError(t, s.c.HandleMessage(s.h.addrs[aPeerOtherThan(4, l)], s.envelope(msgProposal, b)))
	assert.Empty(t, s.votes(), "a proposal of the leader which a peer delivers is refused")
	s.propose(b)
	assert.Len(t, s.votes(), 1)
	assert.Empty(t, s.rec.passedOn(msgProposal))
}

// With a relay the leader's proposal which another validator delivers is taken, and a block which is not the leader's is not:
// the seal says who made the block.
func TestRelayedProposalIsTakenByItsSeal(t *testing.T) {
	s := newRelayScene(t, 4, true, 1, 2, 3)
	l := s.leaderOtherThanThis(2)
	qc0 := s.qc(s.h.genesis, 0)
	tc := s.tc(1, qc0, map[int]uint64{1: 0, 2: 0, 3: 0})
	b := s.block(s.h.genesis, 2, qc0, tc)
	require.NoError(t, s.c.HandleMessage(s.h.addrs[aPeerOtherThan(4, l)], s.envelope(msgProposal, b)))
	assert.Len(t, s.votes(), 1, "the block of the leader, delivered by another validator")
	assert.Len(t, s.rec.passedOn(msgProposal), 1)

	// a block of round 2 whose coinbase is not the leader of the round: nothing, nothing passed on
	s2 := newRelayScene(t, 4, true, 1, 2, 3)
	wrong := s2.block(s2.h.genesis, 2, qc0, s2.tc(1, qc0, map[int]uint64{1: 0, 2: 0, 3: 0}))
	header := wrong.Header()
	header.Coinbase = s2.h.addrs[aPeerOtherThan(4, l)]
	forged := s2.reseal(header, 2)
	require.NoError(t, s2.c.HandleMessage(s2.h.addrs[l], s2.envelope(msgProposal, forged)))
	assert.Empty(t, s2.votes())
	assert.Empty(t, s2.rec.passedOn(msgProposal))
}

// A vote for another leader goes to the leader when it is a peer, else to the peers, once.
func TestRelayPassesAVoteTowardsTheLeader(t *testing.T) {
	s := newRelayScene(t, 4, true, 1, 2, 3)
	b2 := s.chain(s.h.genesis, 0, 1, 2)[1]
	s.votes()
	l := s.leaderOtherThanThis(3) // the leader of the round after the vote
	voter := aPeerOtherThan(4, l)
	v := s.voteOf(voter, 2, b2)
	s.feed(voter, msgVote, v)
	sent := s.rec.take(msgVote)
	require.Len(t, sent, 1)
	assert.Equal(t, s.h.addrs[l], sent[0].to)
	var got voteMsg
	require.NoError(t, rlp.DecodeBytes(sent[0].raw, &got))
	assert.Equal(t, v.Sig, got.Sig)
	s.feed(aPeerOtherThan(4, l, voter), msgVote, v) // the same vote from another peer
	assert.Empty(t, s.rec.take(msgVote), "once")
	assert.Empty(t, s.rec.passedOn(msgVote))

	// the leader is not a peer: to the peers, not back to the one it came from
	var peers []int
	for i := 1; i < 4; i++ {
		if i != l {
			peers = append(peers, i)
		}
	}
	s = newRelayScene(t, 4, true, peers...)
	b2 = s.chain(s.h.genesis, 0, 1, 2)[1]
	s.votes()
	s.rec.passedOn(msgProposal)
	s.rec.passedOn(msgVote) // the votes of this validator itself, which the leader is not a peer of
	s.feed(voter, msgVote, s.voteOf(voter, 2, b2))
	assert.Empty(t, s.rec.take(msgVote))
	f := s.rec.passedOn(msgVote)
	require.Len(t, f, 1)
	assert.Equal(t, []common.Address{s.h.addrs[voter], s.h.addrs[voter]}, f[0].except)

	// a key which is not a validator: nowhere
	k, err := crypto.GenerateKey()
	require.NoError(t, err)
	sig, err := crypto.Sign(types.FastHotStuffVoteHash(2, b2.Hash()).Bytes(), k)
	require.NoError(t, err)
	s.feed(voter, msgVote, &voteMsg{Round: 2, Hash: b2.Hash(), Sig: sig})
	assert.Empty(t, s.rec.passedOn(msgVote))
}

// The votes of validators count for the validator which signed them, whoever delivered them; the votes of a key which is not a
// validator count for nothing, however many: they must never make a QC.
func TestRelayCountsTheSignerNotThePeer(t *testing.T) {
	s := newRelayScene(t, 4, true, 1, 2, 3)
	// the votes for round r come to this validator when it leads round r+1; its own vote is one of them
	r := uint64(0)
	for x := uint64(3); x < 12 && r == 0; x++ {
		if s.c.leader(x+1) == s.c.addr {
			r = x
		}
	}
	require.NotZero(t, r)
	rounds := make([]uint64, r)
	for i := range rounds {
		rounds[i] = uint64(i + 1)
	}
	b := s.chain(s.h.genesis, 0, rounds...)[r-1]
	s.votes()
	counted := func() int {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		return len(s.c.votes[voteKey{r, b.Hash()}])
	}
	waitFor(t, "the vote of this validator", 5*time.Second, func() bool { return counted() == 1 })
	s.feed(3, msgVote, s.voteOf(1, r, b)) // the vote of 1, delivered by 3
	s.feed(2, msgVote, s.voteOf(1, r, b)) // the same vote again, by another peer
	assert.Equal(t, 2, counted(), "validator 1 once")

	// votes of keys which are not validators, delivered by a validator: nothing is counted and no QC is made
	for i := 0; i < 3; i++ {
		k, err := crypto.GenerateKey()
		require.NoError(t, err)
		sig, err := crypto.Sign(types.FastHotStuffVoteHash(r, b.Hash()).Bytes(), k)
		require.NoError(t, err)
		s.feed(1, msgVote, &voteMsg{Round: r, Hash: b.Hash(), Sig: sig})
	}
	assert.Equal(t, 2, counted())
	assert.Equal(t, r, s.round(), "no QC from keys which are not validators")
	s.feed(3, msgVote, s.voteOf(2, r, b)) // the vote of 2, delivered by 3
	waitFor(t, "the QC", 5*time.Second, func() bool { return s.round() == r+1 })
}

// A timeout of a validator which a peer delivers is counted for the validator and passed on once; one of a key which is not a
// validator is neither; a timeout of this validator which a peer sends back with another QC is checked, not trusted.
func TestRelayTimeouts(t *testing.T) {
	s := newRelayScene(t, 4, true, 1, 2, 3)
	g := s.qc(s.h.genesis, 0)
	s.feed(2, msgTimeout, s.timeoutOf(3, 1, g)) // the timeout of 3, delivered by 2
	f := s.rec.passedOn(msgTimeout)
	require.Len(t, f, 1)
	assert.Equal(t, []common.Address{s.h.addrs[2], s.h.addrs[3]}, f[0].except)
	s.feed(1, msgTimeout, s.timeoutOf(3, 1, g)) // again, by another peer
	assert.Empty(t, s.rec.passedOn(msgTimeout), "once")
	s.c.mu.Lock()
	_, has3 := s.c.timeouts[1][s.h.addrs[3]]
	_, has2 := s.c.timeouts[1][s.h.addrs[2]]
	s.c.mu.Unlock()
	assert.True(t, has3 && !has2)

	// a timeout of a validator which carries a TC that does not hold: the TC is not in its signature, so it is not passed on
	badTC := s.timeoutOf(1, 1, g)
	badTC.TC = &types.FastHotStuffTC{Round: 0, HighQC: g}
	s.feed(2, msgTimeout, badTC)
	assert.Empty(t, s.rec.passedOn(msgTimeout), "a TC which does not hold")

	countTimeouts := func() int {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		return len(s.c.timeouts[1])
	}
	before := countTimeouts()
	k, err := crypto.GenerateKey()
	require.NoError(t, err)
	sig, err := crypto.Sign(types.FastHotStuffTimeoutHash(s.h.genesis.Hash(), 1, 0).Bytes(), k)
	require.NoError(t, err)
	s.feed(1, msgTimeout, &timeoutMsg{Round: 1, HighQC: g, Sig: sig})
	assert.Empty(t, s.rec.passedOn(msgTimeout), "a key which is not a validator")
	assert.Equal(t, before, countTimeouts(), "and not counted")

	// the timeout of this validator, sent back by a peer with a QC of another block which was not certified: refused and not kept
	// (the signature covers the round of the QC only, so the QC itself has to be checked)
	bogus := &types.FastHotStuffQC{Round: 1, Hash: common.Hash{9}, Sigs: [][]byte{{1}}}
	round := s.round() + 1
	own := s.timeoutOf(0, round, bogus)
	s.rec.passedOn(msgTimeout)
	snap := s.c.Snapshot()
	require.NoError(t, s.c.HandleMessage(s.h.addrs[1], s.envelope(msgTimeout, own)))
	assert.Equal(t, snap.QCHigh, s.c.Snapshot().QCHigh)
	assert.Empty(t, s.rec.passedOn(msgTimeout), "not passed on")
	s.c.mu.Lock()
	kept := s.c.timeouts[round][s.h.addrs[0]]
	s.c.mu.Unlock()
	assert.Nil(t, kept, "the QC which was not checked is not kept")
}

// What is passed on is bounded: the rounds near the current one, a few for a signer.
func TestRelayBounds(t *testing.T) {
	s := newRelayScene(t, 4, true, 1, 2, 3)
	g := s.qc(s.h.genesis, 0)
	s.feed(2, msgTimeout, s.timeoutOf(3, 40, g))
	assert.Empty(t, s.rec.passedOn(msgTimeout), "a round far ahead")
	s.feed(2, msgTimeout, s.timeoutOf(3, 9, g))
	assert.Len(t, s.rec.passedOn(msgTimeout), 1, "the last round in reach")
}

// A network whose validators are the peers of their neighbours only: with the relay the chain grows, and every validator holds
// the same one.
func TestRelayPartialMesh(t *testing.T) {
	line := func(a, b int) bool { return a-b == 1 || b-a == 1 }
	star := func(a, b int) bool { return a == 0 || b == 0 }
	ring := func(n int) func(a, b int) bool {
		return func(a, b int) bool { d := (a - b + n) % n; return d == 1 || d == n-1 }
	}
	for name, c := range map[string]struct {
		n     int
		links func(a, b int) bool
	}{
		"a line of 4": {4, line}, "a star of 4": {4, star}, "a ring of 4": {4, ring(4)},
		"a line of 7": {7, line}, "a ring of 7": {7, ring(7)},
	} {
		c := c
		t.Run(name, func(t *testing.T) {
			h := newNetwork(t, c.n)
			h.cfg.Relay, h.links = true, c.links
			for _, f := range h.hosts {
				f.start(t)
			}
			waitFor(t, "12 blocks", 60*time.Second, func() bool { return h.minHead() >= 12 })
			assert.GreaterOrEqual(t, h.sameChains(t, all(c.n), 3), uint64(8))
		})
	}
}

// Without the relay a line does not decide: the key is what makes the difference.
func TestPartialMeshWithoutRelayStops(t *testing.T) {
	h := newNetwork(t, 4)
	h.links = func(a, b int) bool { return a-b == 1 || b-a == 1 }
	for _, f := range h.hosts {
		f.start(t)
	}
	time.Sleep(4 * time.Second)
	assert.Less(t, h.minHead(), uint64(3), "a line of four validators without the relay")
}

// The leader of a round is cut off in a ring of 7 (a line of the rest): the timeouts and the TC go through the relay, and the
// chain goes on.
func TestRelayTimeoutsOnALine(t *testing.T) {
	n := 7
	h := newNetwork(t, n)
	h.cfg.Relay = true
	h.links = func(a, b int) bool { d := (a - b + n) % n; return d == 1 || d == n-1 }
	for _, f := range h.hosts {
		f.start(t)
	}
	waitFor(t, "4 blocks", 30*time.Second, func() bool { return h.minHead() >= 4 })
	h.isolate(3, true)
	rest := []int{0, 1, 2, 4, 5, 6}
	before := h.minHead(rest...)
	waitFor(t, "10 more blocks without validator 3", 90*time.Second, func() bool { return h.minHead(rest...) >= before+10 })
	assert.GreaterOrEqual(t, h.sameChains(t, rest, 3), before)
}

// A proposal whose certificates hold but whose round does not follow from them is not passed on: the header rules refuse it, no
// validator votes for it, and the proof against its leader is kept (round D of #212: it was marked seen and relayed once).
func TestRelayDoesNotPassOnAProposalWhoseRoundDoesNotFollow(t *testing.T) {
	s := newRelayScene(t, 4, true, 1, 2, 3)
	qc0 := s.qc(s.h.genesis, 0)
	// round 3 on the QC of the genesis (round 0), with no TC: it should be round 1
	bad := s.block(s.h.genesis, 3, qc0, nil)
	l := s.leaderOtherThanThis(3)
	require.NoError(t, s.c.HandleMessage(s.h.addrs[l], s.envelope(msgProposal, bad)))
	assert.Empty(t, s.rec.passedOn(msgProposal), "a block which the header rules refuse is not forwarded")
	assert.Empty(t, s.votes(), "and not voted for")
	// the same block again, from another peer: still nothing
	require.NoError(t, s.c.HandleMessage(s.h.addrs[aPeerOtherThan(4, l)], s.envelope(msgProposal, bad)))
	assert.Empty(t, s.rec.passedOn(msgProposal))
}
