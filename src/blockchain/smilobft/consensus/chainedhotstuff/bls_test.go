package chainedhotstuff

import (
	"crypto/ecdsa"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/jcert"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// checkBLSChain checks that every block from the second on has a QC of the BLS form, no signatures, and one chain on all the nodes.
func checkBLSChain(t *testing.T, h *hub, upto uint64, of []int) {
	t.Helper()
	chain := h.hosts[of[0]].chainOf()
	require.GreaterOrEqual(t, uint64(len(chain)), upto+1)
	for _, b := range chain[2 : upto+1] {
		e, err := types.ExtractJolteonExtra(b.Header())
		require.NoError(t, err)
		assert.Empty(t, e.QC.Sigs, "no signatures in the QC of the block of round %d", e.Round)
		assert.NotNil(t, e.QC.Agg)
		assert.NotNil(t, e.QC.Signers)
		if e.TC != nil {
			assert.Empty(t, e.TC.Entries)
			assert.NotEmpty(t, e.TC.Groups)
		}
		enc, err := rlp.EncodeToBytes(e.QC)
		require.NoError(t, err)
		assert.Less(t, len(enc), 200, "a QC of the BLS form is one aggregate and a bitmap")
	}
}

func TestBLSHappyPath(t *testing.T) {
	for _, n := range []int{1, 4, 5, 7} {
		n := n
		t.Run(string(rune('0'+n))+" validators", func(t *testing.T) {
			h := newNetworkBLS(t, n)
			h.startAll(t)
			waitFor(t, "20 blocks", 60*time.Second, func() bool { return h.minHead() >= 20 })
			upto := h.sameChains(t, all(n), 3)
			require.GreaterOrEqual(t, upto, uint64(15))
			checkBLSChain(t, h, upto, all(n))
			// a timeout in the last rounds (a loaded machine has some) delays the commit until three rounds in a row are certified: the chain goes on
			// and the commit follows, so it is waited for
			for _, f := range h.hosts {
				f := f
				waitFor(t, "the 3-chain rule finalizes the chain but its last blocks", 30*time.Second, func() bool {
					f.mu.Lock()
					defer f.mu.Unlock()
					return f.finalized >= upto-4
				})
			}
		})
	}
}

func TestBLSSilentValidatorMakesTCWithGroups(t *testing.T) {
	h := newNetworkBLS(t, 4)
	h.isolate(1, true)
	h.startAll(t)
	alive := []int{0, 2, 3}
	waitFor(t, "15 blocks without validator 1", 60*time.Second, func() bool { return h.minHead(alive...) >= 15 })
	h.sameChains(t, alive, 3)
	chain := h.hosts[0].chainOf()
	assert.Greater(t, blocksWithTC(chain), 0, "the rounds of the silent validator went by TC")
	checkBLSChain(t, h, 12, alive)
}

func TestBLSTwoSilentInARow(t *testing.T) {
	h := newNetworkBLS(t, 7)
	h.isolate(2, true)
	h.isolate(3, true)
	h.startAll(t)
	alive := []int{0, 1, 4, 5, 6}
	waitFor(t, "12 blocks", 90*time.Second, func() bool { return h.minHead(alive...) >= 12 })
	h.sameChains(t, alive, 3)
}

func TestBLSNoQuorumStopsAndResumes(t *testing.T) {
	h := newNetworkBLS(t, 4)
	h.startAll(t)
	waitFor(t, "5 blocks", 30*time.Second, func() bool { return h.minHead() >= 5 })
	h.isolate(2, true)
	h.isolate(3, true)
	time.Sleep(500 * time.Millisecond)
	frozen := h.minHead(0, 1)
	time.Sleep(2 * time.Second)
	assert.LessOrEqual(t, h.minHead(0, 1), frozen+1, "two of four validators made blocks")
	h.isolate(2, false)
	h.isolate(3, false)
	waitFor(t, "the chain goes on", 60*time.Second, func() bool { return h.minHead() >= frozen+6 })
	h.sameChains(t, all(4), 3)
}

// A validator which restarts takes up from its safety data, which holds QCs of the BLS form.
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
	at := h.hosts[0].headBlock().NumberU64()
	waitFor(t, "the others go on", 60*time.Second, func() bool { return h.minHead(0, 2, 3) >= at+6 })
	f.start(t)
	waitFor(t, "it is level again", 60*time.Second, func() bool { return f.headBlock().NumberU64() >= at+6 })
	waitFor(t, "5 more blocks on all", 60*time.Second, func() bool { return h.minHead() >= at+11 })
	h.sameChains(t, all(4), 3)
}

