package monadbft

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// Every certificate of a chain with BLS keys is an aggregate and a bitmap, and the engine does what it does on a chain with signatures.

// The blocks of a network of 4, 5 and 7 validators carry QCs of the BLS form, which the rules of the header accept; the chain is the same
// for every validator, and commits.
func TestBLSHappyPath(t *testing.T) {
	for _, n := range []int{4, 5, 7} {
		n := n
		t.Run(string(rune('0'+n))+" validators", func(t *testing.T) {
			h := newNetworkBLS(t, n)
			h.lagCap = 3
			h.startAll(t)
			waitFor(t, "20 blocks", 60*time.Second, func() bool { return h.minHead() >= 20 })
			upto := h.sameChains(t, all(n), 3)
			require.GreaterOrEqual(t, upto, uint64(15))
			for _, b := range h.hosts[0].chainOf()[1 : upto+1] {
				e, err := types.CanonicalMonadExtra(b.Header())
				require.NoError(t, err)
				if e.QC.View == 0 {
					assert.True(t, e.QC.IsGenesis(h.genesis.Hash()))
					continue
				}
				assert.Empty(t, e.QC.Sigs, "the form of the chain")
				assert.NotNil(t, e.QC.Agg)
				assert.NotNil(t, e.QC.Signers)
				assert.NoError(t, h.hosts[1].b.verifyHeader(stubChain{h: h.hosts[1]}, b.Header(), nil))
			}
			for _, f := range h.hosts {
				f := f
				waitFor(t, "the 2-chain rule commits the chain but its last blocks", 30*time.Second, func() bool {
					f.mu.Lock()
					defer f.mu.Unlock()
					return f.finalized >= upto-3
				})
			}
		})
	}
}

// One validator is silent: its views time out, the others make a TC of groups, the next leader goes on with it. The TCs which crossed the
// network are of the BLS form, and verify.
func TestBLSSilentValidator(t *testing.T) {
	h := newNetworkBLS(t, 4)
	h.isolate(1, true)
	var mu sync.Mutex
	var tcs []*types.MonadTC
	h.drop = func(from, to int, payload []byte) bool {
		var env envelope
		if rlp.DecodeBytes(payload, &env) != nil {
			return false
		}
		var tc *types.MonadTC
		switch env.Code {
		case msgTC:
			var x types.MonadTC
			if rlp.DecodeBytes(env.Data, &x) == nil {
				tc = &x
			}
		case msgProposal:
			var p proposalMsg
			if rlp.DecodeBytes(env.Data, &p) == nil {
				tc = p.TC
			}
		case msgTimeout:
			var m timeoutMsg
			if rlp.DecodeBytes(env.Data, &m) == nil {
				tc = m.LastTC
			}
		}
		if tc != nil {
			mu.Lock()
			tcs = append(tcs, tc)
			mu.Unlock()
		}
		return false
	}
	h.startAll(t)
	alive := []int{0, 2, 3}
	waitFor(t, "15 blocks without validator 1", 90*time.Second, func() bool { return h.minHead(alive...) >= 15 })
	h.sameChains(t, alive, 3)
	mc := types.MonadChain{Validators: h.addrs, Genesis: h.genesis.Hash(), Certs: h.certs[0]}
	mu.Lock()
	defer mu.Unlock()
	require.NotEmpty(t, tcs, "a view timed out")
	for _, tc := range tcs {
		assert.Empty(t, tc.Entries)
		assert.NotEmpty(t, tc.Groups)
		assert.NoError(t, tc.Verify(mc))
	}
}

