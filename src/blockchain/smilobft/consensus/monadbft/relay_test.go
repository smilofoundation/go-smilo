package monadbft

import (
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/consensus/monadcert"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// newRelayScene is a scene whose core (validator 0) relays or not, and is a peer of the validators in peers.
func newRelayScene(t *testing.T, n int, relay bool, peers ...int) *scene {
	return newRelaySceneOf(t, n, relay, false, peers...)
}

func newRelaySceneOf(t *testing.T, n int, relay, bls bool, peers ...int) *scene {
	h := newNetworkOf(t, n, bls)
	rec := &recorder{fakeHost: h.hosts[0], peers: map[common.Address]bool{}}
	for _, p := range peers {
		rec.peers[h.addrs[p]] = true
	}
	cfg := Config{RoundTimeout: time.Hour, Relay: relay}
	mc := types.MonadChain{Validators: h.addrs, Genesis: h.genesis.Hash()}
	if bls {
		cfg.Certs = h.certs[0]
		mc.Certs = h.certs[0]
	}
	c := NewCore(rec, cfg)
	require.NoError(t, c.Start(h.genesis))
	t.Cleanup(c.Stop)
	return &scene{t: t, h: h, rec: rec, c: c, mc: mc, bls: bls}
}

func (s *scene) envelope(code uint8, v interface{}) []byte {
	data, err := rlp.EncodeToBytes(v)
	require.NoError(s.t, err)
	env, err := rlp.EncodeToBytes(&envelope{Code: code, Data: data})
	require.NoError(s.t, err)
	return env
}

func (s *scene) voteOf(i int, view uint64, b *types.Block) *voteMsg {
	return s.voteMsg(i, view, b.Hash())
}

// strangerVote is a vote of a key which is not a validator: in the BLS form it names the validator j (a vote which another key signed) when
// j >= 0, and the stranger's own address when not.
func (s *scene) strangerVote(j int, view uint64, hash common.Hash) *voteMsg {
	k, err := crypto.GenerateKey()
	require.NoError(s.t, err)
	if !s.bls {
		sig, err := crypto.Sign(types.MonadVoteHash(view, hash).Bytes(), k)
		require.NoError(s.t, err)
		return &voteMsg{View: view, BlockHash: hash, Sig: sig}
	}
	secret, err := blst.RandKey()
	require.NoError(s.t, err)
	msg := blscert.Message(blscert.DomainFor(monadcert.Label, testChainConfig.ChainID, s.mc.Genesis), types.MonadVoteHash(view, hash).Bytes())
	who := crypto.PubkeyToAddress(k.PublicKey)
	if j >= 0 {
		who = s.h.addrs[j]
	}
	return &voteMsg{View: view, BlockHash: hash, Sig: secret.Sign(msg).Marshal(), Signer: who}
}

// A proposal which was checked is passed on once, to the peers except the one it came from and its leader; a proposal of the
// leader which another validator delivers is taken, as it is signed; without the key it is refused and nothing is passed on.
func TestRelayPassesAProposalOn(t *testing.T) { forms(t, testRelayPassesAProposalOn) }

func testRelayPassesAProposalOn(t *testing.T, bls bool) {
	s := newRelaySceneOf(t, 4, true, bls, 1, 2, 3)
	hp := s.happy(1)
	require.NoError(t, s.c.HandleMessage(s.h.addrs[3], s.envelope(msgProposal, hp.props[0]))) // the leader is validator 1
	assert.NotEmpty(t, s.votes(), "voted for the proposal of the leader which validator 3 delivered")
	f := s.rec.passedOn(msgProposal)
	require.Len(t, f, 1)
	assert.Equal(t, []common.Address{s.h.addrs[3], s.h.addrs[1]}, f[0].except)
	require.NoError(t, s.c.HandleMessage(s.h.addrs[2], s.envelope(msgProposal, hp.props[0])))
	assert.Empty(t, s.rec.passedOn(msgProposal), "once")

	n := newRelaySceneOf(t, 4, false, bls, 1, 2, 3)
	hp = n.happy(1)
	require.NoError(t, n.c.HandleMessage(n.h.addrs[3], n.envelope(msgProposal, hp.props[0])))
	assert.Empty(t, n.votes())
	assert.Empty(t, n.rec.passedOn(msgProposal))
}

// A vote goes towards the leaders which count it, the one of the view of the vote (the backup QC) and the one of the view after it: to each when
// it is a peer, and to the peers when one is not; and a vote of a key which is not a validator goes nowhere.
func TestRelayPassesAVoteTowardsTheLeader(t *testing.T) { forms(t, testRelayPassesAVote) }

func testRelayPassesAVote(t *testing.T, bls bool) {
	s := newRelaySceneOf(t, 4, true, bls, 1, 2, 3)
	hp := s.happy(1)
	s.propose(hp.props[0])
	s.rec.take(msgVote)
	v := s.voteOf(3, 1, hp.blocks[1]) // the leader of view 2 is validator 2
	s.deliver(3, msgVote, v)
	sent := s.rec.take(msgVote)
	require.Len(t, sent, 2, "to the leader of the view of the vote (validator 1: it makes the backup QC) and to the one of the next view")
	assert.Equal(t, []common.Address{s.h.addrs[2], s.h.addrs[1]}, []common.Address{sent[0].to, sent[1].to})
	s.deliver(1, msgVote, v)
	assert.Empty(t, s.rec.take(msgVote), "once")

	s = newRelaySceneOf(t, 4, true, bls, 1, 3) // validator 2 is not a peer
	hp = s.happy(1)
	s.propose(hp.props[0])
	s.rec.take(msgVote)
	s.rec.passedOn(msgVote)
	s.deliver(3, msgVote, s.voteOf(3, 1, hp.blocks[1]))
	sent = s.rec.take(msgVote)
	require.Len(t, sent, 1, "to the leader of the view of the vote, which is a peer")
	assert.Equal(t, s.h.addrs[1], sent[0].to)
	f := s.rec.passedOn(msgVote)
	require.Len(t, f, 1)
	assert.Equal(t, []common.Address{s.h.addrs[3], s.h.addrs[3]}, f[0].except)

	s.deliver(3, msgVote, s.strangerVote(-1, 1, hp.blocks[1].Hash()))
	assert.Empty(t, s.rec.passedOn(msgVote))
	if bls {
		// a vote which names validator 3 and which another key signed
		s.deliver(3, msgVote, s.strangerVote(3, 1, hp.blocks[1].Hash()))
		assert.Empty(t, s.rec.passedOn(msgVote), "a vote of a validator which its key did not sign")
	}
}

// This validator's own vote goes to the leader of the next view through the peers when it is not one.
func TestRelaySendsItsOwnVoteThroughThePeers(t *testing.T) { forms(t, testRelaySendsItsOwnVote) }

func testRelaySendsItsOwnVote(t *testing.T, bls bool) {
	s := newRelaySceneOf(t, 4, true, bls, 1, 3)
	hp := s.happy(1)
	s.propose(hp.props[0])
	sent := s.rec.take(msgVote)
	require.Len(t, sent, 1, "to the leader of the view (a peer)")
	assert.Equal(t, s.h.addrs[1], sent[0].to)
	f := s.rec.passedOn(msgVote)
	require.Len(t, f, 1, "and, for the leader of the next view which is not a peer, to the peers")
	assert.Empty(t, f[0].except)
}

// The votes of validators count for the validator which signed them, whoever delivered them; votes of a key which is not a
// validator count for nothing: they must never make a QC.
func TestRelayCountsTheSignerNotThePeer(t *testing.T) { forms(t, testRelayCountsTheSigner) }

func testRelayCountsTheSigner(t *testing.T, bls bool) {
	s := newRelaySceneOf(t, 4, true, bls, 1, 2, 3)
	// this validator (0) leads view 4: the votes for view 3 come to it
	hp := s.happy(3)
	for _, p := range hp.props {
		s.propose(p)
	}
	s.votes()
	counted := func() int {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		return len(s.c.votes[types.MonadProposalID(hp.blocks[3].Hash(), 3)])
	}
	waitFor(t, "the vote of this validator", 5*time.Second, func() bool { return counted() == 1 })
	s.deliver(2, msgVote, s.voteOf(1, 3, hp.blocks[3])) // the vote of 1, delivered by 2
	s.deliver(3, msgVote, s.voteOf(1, 3, hp.blocks[3])) // again, by another peer
	assert.Equal(t, 2, counted(), "validator 1 once")
	for i := 0; i < 3; i++ {
		assert.Error(t, s.try(1, msgVote, s.strangerVote(-1, 3, hp.blocks[3].Hash())), "not a validator")
		if bls && i < 2 { // validators 2 and 3 have not voted: a vote which names one and another key signed
			assert.Error(t, s.try(1, msgVote, s.strangerVote(i+2, 3, hp.blocks[3].Hash())), "names a validator and is signed by another key")
		}
	}
	assert.Equal(t, 2, counted())
	assert.Equal(t, uint64(3), s.view())
	s.deliver(1, msgVote, s.voteOf(2, 3, hp.blocks[3]))
	waitFor(t, "the QC of view 3", 5*time.Second, func() bool { return s.view() == 4 })
}

// A timeout of a validator which a peer delivers counts for the validator and is passed on once.
func TestRelayTimeouts(t *testing.T) { forms(t, testRelayTimeouts) }

func testRelayTimeouts(t *testing.T, bls bool) {
	s := newRelaySceneOf(t, 4, true, bls, 1, 2, 3)
	m := s.timeout(3, 1, nil, s.genesisQC(), s.genesisQC(), nil)
	require.NoError(t, s.c.HandleMessage(s.h.addrs[2], s.envelope(msgTimeout, m)))
	f := s.rec.passedOn(msgTimeout)
	require.Len(t, f, 1)
	assert.Equal(t, []common.Address{s.h.addrs[2], s.h.addrs[3]}, f[0].except)
	s.c.mu.Lock()
	_, has3 := s.c.timeouts[1][s.h.addrs[3]]
	_, has2 := s.c.timeouts[1][s.h.addrs[2]]
	s.c.mu.Unlock()
	assert.True(t, has3 && !has2)
	require.NoError(t, s.c.HandleMessage(s.h.addrs[1], s.envelope(msgTimeout, m)))
	assert.Empty(t, s.rec.passedOn(msgTimeout), "once")

	// a key which is not a validator: refused, nothing passed on or counted
	k, err := crypto.GenerateKey()
	require.NoError(t, err)
	bad := s.timeout(3, 1, nil, s.genesisQC(), s.genesisQC(), nil)
	if bls {
		secret, err := blst.RandKey()
		require.NoError(t, err)
		msg := blscert.Message(blscert.DomainFor(monadcert.Label, testChainConfig.ChainID, s.mc.Genesis), types.MonadTimeoutHash(s.mc.Genesis, 1, 0, 0).Bytes())
		bad.Sig = secret.Sign(msg).Marshal()
	} else {
		bad.Sig, err = crypto.Sign(types.MonadTimeoutHash(s.mc.Genesis, 1, 0, 0).Bytes(), k)
		require.NoError(t, err)
	}
	assert.Error(t, s.try(2, msgTimeout, bad))
	assert.Empty(t, s.rec.passedOn(msgTimeout))

	// without the relay: a timeout of another validator is refused as before
	n := newRelaySceneOf(t, 4, false, bls, 1, 2, 3)
	assert.Error(t, n.try(2, msgTimeout, n.timeout(3, 1, nil, n.genesisQC(), n.genesisQC(), nil)))
}

func (s *scene) tcOfTheTip(view uint64, tip *types.MonadTip, qcView uint64) *types.MonadTC {
	tc := s.tcOf(view, map[int][2]uint64{1: {tip.View, qcView}, 2: {tip.View, qcView}, 3: {tip.View, qcView}})
	tc.HighTip = tip
	require.NoError(s.t, tc.Verify(s.mc))
	return tc
}

// A TC proves itself: it is passed on once, whoever delivered it.
func TestRelayPassesATCOn(t *testing.T) { forms(t, testRelayPassesATCOn) }

func testRelayPassesATCOn(t *testing.T, bls bool) {
	s := newRelaySceneOf(t, 4, true, bls, 1, 2, 3)
	hp := s.happy(2)
	s.propose(hp.props[0])
	s.propose(hp.props[1])
	tc := s.tcOfTheTip(2, s.tip(hp.props[1]), 1)
	s.rec.passedOn(msgProposal)
	require.NoError(t, s.c.HandleMessage(s.h.addrs[1], s.envelope(msgTC, tc)))
	assert.Len(t, s.rec.passedOn(msgTC), 1)
	require.NoError(t, s.c.HandleMessage(s.h.addrs[2], s.envelope(msgTC, tc)))
	assert.Empty(t, s.rec.passedOn(msgTC), "once")
}

// The requests of the recovery which the leader of the next view signs are passed on and answered; the answer goes to the leader
// through the peers when it is not one; what a validator which is not the leader signs is refused.
func TestRelaySignedRequests(t *testing.T) { forms(t, testRelaySignedRequests) }

func testRelaySignedRequests(t *testing.T, bls bool) {
	s := newRelaySceneOf(t, 4, true, bls, 1, 2) // the leader of view 3 is validator 3, not a peer
	hp := s.happy(2)
	s.propose(hp.props[0])
	require.NoError(t, s.rec.StoreBlock(hp.blocks[2])) // the block of the tip is known, and was not voted for: this validator may give an NE
	s.votes()
	s.rec.passedOn(msgProposal)
	s.rec.passedOn(msgVote)
	tc := s.tcOfTheTip(2, s.tip(hp.props[1]), 1)
	sign := func(i int, kind uint8, to common.Address) *requestMsg {
		sig, err := crypto.Sign(s.c.requestHash(kind, to, tc).Bytes(), s.key(i))
		require.NoError(t, err)
		return &requestMsg{Kind: kind, To: to, TC: tc, Sig: sig}
	}
	// the NE request to everybody, which validator 1 delivered
	require.NoError(t, s.c.HandleMessage(s.h.addrs[1], s.envelope(msgSignedRequest, sign(3, msgNERequest, common.Address{}))))
	assert.Len(t, s.rec.passedOn(msgSignedRequest), 1, "passed on")
	ne := s.rec.passedOn(msgNE)
	require.Len(t, ne, 1, "answered, through the peers: the leader is not one")
	assert.Empty(t, s.rec.take(msgNE), "not sent to the leader")
	// the block, asked of this validator
	require.NoError(t, s.c.HandleMessage(s.h.addrs[2], s.envelope(msgSignedRequest, sign(3, msgProposalRequest, s.h.addrs[0]))))
	assert.Len(t, s.rec.passedOn(msgProposalResponse), 1, "the block goes to the leader through the peers")
	assert.Len(t, s.rec.passedOn(msgSignedRequest), 1, "the request is passed on as well")
	// the block, asked of another validator: passed on, not answered
	require.NoError(t, s.c.HandleMessage(s.h.addrs[2], s.envelope(msgSignedRequest, sign(3, msgProposalRequest, s.h.addrs[1]))))
	assert.Len(t, s.rec.passedOn(msgSignedRequest), 1)
	assert.Empty(t, s.rec.passedOn(msgProposalResponse))
	// the same request again: once
	require.NoError(t, s.c.HandleMessage(s.h.addrs[1], s.envelope(msgSignedRequest, sign(3, msgNERequest, common.Address{}))))
	assert.Empty(t, s.rec.passedOn(msgSignedRequest))

	// the signature holds the TC: the same request with another TC of the view is not the leader's (and is not passed on)
	other := *tc
	other.Entries, other.Groups = nil, nil
	swapped := &requestMsg{Kind: msgNERequest, To: s.h.addrs[2], TC: &other, Sig: sign(3, msgNERequest, s.h.addrs[2]).Sig}
	err := s.c.HandleMessage(s.h.addrs[1], s.envelope(msgSignedRequest, swapped))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "did not sign")
	assert.Empty(t, s.rec.passedOn(msgSignedRequest))

	// a request which another validator signed would have this validator give out its no-endorsement: refused
	err = s.c.HandleMessage(s.h.addrs[1], s.envelope(msgSignedRequest, sign(2, msgProposalRequest, common.Address{})))
	assert.Error(t, err)
	assert.Empty(t, s.rec.passedOn(msgSignedRequest))
	assert.Empty(t, s.rec.passedOn(msgNE))

	// without the key a signed request is a message nobody knows
	n := newRelaySceneOf(t, 4, false, bls, 1, 2, 3)
	assert.Error(t, n.try(1, msgSignedRequest, &requestMsg{Kind: msgNERequest, TC: tc, Sig: []byte{1}}))
}