// The relay on a line of validators, with BLS votes naming their signers: they are passed on and counted for who signed them.
func TestBLSRelayOnALine(t *testing.T) {
	h := newNetworkBLS(t, 4)
	h.cfg.Relay = true
	h.links = func(a, b int) bool { return a-b == 1 || b-a == 1 }
	h.startAll(t)
	waitFor(t, "15 blocks on a line", 90*time.Second, func() bool { return h.minHead() >= 15 })
	h.sameChains(t, all(4), 3)
	checkBLSChain(t, h, 12, all(4))
}

// A safety file of the other form of certificates is refused at start.
func TestBLSSafetyFileOfTheOtherFormIsRefused(t *testing.T) {
	plain := newNetwork(t, 4)
	plain.startAll(t)
	waitFor(t, "6 blocks", 30*time.Second, func() bool { return plain.minHead() >= 6 })
	plain.hosts[1].halt()
	plain.hosts[1].mu.Lock()
	state := append([]byte{}, plain.hosts[1].state...)
	plain.hosts[1].mu.Unlock()
	require.NotEmpty(t, state)

	bls := newNetworkBLS(t, 4)
	rec := &recorder{fakeHost: bls.hosts[0]}
	certs, err := bls.hosts[0].b.certifier(bls.genesis.Hash())
	require.NoError(t, err)
	rec.state = state
	c := NewCore(rec, Config{BlockPeriod: 0, RoundTimeout: time.Hour, Certs: certs})
	err = c.Start(bls.genesis)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "safety data")
}

// ---------------------------------------------------------------------------------------------------------------------
// The rules, one at a time, on a scene whose core has the BLS form.

func newSceneBLS(t testing.TB, n int) *scene {
	h := newNetworkBLS(t, n)
	rec := &recorder{fakeHost: h.hosts[0]}
	certs, err := h.hosts[0].b.certifier(h.genesis.Hash())
	require.NoError(t, err)
	c := NewCore(rec, Config{BlockPeriod: 0, RoundTimeout: time.Hour, Certs: certs})
	require.NoError(t, c.Start(h.genesis))
	t.Cleanup(c.Stop)
	return &scene{t: t, h: h, rec: rec, c: c, byRound: map[uint64]*types.Block{0: h.genesis}}
}

func (s *scene) certsOf(i int) *jcert.Certifier {
	c, err := s.h.hosts[i].b.certifier(s.h.genesis.Hash())
	require.NoError(s.t, err)
	return c
}

func (s *scene) qcBLS(b *types.Block, round uint64, signers ...int) *types.JolteonQC {
	if round == 0 {
		return &types.JolteonQC{Round: 0, Hash: b.Hash()}
	}
	votes := map[common.Address][]byte{}
	for _, i := range signers {
		votes[s.h.addrs[i]] = s.certsOf(i).SignVote(round, b.Hash())
	}
	qc, err := s.certsOf(0).BuildQC(round, b.Hash(), votes)
	require.NoError(s.t, err)
	return qc
}

func (s *scene) voteBLS(i int, round uint64, hash common.Hash) *voteMsg {
	return &voteMsg{Round: round, Hash: hash, Sig: s.certsOf(i).SignVote(round, hash), Signer: s.h.addrs[i]}
}

func (s *scene) timeoutBLS(i int, round uint64, high *types.JolteonQC) *timeoutMsg {
	return &timeoutMsg{Round: round, HighQC: high, Sig: s.certsOf(i).SignTimeout(round, high.Round), Signer: s.h.addrs[i]}
}

// timeoutsOf are the timeouts of the validators for the round, all with the highest QC g.
func (s *scene) timeoutsOf(round uint64, g *types.JolteonQC, who ...int) []jcert.Timeout {
	var out []jcert.Timeout
	for _, i := range who {
		out = append(out, jcert.Timeout{Signer: s.h.addrs[i], HighQCRound: g.Round, Sig: s.certsOf(i).SignTimeout(round, g.Round)})
	}
	return out
}