// A validator which restarts takes up from its safety data, which holds certificates of the BLS form.
func TestBLSRestart(t *testing.T) {
	h := newNetworkBLS(t, 4)
	h.startAll(t)
	waitFor(t, "6 blocks", 30*time.Second, func() bool { return h.minHead() >= 6 })
	f := h.hosts[1]
	f.halt()
	f.mu.Lock()
	state := append([]byte{}, f.state...)
	f.mu.Unlock()
	require.NotEmpty(t, state)
	var saved safety
	require.NoError(t, rlp.DecodeBytes(state, &saved))
	require.NotNil(t, saved.HighQC)
	assert.True(t, saved.HighQC.View == 0 || saved.HighQC.HasBLS())
	at := h.hosts[0].headBlock().NumberU64()
	waitFor(t, "the others go on", 90*time.Second, func() bool { return h.minHead(0, 2, 3) >= at+6 })
	f.start(t)
	waitFor(t, "it is level again", 90*time.Second, func() bool { return f.headBlock().NumberU64() >= at+6 })
	waitFor(t, "5 more blocks on all", 90*time.Second, func() bool { return h.minHead() >= at+11 })
	h.sameChains(t, all(4), 3)
}

// The safety data of the other form is refused at the start, and the validator says so and does not take part: its first message would be
// refused by every other validator, and it would have voted.
func TestSafetyDataOfTheOtherFormIsRefused(t *testing.T) {
	run := func(t *testing.T, from, to bool) {
		h := newNetworkOf(t, 4, from)
		h.startAll(t)
		waitFor(t, "8 blocks", 60*time.Second, func() bool { return h.minHead() >= 8 })
		h.hosts[1].halt()
		h.hosts[1].mu.Lock()
		state := append([]byte{}, h.hosts[1].state...)
		h.hosts[1].mu.Unlock()
		var s safety
		require.NoError(t, rlp.DecodeBytes(state, &s))
		require.True(t, s.HighQC.View > 0 || s.LocalTip != nil || s.LastTC != nil)
		other := newSceneOf(t, 4, to)
		other.c.Stop()
		other.rec.state = state
		c := NewCore(other.rec, Config{RoundTimeout: time.Hour, Certs: other.c.cfg.Certs})
		err := c.Start(other.h.genesis)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "does not hold on this chain")
	}
	t.Run("signatures to BLS", func(t *testing.T) { run(t, false, true) })
	t.Run("BLS to signatures", func(t *testing.T) { run(t, true, false) })
}

// Each certificate of the safety data is checked at the start, not only the first: a file whose QC holds and whose tip, or last TC, is of
// the other form is refused, and says which one.
func TestSafetyDataChecksEachCertificate(t *testing.T) {
	plain := newScene(t, 4)
	hp := plain.happy(3)
	tip := plain.tip(hp.props[2])
	tc := plain.tcOf(4, map[int][2]uint64{1: {0, 2}, 2: {0, 2}, 3: {0, 2}})
	tc.HighQC = hp.qcs[2]
	plain.c.Stop()
	for name, c := range map[string]struct {
		s    safety
		want string
	}{
		"tip": {safety{View: 4, LocalTip: tip}, "a tip which does not hold"},
		"TC":  {safety{View: 5, LastTC: tc}, "a TC which does not hold"},
		"QC":  {safety{View: 4, HighQC: hp.qcs[2]}, "a QC which does not hold"},
	} {
		c := c
		t.Run(name, func(t *testing.T) {
			b := newSceneBLS(t, 4)
			b.c.Stop()
			c.s.HighQC = nonNilQC(c.s.HighQC, b.h.genesis.Hash())
			data, err := rlp.EncodeToBytes(&c.s)
			require.NoError(t, err)
			b.rec.state = data
			core := NewCore(b.rec, Config{RoundTimeout: time.Hour, Certs: b.c.cfg.Certs})
			err = core.Start(b.h.genesis)
			require.Error(t, err)
			assert.Contains(t, err.Error(), c.want)
		})
	}
}

func nonNilQC(qc *types.MonadQC, genesis common.Hash) *types.MonadQC {
	if qc != nil {
		return qc
	}
	return &types.MonadQC{View: 0, BlockHash: genesis}
}