// The block which answers a request is passed on by the validators which passed the request on, and by no others.
func TestRelayPassesTheAnswerOn(t *testing.T) { forms(t, testRelayPassesTheAnswerOn) }

func testRelayPassesTheAnswerOn(t *testing.T, bls bool) {
	s := newRelaySceneOf(t, 4, true, bls, 1, 2, 3)
	hp := s.happy(2)
	s.propose(hp.props[0])
	s.propose(hp.props[1])
	tc := s.tcOfTheTip(2, s.tip(hp.props[1]), 1)
	blk := hp.blocks[2]
	s.rec.passedOn(msgProposalResponse)
	require.NoError(t, s.c.HandleMessage(s.h.addrs[1], s.envelope(msgProposalResponse, blk)))
	assert.Empty(t, s.rec.passedOn(msgProposalResponse), "no request was passed on: the block is nothing to this validator")
	sig, err := crypto.Sign(s.c.requestHash(msgProposalRequest, s.h.addrs[1], tc).Bytes(), s.key(3))
	require.NoError(t, err)
	require.NoError(t, s.c.HandleMessage(s.h.addrs[2], s.envelope(msgSignedRequest, &requestMsg{Kind: msgProposalRequest, To: s.h.addrs[1], TC: tc, Sig: sig})))
	require.NoError(t, s.c.HandleMessage(s.h.addrs[1], s.envelope(msgProposalResponse, blk)))
	assert.Len(t, s.rec.passedOn(msgProposalResponse), 1)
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
			h.startAll(t)
			waitFor(t, "12 blocks", 90*time.Second, func() bool { return h.minHead() >= 12 })
			assert.GreaterOrEqual(t, h.sameChains(t, all(c.n), 3), uint64(8))
		})
	}
}