func (s *scene) votedIn(round uint64) int {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	return len(s.c.voted[round])
}

// a round whose next round this core leads
func (s *scene) roundBeforeMine() uint64 {
	for r := uint64(1); r < 4*uint64(len(s.h.addrs)); r++ {
		if s.c.leader(r+1) == s.c.addr && s.c.leader(r) != s.c.addr {
			return r
		}
	}
	s.t.Fatal("no round before one of this validator")
	return 0
}

// A vote of the BLS form counts for the validator which signed it, once, and only if its signature holds.
func TestBLSVotesAtTheLeader(t *testing.T) {
	s := newSceneBLS(t, 4)
	r := s.roundBeforeMine()
	// a block of that round, which the core has: the QC of its votes is taken only for a block it holds
	g := s.qcBLS(s.h.genesis, 0)
	skip, err := s.certsOf(0).BuildTC(r-1, s.timeoutsOf(r-1, g, 0, 1, 2, 3), g)
	require.NoError(t, err)
	blk := s.block(s.h.genesis, r, g, skip)
	require.NoError(t, s.rec.StoreBlock(blk))
	hash := blk.Hash()
	forged := []*voteMsg{
		{Round: r, Hash: hash, Sig: s.certsOf(1).SignVote(r, hash), Signer: s.h.addrs[2]},                                // names another validator
		{Round: r, Hash: hash, Sig: s.certsOf(1).SignVote(r, hash), Signer: common.Address{9}},                           // a stranger
		{Round: r, Hash: hash, Sig: s.certsOf(1).SignVote(r+1, hash), Signer: s.h.addrs[1]},                              // another round
		{Round: r, Hash: hash, Sig: s.certsOf(1).SignVote(r, common.Hash{1}), Signer: s.h.addrs[1]},                      // another block
		{Round: r, Hash: hash, Sig: s.certsOf(1).SignTimeout(r, 0), Signer: s.h.addrs[1]},                                // a timeout signature
		{Round: r, Hash: hash, Sig: make([]byte, 65), Signer: s.h.addrs[1]},                                              // an ECDSA sized signature
		{Round: r, Hash: hash, Sig: s.certsOf(1).SignVote(r, hash)},                                                      // names nobody
		{Round: r, Hash: hash, Sig: mustSign(t, types.JolteonVoteHash(r, hash), s.h.hosts[1].key), Signer: s.h.addrs[1]}, // ECDSA
	}
	for i, v := range forged {
		s.feed(1, msgVote, v)
		assert.Equal(t, 0, s.votedIn(r), "forged vote %d took the place of a validator", i)
	}
	// a quorum of valid ones makes the QC, of the BLS form; one twice counts once
	s.feed(1, msgVote, s.voteBLS(1, r, hash))
	s.feed(1, msgVote, s.voteBLS(1, r, hash))
	assert.Equal(t, 1, s.votedIn(r))
	s.feed(2, msgVote, s.voteBLS(2, r, hash))
	assert.Equal(t, uint64(0), s.c.Snapshot().QCHigh.Round, "two of four are not a quorum")
	s.feed(3, msgVote, s.voteBLS(3, r, hash))
	qc := s.c.Snapshot().QCHigh
	require.Equal(t, r, qc.Round)
	assert.Empty(t, qc.Sigs)
	assert.NotNil(t, qc.Agg)
	assert.NoError(t, s.certsOf(0).VerifyQC(qc))
}

func mustSign(t testing.TB, hash common.Hash, key *ecdsa.PrivateKey) []byte {
	sig, err := crypto.Sign(hash.Bytes(), key)
	require.NoError(t, err)
	return sig
}