// A node whose BLS key is not the one registered for its address does not take part: the votes it signed would count for nobody.
func TestTheKeyOfAnotherValidatorDoesNotSign(t *testing.T) {
	h := newNetworkBLS(t, 4)
	f := h.hosts[2]
	wrong, err := New(h.cfg, f.key, nil, "", WithBLS(testChainConfig.ChainID, h.secrets[3]))
	require.NoError(t, err)
	wrong.period = 0
	f.b = wrong
	wrong.mu.Lock()
	require.NoError(t, wrong.startWith(f.headBlock(), f))
	wrong.mu.Unlock()
	assert.Nil(t, wrong.core, "the core does not run")
	// the key of a stranger, and no key at all
	stranger, err := blst.RandKey()
	require.NoError(t, err)
	w2, err := New(h.cfg, f.key, nil, "", WithBLS(testChainConfig.ChainID, stranger))
	require.NoError(t, err)
	w2.mu.Lock()
	require.NoError(t, w2.startWith(f.headBlock(), f))
	w2.mu.Unlock()
	assert.Nil(t, w2.core)
	w3, err := New(h.cfg, f.key, nil, "", WithBLS(testChainConfig.ChainID, nil))
	require.NoError(t, err)
	w3.mu.Lock()
	require.NoError(t, w3.startWith(f.headBlock(), f))
	w3.mu.Unlock()
	assert.Nil(t, w3.core)
	// a signing core of the node which has the key does run
	good := h.hosts[0]
	good.start(t)
	assert.NotNil(t, good.b.core)
}

// A chain with bls-keys needs the chain id, and every proof is checked when the engine is made.
func TestNewChecksTheKeys(t *testing.T) {
	h := newNetworkBLS(t, 4)
	_, err := New(h.cfg, h.hosts[0].key, nil, "")
	assert.Error(t, err, "no chain id")
	bad := *h.cfg
	bad.BLSKeys = map[common.Address]params.BLSKey{}
	for a, k := range h.cfg.BLSKeys {
		bad.BLSKeys[a] = k
	}
	other := h.addrs[1]
	bad.BLSKeys[h.addrs[0]] = params.BLSKey{Key: bad.BLSKeys[h.addrs[0]].Key, Proof: bad.BLSKeys[other].Proof}
	_, err = New(&bad, h.hosts[0].key, nil, "", WithBLS(testChainConfig.ChainID, h.secrets[0]))
	assert.Error(t, err, "a proof of another validator")
	_, err = New(h.cfg, h.hosts[0].key, nil, "", WithBLS(testChainConfig.ChainID, h.secrets[0]))
	assert.NoError(t, err)
}

// What a validator sends names its signer on a chain with BLS keys, and only there; the form is checked before anything.
func TestMessageFormOfTheChain(t *testing.T) {
	for _, bls := range []bool{false, true} {
		bls := bls
		name := map[bool]string{false: "signatures", true: "bls"}[bls]
		t.Run(name, func(t *testing.T) {
			s := newSceneOf(t, 4, bls)
			hp := s.happy(3) // this validator leads view 4
			for _, p := range hp.props {
				s.propose(p)
			}
			s.votes()
			hash := hp.blocks[3].Hash()
			good := s.voteMsg(1, 3, hash)
			if bls {
				require.NotEqual(t, common.Address{}, good.Signer)
			} else {
				require.Equal(t, common.Address{}, good.Signer)
			}
			// the vote of the other form
			other := &voteMsg{View: 3, BlockHash: hash}
			if bls {
				other.Sig, _ = crypto.Sign(types.MonadVoteHash(3, hash).Bytes(), s.key(1))
			} else {
				other.Sig, other.Signer = good.Sig, s.h.addrs[1]
			}
			assert.Error(t, s.try(1, msgVote, other), "a vote of the other form")
			// a signer written as the zero address (21 bytes more, the same message) is not the encoding of the message
			if !bls {
				type longVote struct {
					View      uint64
					BlockHash common.Hash
					Sig       []byte
					Signer    common.Address
				}
				assert.Error(t, s.try(1, msgVote, &longVote{View: 3, BlockHash: hash, Sig: good.Sig}), "a zero signer written out")
			}
			// the same for a no-endorsement and a timeout
			ne := s.neMsg(1, 4, 2)
			if bls {
				ne.Signer = common.Address{}
			} else {
				ne.Signer = s.h.addrs[1]
			}
			assert.Error(t, s.try(1, msgNE, ne), "a no-endorsement of the other form")
			to := s.timeout(1, 3, nil, hp.qcs[2], hp.qcs[2], nil)
			if bls {
				to.Signer = common.Address{}
			} else {
				to.Signer = s.h.addrs[1]
			}
			assert.Error(t, s.try(1, msgTimeout, to), "a timeout of the other form")
			assert.Equal(t, uint64(3), s.view(), "nothing of it counted")
		})
	}
}