// Without the relay a ring of seven, which each validator joins to two others, does not decide: the key is what makes the difference. (A
// line of four does move a little without it since the backup QC: a validator in the middle has two peers and itself, which is a quorum of
// three, makes the QC of its view and broadcasts it. Nothing of a line goes on for long, and a quorum which no leader holds is the case of the ring.)
func TestPartialMeshWithoutRelayStops(t *testing.T) {
	n := 7
	h := newNetwork(t, n)
	h.links = func(a, b int) bool { d := (a - b + n) % n; return d == 1 || d == n-1 }
	h.startAll(t)
	time.Sleep(4 * time.Second)
	assert.Less(t, h.minHead(), uint64(3), "a ring of seven validators without the relay")
}

// A proposal is lost on its way to everybody but its leader, which voted for it, and two other validators are silent in the view:
// the quorum of timeouts is the leader's, with its tip, and four more. The leader of the next view, which does not have the
// block, recovers it and the no-endorsements by the signed requests, through the peers of a ring of 7. The chain goes on.
func TestRelayRecoveryOnARing(t *testing.T) {
	n := 7
	h := newNetwork(t, n)
	h.cfg.Relay = true
	h.links = func(a, b int) bool { d := (a - b + n) % n; return d == 1 || d == n-1 }
	var mu sync.Mutex
	var requests, answers, proposalsLost int
	lostView := uint64(0)
	silent := map[int]bool{}
	h.drop = func(from, to int, payload []byte) bool {
		var env envelope
		if rlp.DecodeBytes(payload, &env) != nil {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		switch env.Code {
		case msgSignedRequest:
			requests++
		case msgNE, msgProposalResponse:
			answers++
		case msgProposal:
			var p proposalMsg
			if rlp.DecodeBytes(env.Data, &p) != nil {
				return false
			}
			if (lostView == 0 && h.hosts[from].headBlock().NumberU64() >= 5) || (lostView != 0 && p.View == lostView) {
				if lostView == 0 {
					lostView = p.View
					leader, next := int(p.View%uint64(n)), int((p.View+1)%uint64(n))
					for i := 0; i < n && len(silent) < 2; i++ {
						if i != leader && i != next {
							silent[i] = true
						}
					}
				}
				proposalsLost++
				return true
			}
		case msgTimeout:
			var m timeoutMsg
			if rlp.DecodeBytes(env.Data, &m) == nil && lostView != 0 && m.View == lostView && silent[from] {
				return true
			}
		}
		return false
	}
	h.startAll(t)
	waitFor(t, "the chain goes past the lost proposal", 120*time.Second, func() bool { return h.minHead() >= 16 })
	h.sameChains(t, all(n), 3)
	mu.Lock()
	defer mu.Unlock()
	assert.NotZero(t, proposalsLost)
	t.Logf("view %d lost, signed requests seen %d, answers %d", lostView, requests, answers)
	assert.Greater(t, requests, 0, "the leader of the next view asked for the block and the no-endorsements")
	assert.Greater(t, answers, 0, "and got them")
}

// With the relay on, the cheap checks still come first: a vote which names no validator, or a view outside the window, costs no pairing
// (the vote is not passed on either), and a vote of a validator which holds costs one for the count and none to pass it on again.
func TestRelayBLSCheapChecksCostNoPairing(t *testing.T) {
	s := newRelaySceneOf(t, 4, true, true, 1, 2, 3)
	hp := s.happy(3)
	for _, p := range hp.props {
		s.propose(p)
	}
	s.votes()
	certs := s.c.cfg.Certs
	cost := func(from int, m *voteMsg) uint64 {
		time.Sleep(20 * time.Millisecond)
		before := certs.Pairings()
		_ = s.try(from, msgVote, m)
		time.Sleep(20 * time.Millisecond)
		return certs.Pairings() - before
	}
	hash := hp.blocks[3].Hash()
	assert.Equal(t, uint64(0), cost(2, s.strangerVote(-1, 3, hash)), "a vote which names no validator")
	far := s.voteMsg(1, 40, hash)
	assert.Equal(t, uint64(0), cost(2, far), "a vote of a view far outside the window")
	good := s.voteMsg(1, 3, hash)
	got := cost(2, good)
	assert.True(t, got >= 1, "a vote of a validator, delivered by another peer, is checked: %d", got)
	assert.Equal(t, uint64(0), cost(3, good), "the same vote again, by another peer")
}

// The leader of the next view counts a vote and passes it on towards the leader of the view of the vote, which makes the backup QC (the line
// of the relay does not reach it by the voter): validator 0 leads the view 4, validator 3 the view 3.
func TestRelayNextLeaderPassesTheVoteToTheLeaderOfTheView(t *testing.T) {
	forms(t, func(t *testing.T, bls bool) {
		s := newRelaySceneOf(t, 4, true, bls, 1, 3)
		hp := s.happy(3)
		for v := 1; v <= 3; v++ {
			s.propose(hp.props[v-1])
		}
		s.rec.take(msgVote)
		s.rec.passedOn(msgVote)
		s.deliver(1, msgVote, s.voteOf(1, 3, hp.blocks[3]))
		sent := s.rec.take(msgVote)
		require.Len(t, sent, 1)
		assert.Equal(t, s.h.addrs[3], sent[0].to, "towards the leader of the view 3, which is a peer")
		assert.Empty(t, s.rec.passedOn(msgVote), "no need of the peers")
	})
}

// The leader of a view which is not the leader of the next one counts the votes of its view, and a vote which comes after the QC is looked at
// (the evidence) and passed on: its signature is checked once, a pairing with BLS keys, not twice.
func TestRelayLateVoteIsCheckedOnce(t *testing.T) {
	s := newRelaySceneOf(t, 4, true, true, 1, 2, 3)
	s.c.cfg.Evidence = newStore() // the late vote is looked at only with the evidence on
	hp := s.happy(4)
	for v := 1; v <= 4; v++ {
		s.propose(hp.props[v-1])
	}
	// validator 0 leads the view 4 and votes for it itself: with the votes of 1 and 2 that is the QC
	s.deliver(1, msgVote, s.voteOf(1, 4, hp.blocks[4]))
	s.deliver(2, msgVote, s.voteOf(2, 4, hp.blocks[4]))
	require.Equal(t, uint64(4), s.c.Snapshot().HighQC.View, "the QC of the view 4 was made here")
	time.Sleep(20 * time.Millisecond)
	certs := s.c.cfg.Certs
	before := certs.Pairings()
	s.deliver(3, msgVote, s.voteOf(3, 4, hp.blocks[4]))
	time.Sleep(20 * time.Millisecond)
	assert.Equal(t, uint64(1), certs.Pairings()-before, "one pairing for the late vote, whatever is done with it")
}