// A timeout of the BLS form counts for who signed it; the TC of a quorum has a group for each round of the highest QC.
func TestBLSTimeoutsMakeATCWithGroups(t *testing.T) {
	s := newSceneBLS(t, 4)
	g := s.qcBLS(s.h.genesis, 0)
	r := s.round() + 1 // a timeout names a QC of a round below its own: round 2 may name the QC of round 1
	// a certified block of round 1 which validator 3 has seen and the others have not
	b1 := s.block(s.h.genesis, 1, g, nil)
	require.NoError(t, s.rec.StoreBlock(b1)) // the block of the QC which the TC names is known, or the round waits for it
	qc1 := s.qcBLS(b1, 1, 1, 2, 3)
	forged := []*timeoutMsg{
		{Round: r, HighQC: g, Sig: s.certsOf(1).SignTimeout(r, 0), Signer: s.h.addrs[2]},
		{Round: r, HighQC: g, Sig: s.certsOf(1).SignTimeout(r, 0), Signer: common.Address{9}},
		{Round: r, HighQC: g, Sig: s.certsOf(1).SignTimeout(r+1, 0), Signer: s.h.addrs[1]},
		{Round: r, HighQC: g, Sig: s.certsOf(1).SignTimeout(r, 5), Signer: s.h.addrs[1]},
		{Round: r, HighQC: g, Sig: s.certsOf(1).SignVote(r, common.Hash{}), Signer: s.h.addrs[1]},
		{Round: r, HighQC: g, Sig: s.certsOf(1).SignTimeout(r, 0)},
	}
	for i, m := range forged {
		s.feed(1, msgTimeout, m)
		s.c.mu.Lock()
		n := len(s.c.timeouts[r])
		s.c.mu.Unlock()
		assert.Equal(t, 0, n, "forged timeout %d was kept", i)
	}
	s.feed(3, msgTimeout, s.timeoutBLS(3, r, qc1))
	s.feed(1, msgTimeout, s.timeoutBLS(1, r, g))
	s.feed(2, msgTimeout, s.timeoutBLS(2, r, g))
	snap := s.c.Snapshot()
	require.Equal(t, r+1, snap.Round, "a quorum of timeouts takes the core to the next round")
	require.NotNil(t, snap.TC)
	assert.Empty(t, snap.TC.Entries)
	require.Len(t, snap.TC.Groups, 2, "a group for each round of the highest QC")
	assert.Equal(t, uint64(1), snap.TC.MaxHighQCRound())
	assert.Equal(t, uint64(1), snap.TC.HighQC.Round)
	assert.NoError(t, s.certsOf(0).VerifyTC(snap.TC))
}

// A proposal whose QC is not of the form of the chain is not voted for; one which is, is, with a vote which names its signer.
func TestBLSProposals(t *testing.T) {
	s := newSceneBLS(t, 4)
	g := s.qcBLS(s.h.genesis, 0)
	b1 := s.block(s.h.genesis, 1, g, nil)
	s.propose(b1)
	votes := s.votes()
	require.Len(t, votes, 1)
	assert.Equal(t, s.h.addrs[0], votes[0].Signer)
	signer, err := s.certsOf(1).VoteSigner(1, b1.Hash(), votes[0].Sig, votes[0].Signer)
	require.NoError(t, err)
	assert.Equal(t, s.h.addrs[0], signer)

	// the QC of the block of round 1 with signatures, on a chain of aggregates
	old := &types.JolteonQC{Round: 1, Hash: b1.Hash()}
	for _, i := range []int{1, 2, 3} {
		old.Sigs = append(old.Sigs, mustSign(t, types.JolteonVoteHash(1, b1.Hash()), s.h.hosts[i].key))
	}
	bad := s.block(b1, 2, old, nil)
	s.propose(bad)
	assert.Empty(t, s.votes(), "a QC with signatures on a chain of aggregates")
	// the same block with the aggregate
	good := s.block(b1, 2, s.qcBLS(b1, 1, 1, 2, 3), nil)
	s.propose(good)
	assert.Len(t, s.votes(), 1)
}

// A node whose BLS key is not the one registered for it signs nothing: no vote, no timeout.
func TestBLSKeyNotRegisteredSignsNothing(t *testing.T) {
	h := newNetworkBLS(t, 4)
	other, err := blst.RandKey()
	require.NoError(t, err)
	genesis := h.genesis.Hash()
	certs, err := jcert.New(h.addrs, genesis, "chainedhotstuff", testChainID, h.cfg.BLSKeys, h.addrs[0], other)
	require.NoError(t, err)
	require.False(t, certs.CanSign())
	rec := &recorder{fakeHost: h.hosts[0]}
	c := NewCore(rec, Config{BlockPeriod: 0, RoundTimeout: time.Hour, Certs: certs})
	require.NoError(t, c.Start(h.genesis))
	t.Cleanup(c.Stop)
	s := &scene{t: t, h: h, rec: rec, c: c, byRound: map[uint64]*types.Block{0: h.genesis}}
	b1 := s.block(h.genesis, 1, s.qcBLS(h.genesis, 0), nil)
	s.propose(b1)
	assert.Empty(t, s.votes(), "no vote without the registered key")
	c.onTimer(c.round)
	assert.Empty(t, rec.take(msgTimeout), "no timeout either")
}