// On a chain without BLS keys a vote, a timeout and a no-endorsement are refused when they write the optional Signer as the zero address
// (the same message, 21 bytes more: a second payload which the relay would count as another one), and are not refused for that reason
// when they leave it out. The refusal is errBadMessage, so that it is told apart from any other.
func TestZeroSignerWrittenOutIsRefused(t *testing.T) {
	s := newScene(t, 4)
	hp := s.happy(3)
	for _, p := range hp.props {
		s.propose(p)
	}
	s.votes()
	hash := hp.blocks[3].Hash()
	zero := common.Address{}

	vote := s.voteMsg(1, 3, hash)
	type longVote struct {
		View      uint64
		BlockHash common.Hash
		Sig       []byte
		Signer    common.Address
	}
	assert.True(t, errors.Is(s.try(1, msgVote, &longVote{View: 3, BlockHash: hash, Sig: vote.Sig, Signer: zero}), errBadMessage), "vote")
	assert.False(t, errors.Is(s.try(1, msgVote, vote), errBadMessage), "the same vote without the item")

	ne := s.neMsg(1, 4, 2)
	type longNE struct {
		View   uint64
		QCView uint64
		Sig    []byte
		Signer common.Address
	}
	assert.True(t, errors.Is(s.try(1, msgNE, &longNE{View: ne.View, QCView: ne.QCView, Sig: ne.Sig, Signer: zero}), errBadMessage), "no-endorsement")
	assert.False(t, errors.Is(s.try(1, msgNE, ne), errBadMessage), "the same no-endorsement without the item")

	to := s.timeout(1, 3, nil, hp.qcs[2], hp.qcs[2], nil)
	type longTimeout struct {
		View    uint64
		Tip     *types.MonadTip `rlp:"nil"`
		TipVote []byte
		QC      *types.MonadQC `rlp:"nil"`
		LastQC  *types.MonadQC `rlp:"nil"`
		LastTC  *types.MonadTC `rlp:"nil"`
		Sig     []byte
		Signer  common.Address
	}
	assert.True(t, errors.Is(s.try(1, msgTimeout, &longTimeout{View: to.View, Tip: to.Tip, TipVote: to.TipVote, QC: to.QC, LastQC: to.LastQC, LastTC: to.LastTC, Sig: to.Sig, Signer: zero}), errBadMessage), "timeout")
	assert.False(t, errors.Is(s.try(1, msgTimeout, to), errBadMessage), "the same timeout without the item")
}

// A vote counts for the validator which signed it, once, and a vote of a validator which names another is refused before its signature is
// looked at (no relay: the signer is the peer).
func TestBLSVotesNameTheirSigner(t *testing.T) {
	s := newSceneBLS(t, 4)
	hp := s.happy(3)
	for _, p := range hp.props {
		s.propose(p)
	}
	s.votes()
	hash := hp.blocks[3].Hash()
	counted := func() int {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		return len(s.c.votes[types.MonadProposalID(hash, 3)])
	}
	waitFor(t, "the vote of this validator", 5*time.Second, func() bool { return counted() == 1 })
	v1 := s.voteMsg(1, 3, hash)
	assert.Error(t, s.try(2, msgVote, v1), "the vote of 1 delivered by 2, without a relay")
	assert.Equal(t, 1, counted())
	require.NoError(t, s.try(1, msgVote, v1))
	require.NoError(t, s.try(1, msgVote, v1), "twice: nothing")
	assert.Equal(t, 2, counted())
	// the vote of 2 which names 3
	bad := s.voteMsg(2, 3, hash)
	bad.Signer = s.h.addrs[3]
	assert.Error(t, s.try(3, msgVote, bad), "signed by 2, named 3")
	assert.Equal(t, 2, counted())
	// a vote for another block than the signature is for
	bad = s.voteMsg(2, 3, hash)
	bad.BlockHash = common.Hash{7}
	assert.Error(t, s.try(2, msgVote, bad))
	// a stranger's address
	bad = s.strangerVote(-1, 3, hash)
	assert.Error(t, s.try(2, msgVote, bad))
	assert.Equal(t, 2, counted())
	require.NoError(t, s.try(2, msgVote, s.voteMsg(2, 3, hash)))
	waitFor(t, "the QC of view 3 is made, and this validator, the leader of view 4, goes on", 5*time.Second, func() bool { return s.view() == 4 })
	qc := s.c.Snapshot().HighQC
	assert.Equal(t, uint64(3), qc.View)
	assert.True(t, qc.HasBLS())
	assert.Empty(t, qc.Sigs)
	assert.NoError(t, s.mc.VerifyQC(qc))
}

// A timeout names its signer, and the tip vote has to be the same validator's.
func TestBLSTimeoutAndTipVote(t *testing.T) {
	s := newSceneBLS(t, 4)
	hp := s.happy(2)
	s.propose(hp.props[0])
	s.propose(hp.props[1])
	s.votes()
	tip2 := s.tip(hp.props[1])
	good := s.timeout(1, 3, tip2, nil, hp.qcs[2], nil)
	require.NoError(t, s.c.HandleMessage(s.h.addrs[1], s.envelope(msgTimeout, good)))

	cases := map[string]func(m *timeoutMsg){
		"a tip vote of another validator": func(m *timeoutMsg) { m.TipVote, _ = s.voteSig(3, 3, tip2.Header.Hash()) },
		"a tip vote of another view":      func(m *timeoutMsg) { m.TipVote, _ = s.voteSig(2, 4, tip2.Header.Hash()) },
		"an ECDSA tip vote": func(m *timeoutMsg) {
			m.TipVote, _ = crypto.Sign(types.MonadVoteHash(3, tip2.Header.Hash()).Bytes(), s.key(2))
		},
		"a timeout of another validator": func(m *timeoutMsg) { m.Sig, _ = s.timeoutSig(3, 3, tip2.View, 1) },
		"a timeout for another tip view": func(m *timeoutMsg) { m.Sig, _ = s.timeoutSig(2, 3, tip2.View+1, 1) },
		"a timeout for another QC view":  func(m *timeoutMsg) { m.Sig, _ = s.timeoutSig(2, 3, tip2.View, 0) },
		"another name":                   func(m *timeoutMsg) { m.Signer = s.h.addrs[3] },
	}
	for name, mutate := range cases {
		m := s.timeout(2, 3, tip2, nil, hp.qcs[2], nil)
		mutate(m)
		assert.Error(t, s.try(2, msgTimeout, m), name)
	}
	// a valid TipVote with a bad timeout signature
	m := s.timeout(2, 3, tip2, nil, hp.qcs[2], nil)
	m.Sig, _ = s.timeoutSig(2, 3, tip2.View, 0)
	assert.Error(t, s.try(2, msgTimeout, m))
	s.c.mu.Lock()
	n := len(s.c.timeouts[3])
	s.c.mu.Unlock()
	assert.Equal(t, 1, n, "only the good timeout counts")
	// a certificate of the other form inside a timeout: the QC of the view before as signatures
	ecdsaQC := &types.MonadQC{View: 2, BlockHash: hp.blocks[2].Hash()}
	for _, i := range []int{0, 1, 2} {
		sig, _ := crypto.Sign(types.MonadVoteHash(2, hp.blocks[2].Hash()).Bytes(), s.key(i))
		ecdsaQC.Sigs = append(ecdsaQC.Sigs, sig)
	}
	m = s.timeout(2, 3, tip2, nil, ecdsaQC, nil)
	assert.Error(t, s.try(2, msgTimeout, m), "a LastQC of signatures on a chain with BLS keys")
	// a tip whose header has an ECDSA QC
	ecdsaTipHeader := s.block(hp.blocks[1], 3, ecdsaQC)
	tipE := &types.MonadTip{Header: ecdsaTipHeader.Header(), View: 3}
	tipE.Sig, _ = crypto.Sign(tipE.ProposalID().Bytes(), s.key(3))
	m = s.timeout(2, 3, tipE, nil, hp.qcs[2], nil)
	assert.Error(t, s.try(2, msgTimeout, m), "a tip with a header QC of signatures")
}