// A genesis with keys which do not hold: the validator does not take part, and the node does not take a block.
func TestBLSBadKeysInTheGenesis(t *testing.T) {
	h := newNetworkBLS(t, 4)
	// a proof of another key
	bad := map[common.Address]params.BLSKey{}
	for k, v := range h.cfg.BLSKeys {
		bad[k] = v
	}
	bad[h.addrs[0]] = params.BLSKey{Key: bad[h.addrs[0]].Key, Proof: bad[h.addrs[1]].Proof}
	cfg := *h.cfg
	cfg.BLSKeys = bad
	secret, err := blst.RandKey()
	require.NoError(t, err)
	_, err = New(&cfg, h.keys[0], nil, "")
	assert.Error(t, err, "keys without the chain id")
	b, err := New(&cfg, h.keys[0], nil, "", WithBLS(testChainID, secret))
	require.NoError(t, err)
	_, err = b.certifier(h.genesis.Hash())
	assert.Error(t, err, "a proof which does not hold")
	// a start which has to fail leaves no core
	b.period = 0
	f := &fakeHost{h: h, idx: 0, addr: h.addrs[0], key: h.keys[0], b: b, blocks: map[common.Hash]*types.Block{h.genesis.Hash(): h.genesis}, head: h.genesis, inbox: make(chan inboxMsg, 8), quit: make(chan struct{})}
	b.mu.Lock()
	require.NoError(t, b.startWith(h.genesis, f))
	b.mu.Unlock()
	assert.Nil(t, b.core, "no core on keys which do not hold")
	// and the node refuses a block on them
	sc := &scene{t: t, h: h, byRound: map[uint64]*types.Block{0: h.genesis}}
	b1 := sc.block(h.genesis, 1, &types.JolteonQC{Round: 0, Hash: h.genesis.Hash()}, nil)
	err = b.verifyHeader(stubChain{h: f}, b1.Header(), nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bls-keys")
}

var _ = big.NewInt

// The optional Signer of a vote or a timeout written as the zero address is a second encoding of the same message, 21 bytes longer:
// it is refused (else a peer makes a second payload of any message, which the relay counts as another).
func TestZeroSignerIsNotASecondEncoding(t *testing.T) {
	s := newScene(t, 4)
	r := s.round()
	hash := common.HexToHash("0xabc")
	canonical := s.envelope(msgVote, &voteMsg{Round: r, Hash: hash, Sig: make([]byte, 65)})
	longer := s.envelope(msgVote, &struct {
		Round  uint64
		Hash   common.Hash
		Sig    []byte
		Signer common.Address
	}{r, hash, make([]byte, 65), common.Address{}})
	require.Greater(t, len(longer), len(canonical), "the explicit zero is longer")
	assert.NoError(t, s.c.HandleMessage(s.h.addrs[1], canonical))
	assert.True(t, errors.Is(s.c.HandleMessage(s.h.addrs[1], longer), errBadMessage))

	g := &types.JolteonQC{Hash: s.h.genesis.Hash()}
	canonical = s.envelope(msgTimeout, &timeoutMsg{Round: r, HighQC: g, Sig: make([]byte, 65)})
	longer = s.envelope(msgTimeout, &struct {
		Round  uint64
		HighQC *types.JolteonQC
		TC     *types.JolteonTC `rlp:"nil"`
		Sig    []byte
		Signer common.Address
	}{r, g, nil, make([]byte, 65), common.Address{}})
	require.Greater(t, len(longer), len(canonical))
	assert.NoError(t, s.c.HandleMessage(s.h.addrs[1], canonical))
	assert.True(t, errors.Is(s.c.HandleMessage(s.h.addrs[1], longer), errBadMessage))
}