// The header of the other form is refused by the rules of the header, in both directions, and the genesis QC with junk with it.
func TestHeaderOfTheOtherForm(t *testing.T) {
	sb := newSceneBLS(t, 4)
	se := newScene(t, 4)
	hpb, hpe := sb.happy(2), se.happy(2)
	chainB, chainE := stubChain{h: sb.rec.fakeHost}, stubChain{h: se.rec.fakeHost}
	bb, be := sb.h.hosts[0].b, se.h.hosts[0].b
	require.NoError(t, sb.rec.StoreBlock(hpb.blocks[1]))
	require.NoError(t, se.rec.StoreBlock(hpe.blocks[1]))
	require.NoError(t, bb.verifyHeader(chainB, hpb.blocks[2].Header(), nil))
	require.NoError(t, be.verifyHeader(chainE, hpe.blocks[2].Header(), nil))
	// the header of a BLS chain on a chain with signatures: the QC has BLS fields
	assert.Error(t, be.verifyHeader(chainE, sb.block(hpe.blocks[1], 2, hpb.qcs[1]).Header(), nil))
	// and the other way
	assert.Error(t, bb.verifyHeader(chainB, se.block(hpb.blocks[1], 2, hpe.qcs[1]).Header(), nil))
	// the genesis QC with an empty aggregate
	junk := sb.genesisQC()
	junk.Agg = []byte{}
	assert.Error(t, bb.verifyHeader(chainB, sb.block(sb.h.genesis, 1, junk).Header(), nil))
	assert.NoError(t, bb.verifyHeader(chainB, hpb.blocks[1].Header(), nil))
	// a trailing item in the extra data
	h := hpb.blocks[2].Header()
	h2 := types.CopyHeader(h)
	h2.Extra = append(append([]byte{}, h.Extra...), 0x80)
	err := bb.verifyHeader(chainB, h2, nil)
	assert.True(t, errors.Is(err, errInvalidExtra), "a trailing item in the extra data: %v", err)
}

// BLS keys with the relay on a ring of seven: the votes, the timeouts and the signed requests of the recovery go through the peers.
func TestBLSRelayRing(t *testing.T) {
	n := 7
	h := newNetworkBLS(t, n)
	h.cfg.Relay = true
	h.links = func(a, b int) bool { d := (a - b + n) % n; return d == 1 || d == n-1 }
	h.startAll(t)
	waitFor(t, "12 blocks", 120*time.Second, func() bool { return h.minHead() >= 12 })
	assert.GreaterOrEqual(t, h.sameChains(t, all(n), 3), uint64(8))
}

// The order of the checks in the BLS path is the cost of a hostile message: what can be refused from the shape, the claimed signer, the
// peer or a signer which has been counted already is refused without a pairing (the certifier counts them), and a message which holds
// costs the pairings of its signatures (a vote or a no-endorsement one, a timeout two: the timeout and its tip vote).
func TestBLSCheapChecksCostNoPairing(t *testing.T) {
	s := newSceneBLS(t, 4)
	hp := s.happy(3)
	for _, p := range hp.props {
		s.propose(p)
	}
	s.votes()
	hash := hp.blocks[3].Hash()
	certs := s.c.cfg.Certs
	stranger := common.Address{9, 9}
	// every message below is delivered by a validator which is not this one; a delivery costs what the certifier counted
	cost := func(from int, code uint8, m interface{}) uint64 {
		time.Sleep(20 * time.Millisecond) // the goroutines of the core (its own vote) have done their checks
		before := certs.Pairings()
		_ = s.try(from, code, m)
		time.Sleep(20 * time.Millisecond)
		return certs.Pairings() - before
	}

	// votes
	good := s.voteMsg(1, 3, hash)
	named := *good
	named.Signer = stranger
	assert.Equal(t, uint64(0), cost(1, msgVote, &named), "a vote which names a signer which is no validator")
	named.Signer = s.h.addrs[2]
	assert.Equal(t, uint64(0), cost(1, msgVote, &named), "a vote which names another validator than the peer (no relay)")
	assert.Equal(t, uint64(1), cost(1, msgVote, good), "a vote which holds")
	assert.Equal(t, uint64(0), cost(1, msgVote, good), "the same vote again")
	bad := s.voteMsg(2, 3, hash)
	bad.Sig = append([]byte{}, bad.Sig...)
	bad.Sig[0] ^= 0xff
	assert.Equal(t, uint64(1), cost(2, msgVote, bad), "a vote of a wrong signature is checked (and does not mark its signer)")
	assert.Equal(t, uint64(1), cost(2, msgVote, bad), "... and again: the limit of this cost is the window and the link, as the docs say")
	assert.Equal(t, uint64(1), cost(2, msgVote, s.voteMsg(2, 3, hash)), "the vote of the same validator which holds is still counted")

	// no-endorsements
	ne := s.neMsg(1, 4, 2)
	namedNE := *ne
	namedNE.Signer = stranger
	assert.Equal(t, uint64(0), cost(1, msgNE, &namedNE), "an NE which names a signer which is no validator")
	namedNE.Signer = s.h.addrs[3]
	assert.Equal(t, uint64(0), cost(1, msgNE, &namedNE), "an NE which names another validator than the peer")

	// timeouts, on a scene where a timeout of view 3 with a tip holds
	s2 := newSceneBLS(t, 4)
	hp2 := s2.happy(2)
	s2.propose(hp2.props[0])
	s2.propose(hp2.props[1])
	s2.votes()
	tip2 := s2.tip(hp2.props[1])
	certs2 := s2.c.cfg.Certs
	cost2 := func(from int, m interface{}) uint64 {
		time.Sleep(20 * time.Millisecond)
		before := certs2.Pairings()
		_ = s2.try(from, msgTimeout, m)
		time.Sleep(20 * time.Millisecond)
		return certs2.Pairings() - before
	}
	to := s2.timeout(1, 3, tip2, nil, hp2.qcs[2], nil)
	namedTO := *to
	namedTO.Signer = stranger
	assert.Equal(t, uint64(0), cost2(1, &namedTO), "a timeout which names a signer which is no validator")
	namedTO.Signer = s2.h.addrs[2]
	assert.Equal(t, uint64(0), cost2(1, &namedTO), "a timeout which names another validator than the peer")
	got := cost2(1, to)
	assert.True(t, got >= 2, "a timeout which holds costs at least its signature and its tip vote: %d", got)
	assert.Equal(t, uint64(0), cost2(1, to), "the same timeout again (no relay)")
}

// The same for the no-endorsements which a leader collects (it is the leader of view 4 and lacks the block of the high tip).
func TestBLSNEsCostNoPairing(t *testing.T) {
	s := newSceneBLS(t, 4)
	hp := s.happy(3)
	s.propose(hp.props[0])
	s.propose(hp.props[1])
	s.votes()
	tip3 := s.tip(hp.props[2])
	s.tipTimeouts(3, tip3, hp.qcs[2], 1, 2, 3)
	require.Equal(t, uint64(4), s.view())
	certs := s.c.cfg.Certs
	cost := func(from int, m *neMsg) uint64 {
		time.Sleep(20 * time.Millisecond)
		before := certs.Pairings()
		_ = s.try(from, msgNE, m)
		time.Sleep(20 * time.Millisecond)
		return certs.Pairings() - before
	}
	ne := s.neMsg(1, 4, 2)
	named := *ne
	named.Signer = common.Address{9, 9}
	assert.Equal(t, uint64(0), cost(1, &named), "an NE which names a signer which is no validator")
	named.Signer = s.h.addrs[2]
	assert.Equal(t, uint64(0), cost(1, &named), "an NE which names another validator than the peer")
	assert.Equal(t, uint64(1), cost(1, ne), "an NE which holds")
	assert.Equal(t, uint64(0), cost(1, ne), "the same NE again")
}
