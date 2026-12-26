package fasthotstuff

import (
	"crypto/ecdsa"
	"errors"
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

// checkBLSChain checks that every block from the second on has a QC of the BLS form, no signatures, and a TC (when it has one) of
// groups: the AggQC is one aggregate for each round of the highest QC the timeouts name.
func checkBLSChain(t *testing.T, h *hub, upto uint64, of []int) {
	t.Helper()
	chain := h.hosts[of[0]].chainOf()
	require.GreaterOrEqual(t, uint64(len(chain)), upto+1)
	for _, b := range chain[2 : upto+1] {
		e, err := types.ExtractFastHotStuffExtra(b.Header())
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
			for _, f := range h.hosts {
				f := f
				waitFor(t, "the 2-chain rule finalizes the chain but its last blocks", 30*time.Second, func() bool {
					f.mu.Lock()
					defer f.mu.Unlock()
					return f.finalized >= upto-3
				})
			}
		})
	}
}

func TestBLSSilentValidatorMakesAnAggQC(t *testing.T) {
	h := newNetworkBLS(t, 4)
	h.isolate(1, true)
	h.startAll(t)
	alive := []int{0, 2, 3}
	waitFor(t, "15 blocks without validator 1", 60*time.Second, func() bool { return h.minHead(alive...) >= 15 })
	h.sameChains(t, alive, 3)
	assert.Greater(t, blocksWithTC(h.hosts[0].chainOf()), 0, "the rounds of the silent validator went by TC")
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

// A safety file of the other form of certificates is refused at start, both ways: the validator does not take part on a file
// which holds certificates the chain would not accept (it would keep a QC it cannot show, and vote on it).
func TestBLSSafetyFileOfTheOtherFormIsRefused(t *testing.T) {
	stateOf := func(h *hub) []byte {
		h.startAll(t)
		waitFor(t, "6 blocks", 30*time.Second, func() bool { return h.minHead() >= 6 })
		h.hosts[1].halt()
		h.hosts[1].mu.Lock()
		defer h.hosts[1].mu.Unlock()
		state := append([]byte{}, h.hosts[1].state...)
		require.NotEmpty(t, state)
		return state
	}
	plainState := stateOf(newNetwork(t, 4))
	blsState := stateOf(newNetworkBLS(t, 4))

	bls := newNetworkBLS(t, 4)
	rec := &recorder{fakeHost: bls.hosts[0]}
	certs, err := bls.hosts[0].b.certifier(bls.genesis.Hash())
	require.NoError(t, err)
	rec.state = plainState
	c := NewCore(rec, Config{BlockPeriod: 0, RoundTimeout: time.Hour, Certs: certs})
	err = c.Start(bls.genesis)
	require.Error(t, err, "a file with signatures on a chain of aggregates")
	assert.Contains(t, err.Error(), "safety data")

	plain := newNetwork(t, 4)
	rec = &recorder{fakeHost: plain.hosts[0]}
	rec.state = blsState
	c = NewCore(rec, Config{BlockPeriod: 0, RoundTimeout: time.Hour})
	err = c.Start(plain.genesis)
	require.Error(t, err, "a file with aggregates on a chain of signatures")
	assert.Contains(t, err.Error(), "safety data")
}

// ---------------------------------------------------------------------------------------------------------------------
// The rules, one at a time, on a scene whose core has the BLS form.

func newSceneBLS(t *testing.T, n int, relay bool, peers ...int) *scene {
	h := newNetworkBLS(t, n)
	rec := &recorder{fakeHost: h.hosts[0], peers: map[common.Address]bool{}}
	for _, p := range peers {
		rec.peers[h.addrs[p]] = true
	}
	certs, err := h.hosts[0].b.certifier(h.genesis.Hash())
	require.NoError(t, err)
	c := NewCore(rec, Config{BlockPeriod: 0, RoundTimeout: time.Hour, Relay: relay, Certs: certs})
	require.NoError(t, c.Start(h.genesis))
	t.Cleanup(c.Stop)
	return &scene{t: t, h: h, rec: rec, c: c, byRound: map[uint64]*types.Block{0: h.genesis}}
}

func (s *scene) certsOf(i int) *jcert.Certifier {
	c, err := s.h.hosts[i].b.certifier(s.h.genesis.Hash())
	require.NoError(s.t, err)
	return c
}

func (s *scene) qcBLS(b *types.Block, round uint64, signers ...int) *types.FastHotStuffQC {
	if round == 0 {
		return &types.FastHotStuffQC{Round: 0, Hash: b.Hash()}
	}
	votes := map[common.Address][]byte{}
	for _, i := range signers {
		votes[s.h.addrs[i]] = s.certsOf(i).SignVote(round, b.Hash())
	}
	qc, err := s.certsOf(0).BuildQC(round, b.Hash(), votes)
	require.NoError(s.t, err)
	return types.FastHotStuffQCOf(qc)
}

func (s *scene) voteBLS(i int, round uint64, hash common.Hash) *voteMsg {
	return &voteMsg{Round: round, Hash: hash, Sig: s.certsOf(i).SignVote(round, hash), Signer: s.h.addrs[i]}
}

func (s *scene) timeoutBLS(i int, round uint64, high *types.FastHotStuffQC) *timeoutMsg {
	return &timeoutMsg{Round: round, HighQC: high, Sig: s.certsOf(i).SignTimeout(round, high.Round), Signer: s.h.addrs[i]}
}

// tcBLS makes the TC of the round from the timeouts of the validators, each with the QC round given; high is the highest QC.
func (s *scene) tcBLS(round uint64, high *types.FastHotStuffQC, rounds map[int]uint64) *types.FastHotStuffTC {
	var ts []jcert.Timeout
	for i, r := range rounds {
		ts = append(ts, jcert.Timeout{Signer: s.h.addrs[i], HighQCRound: r, Sig: s.certsOf(i).SignTimeout(round, r)})
	}
	tc, err := s.certsOf(0).BuildTC(round, ts, high.AsJolteon())
	require.NoError(s.t, err)
	out := types.FastHotStuffTCOf(tc)
	out.HighQC = high
	return out
}

func (s *scene) lastVote() uint64 {
	s.c.mu.Lock()
	defer s.c.mu.Unlock()
	return s.c.lastVote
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

func mustSign(t testing.TB, hash common.Hash, key *ecdsa.PrivateKey) []byte {
	sig, err := crypto.Sign(hash.Bytes(), key)
	require.NoError(t, err)
	return sig
}

// A vote of the BLS form counts for the validator which signed it, once, and only if its signature holds.
func TestBLSVotesAtTheLeader(t *testing.T) {
	s := newSceneBLS(t, 4, false)
	r := s.roundBeforeMine()
	g := s.qcBLS(s.h.genesis, 0)
	blk := s.block(s.h.genesis, r, g, s.tcBLS(r-1, g, map[int]uint64{0: 0, 1: 0, 2: 0, 3: 0}))
	require.NoError(t, s.rec.StoreBlock(blk))
	hash := blk.Hash()
	forged := []*voteMsg{
		{Round: r, Hash: hash, Sig: s.certsOf(1).SignVote(r, hash), Signer: s.h.addrs[2]},                                     // names another validator
		{Round: r, Hash: hash, Sig: s.certsOf(1).SignVote(r, hash), Signer: common.Address{9}},                                // a stranger
		{Round: r, Hash: hash, Sig: s.certsOf(1).SignVote(r+1, hash), Signer: s.h.addrs[1]},                                   // another round
		{Round: r, Hash: hash, Sig: s.certsOf(1).SignVote(r, common.Hash{1}), Signer: s.h.addrs[1]},                           // another block
		{Round: r, Hash: hash, Sig: s.certsOf(1).SignTimeout(r, 0), Signer: s.h.addrs[1]},                                     // a timeout signature
		{Round: r, Hash: hash, Sig: make([]byte, 65), Signer: s.h.addrs[1]},                                                   // an ECDSA sized signature
		{Round: r, Hash: hash, Sig: s.certsOf(1).SignVote(r, hash)},                                                           // names nobody
		{Round: r, Hash: hash, Sig: mustSign(t, types.FastHotStuffVoteHash(r, hash), s.h.hosts[1].key), Signer: s.h.addrs[1]}, // ECDSA
	}
	for i, v := range forged {
		s.feed(1, msgVote, v)
		assert.Equal(t, 0, s.votedIn(r), "forged vote %d took the place of a validator", i)
	}
	// a Jolteon vote for the same round and block is no Fast-HotStuff vote
	s.feed(1, msgVote, &voteMsg{Round: r, Hash: hash, Sig: s.jolteonCerts(1).SignVote(r, hash), Signer: s.h.addrs[1]})
	assert.Equal(t, 0, s.votedIn(r), "a vote of another engine")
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
	assert.NoError(t, s.certsOf(0).VerifyQC(qc.AsJolteon()))
}

// jolteonCerts is the certifier of the validator with the hashes of Jolteon (the same keys, the same label, the same chain): what
// it signs is not what Fast-HotStuff signs.
func (s *scene) jolteonCerts(i int) *jcert.Certifier {
	b := s.h.hosts[i].b
	c, err := jcert.New(b.config.Validators, s.h.genesis.Hash(), "fasthotstuff", b.chainID, b.config.BLSKeys, b.address, b.blsKey)
	require.NoError(s.t, err)
	return c
}

// A timeout of the BLS form counts for who signed it; the AggQC of a quorum has a group for each round of the highest QC.
func TestBLSTimeoutsMakeAnAggQC(t *testing.T) {
	s := newSceneBLS(t, 4, false)
	g := s.qcBLS(s.h.genesis, 0)
	r := s.round() + 1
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
		{Round: r, HighQC: g, Sig: s.jolteonCerts(1).SignTimeout(r, 0), Signer: s.h.addrs[1]},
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
	assert.NoError(t, s.certsOf(0).VerifyTC(snap.TC.AsJolteon()))
}

// The AggQC is checked as a whole: the aggregates hold, but the QC it holds has to be the highest of its groups, a quorum has to
// stand in all the groups together, and the two forms are never mixed.
func TestBLSAggQCRules(t *testing.T) {
	s := newSceneBLS(t, 4, false)
	g := s.qcBLS(s.h.genesis, 0)
	b1 := s.block(s.h.genesis, 1, g, nil)
	qc1 := s.qcBLS(b1, 1, 1, 2, 3)
	genesis := s.h.genesis.Hash()
	vals := s.h.addrs
	certs := s.certsOf(0)

	good := s.tcBLS(2, qc1, map[int]uint64{1: 1, 2: 0, 3: 0})
	require.NoError(t, verifyTC(certs, good))
	require.Len(t, good.Groups, 2)

	// the groups name round 1 and the QC of the TC is of round 0: below the group maximum
	low := s.tcBLS(2, g, map[int]uint64{1: 1, 2: 0, 3: 0})
	err := verifyTC(certs, low)
	require.Error(t, err)
	assert.True(t, errors.Is(err, types.ErrInvalidFastHotStuffTC))
	// the other way: a QC above every group
	high := s.tcBLS(2, qc1, map[int]uint64{1: 0, 2: 0, 3: 0})
	assert.Error(t, verifyTC(certs, high), "the QC of the TC is not the highest of the groups")
	// two validators are not a quorum of four, even with a valid aggregate for each
	short := s.tcBLS(2, g, map[int]uint64{1: 0, 2: 0})
	assert.Error(t, verifyTC(certs, short))
	// a group of another round than the aggregate was signed for
	moved := s.tcBLS(2, qc1, map[int]uint64{1: 1, 2: 0, 3: 0})
	moved.Groups[0].HighQCRound, moved.Groups[1].HighQCRound = moved.Groups[1].HighQCRound, moved.Groups[0].HighQCRound
	assert.Error(t, verifyTC(certs, moved), "groups out of order")
	// entries as well as groups: the form of signatures in the form of aggregates
	mixed := s.tcBLS(2, qc1, map[int]uint64{1: 1, 2: 0, 3: 0})
	mixed.Entries = []types.FastHotStuffTimeout{{HighQCRound: 0, Sig: make([]byte, 65)}}
	assert.Error(t, verifyTC(certs, mixed))
	// a QC with signatures and an aggregate
	both := s.qcBLS(b1, 1, 1, 2, 3)
	both.Sigs = [][]byte{make([]byte, 65)}
	assert.Error(t, verifyQC(certs, both))
	// a QC with signatures on a chain of aggregates, and one with an aggregate on a chain of signatures
	old := &types.FastHotStuffQC{Round: 1, Hash: b1.Hash()}
	for _, i := range []int{1, 2, 3} {
		old.Sigs = append(old.Sigs, mustSign(t, types.FastHotStuffVoteHash(1, b1.Hash()), s.h.hosts[i].key))
	}
	assert.Error(t, verifyQC(certs, old))
	plain, err := jcert.New(vals, genesis, "fasthotstuff", testChainID, nil, common.Address{}, nil)
	require.NoError(t, err)
	plain.UseHashes(jcert.FastHotStuffHashes)
	assert.NoError(t, verifyQC(plain, old))
	assert.Error(t, verifyQC(plain, qc1), "an aggregate on a chain of signatures")
	assert.Error(t, verifyTC(plain, good), "groups on a chain of signatures")

	// the QC which the TC holds is checked too: the aggregate of the groups holds, the QC of the highest group does not
	forgedQC := s.qcBLS(b1, 1, 1, 2, 3)
	forgedQC.Agg = s.qcBLS(b1, 1, 0, 1, 2).Agg // an aggregate of other signers than the bitmap says
	forged := s.tcBLS(2, forgedQC, map[int]uint64{1: 1, 2: 0, 3: 0})
	err = verifyTC(certs, forged)
	require.Error(t, err, "a TC whose QC does not hold")
	assert.True(t, errors.Is(err, types.ErrInvalidFastHotStuffTC))
}

// A block which carries a TC which does not hold is not voted for, and the same block with a good TC is: so the first refusal is the
// TC's and not something else in the block.
func TestBLSProposalWithATC(t *testing.T) {
	s := newSceneBLS(t, 4, false)
	g := s.qcBLS(s.h.genesis, 0)
	b1 := s.block(s.h.genesis, 1, g, nil)
	s.propose(b1)
	require.Len(t, s.votes(), 1)
	qc1 := s.qcBLS(b1, 1, 1, 2, 3)
	// round 3 after a TC of round 2 whose groups name round 1 as the highest QC
	low := s.tcBLS(2, g, map[int]uint64{1: 1, 2: 0, 3: 0}) // the QC of the TC is below its groups
	good := s.tcBLS(2, qc1, map[int]uint64{1: 1, 2: 0, 3: 0})
	// the core enters round 3 by the TC (a timeout of a validator carries it)
	tm := s.timeoutBLS(1, 3, qc1)
	tm.TC = good
	s.feed(1, msgTimeout, tm)
	require.Equal(t, uint64(3), s.round())
	s.propose(s.block(b1, 3, qc1, low))
	assert.Equal(t, uint64(1), s.lastVote(), "a TC whose QC is below its groups")
	s.propose(s.block(b1, 3, qc1, good))
	assert.Equal(t, uint64(3), s.lastVote(), "the same block with a TC which holds") // (the vote goes to this core itself: it leads round 4)
}

// The safety data is checked at the start with the certificates of the chain: its TC too, and a TC without a QC is no file this
// engine writes.
func TestBLSSafetyFileTCAndQC(t *testing.T) {
	h := newNetworkBLS(t, 4)
	sc := &scene{t: t, h: h, byRound: map[uint64]*types.Block{0: h.genesis}}
	gq := sc.qcBLS(h.genesis, 0)
	fb1 := sc.block(h.genesis, 1, gq, nil)
	fqc1 := sc.qcBLS(fb1, 1, 1, 2, 3)
	rec := &recorder{fakeHost: h.hosts[0]}
	certs, err := h.hosts[0].b.certifier(h.genesis.Hash())
	require.NoError(t, err)
	run := func(data safety) error {
		raw, err := rlp.EncodeToBytes(&data)
		require.NoError(t, err)
		rec.state = raw
		c := NewCore(rec, Config{BlockPeriod: 0, RoundTimeout: time.Hour, Certs: certs})
		defer c.Stop()
		return c.Start(h.genesis)
	}
	require.NoError(t, run(safety{Round: 2, QCHigh: fqc1}), "a file with a QC which holds")
	good := sc.tcBLS(2, fqc1, map[int]uint64{1: 1, 2: 0, 3: 0})
	require.NoError(t, run(safety{Round: 3, QCHigh: fqc1, TC: good}), "and a TC which holds")
	low := sc.tcBLS(2, gq, map[int]uint64{1: 1, 2: 0, 3: 0})
	err = run(safety{Round: 3, QCHigh: fqc1, TC: low})
	require.Error(t, err, "a TC which does not hold")
	assert.Contains(t, err.Error(), "TC of the safety data")
	err = run(safety{Round: 3, TC: good})
	require.Error(t, err, "a file without a QC holds the empty one, which is no QC of this chain")
}

// A proposal whose QC is not of the form of the chain is not voted for; one which is, is, with a vote which names its signer.
func TestBLSProposals(t *testing.T) {
	s := newSceneBLS(t, 4, false)
	g := s.qcBLS(s.h.genesis, 0)
	b1 := s.block(s.h.genesis, 1, g, nil)
	s.propose(b1)
	votes := s.votes()
	require.Len(t, votes, 1)
	assert.Equal(t, s.h.addrs[0], votes[0].Signer)
	signer, err := s.certsOf(1).VoteSigner(1, b1.Hash(), votes[0].Sig, votes[0].Signer)
	require.NoError(t, err)
	assert.Equal(t, s.h.addrs[0], signer)

	old := &types.FastHotStuffQC{Round: 1, Hash: b1.Hash()}
	for _, i := range []int{1, 2, 3} {
		old.Sigs = append(old.Sigs, mustSign(t, types.FastHotStuffVoteHash(1, b1.Hash()), s.h.hosts[i].key))
	}
	bad := s.block(b1, 2, old, nil)
	s.propose(bad)
	assert.Empty(t, s.votes(), "a QC with signatures on a chain of aggregates")
	good := s.block(b1, 2, s.qcBLS(b1, 1, 1, 2, 3), nil)
	s.propose(good)
	assert.Len(t, s.votes(), 1)
}

// A node whose BLS key is not the one registered for it signs nothing: no vote, no timeout.
func TestBLSKeyNotRegisteredSignsNothing(t *testing.T) {
	h := newNetworkBLS(t, 4)
	other, err := blst.RandKey()
	require.NoError(t, err)
	certs, err := jcert.New(h.addrs, h.genesis.Hash(), "fasthotstuff", testChainID, h.cfg.BLSKeys, h.addrs[0], other)
	require.NoError(t, err)
	certs.UseHashes(jcert.FastHotStuffHashes)
	require.False(t, certs.CanSign())
	rec := &recorder{fakeHost: h.hosts[0]}
	c := NewCore(rec, Config{BlockPeriod: 0, RoundTimeout: time.Hour, Certs: certs})
	require.NoError(t, c.Start(h.genesis))
	t.Cleanup(c.Stop)
	s := &scene{t: t, h: h, rec: rec, c: c, byRound: map[uint64]*types.Block{0: h.genesis}}
	b1 := s.block(h.genesis, 1, s.qcBLS(h.genesis, 0), nil)
	s.propose(b1)
	assert.Empty(t, s.votes(), "no vote without the registered key")
	c.mu.Lock()
	before := c.timer
	c.mu.Unlock()
	c.onTimer(c.round)
	assert.Empty(t, rec.take(msgTimeout), "no timeout either")
	// the timer is armed again (round D of #212: it was not, and the validator waited for a message to wake it)
	c.mu.Lock()
	after := c.timer
	c.mu.Unlock()
	assert.True(t, before != after, "the timer was armed again")
}

// A genesis with keys which do not hold: the node does not start with them, and refuses a block on them.
func TestBLSBadKeysInTheGenesis(t *testing.T) {
	h := newNetworkBLS(t, 4)
	bad := map[common.Address]params.BLSKey{}
	for k, v := range h.cfg.BLSKeys {
		bad[k] = v
	}
	bad[h.addrs[0]] = params.BLSKey{Key: bad[h.addrs[0]].Key, Proof: bad[h.addrs[1]].Proof} // the proof of another key
	cfg := *h.cfg
	cfg.BLSKeys = bad
	secret, err := blst.RandKey()
	require.NoError(t, err)
	_, err = New(&cfg, h.hosts[0].key, nil, "")
	assert.Error(t, err, "keys without the chain id")
	_, err = New(&cfg, h.hosts[0].key, nil, "", WithBLS(testChainID, secret))
	require.Error(t, err, "a proof which does not hold: the node does not start")
	assert.Contains(t, err.Error(), "bls-keys")
	// keys which are not for the validators of the genesis are refused by the config check
	few := map[common.Address]params.BLSKey{h.addrs[0]: h.cfg.BLSKeys[h.addrs[0]]}
	cfg.BLSKeys = few
	_, err = New(&cfg, h.hosts[0].key, nil, "", WithBLS(testChainID, secret))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "bls-keys")
}

// The optional Signer of a vote or a timeout written as the zero address is a second encoding of the same message, 21 bytes longer:
// it is refused (else a peer makes a second payload of any message, which the relay counts as another).
func TestZeroSignerIsNotASecondEncoding(t *testing.T) {
	s := newSceneBLS(t, 4, false)
	r := s.round()
	hash := common.HexToHash("0xabc")
	canonical := s.envelope(msgVote, &voteMsg{Round: r, Hash: hash, Sig: make([]byte, 65), Signer: s.h.addrs[1]})
	longer := s.envelope(msgVote, &struct {
		Round  uint64
		Hash   common.Hash
		Sig    []byte
		Signer common.Address
	}{r, hash, make([]byte, 65), common.Address{}})
	assert.NoError(t, s.c.HandleMessage(s.h.addrs[1], canonical))
	assert.True(t, errors.Is(s.c.HandleMessage(s.h.addrs[1], longer), errBadMessage))

	g := &types.FastHotStuffQC{Hash: s.h.genesis.Hash()}
	longer = s.envelope(msgTimeout, &struct {
		Round  uint64
		HighQC *types.FastHotStuffQC
		TC     *types.FastHotStuffTC `rlp:"nil"`
		Sig    []byte
		Signer common.Address
	}{r, g, nil, make([]byte, 65), common.Address{}})
	assert.True(t, errors.Is(s.c.HandleMessage(s.h.addrs[1], longer), errBadMessage))
}

// On a chain with signatures a message which names a signer is refused whole: the field is the BLS form's, and a peer could
// otherwise make a second payload of any vote.
func TestSignerOnAChainWithSignaturesIsRefused(t *testing.T) {
	s := newScene(t, 4)
	r := s.round()
	b := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	v := s.voteOf(1, r, b)
	assert.NoError(t, s.c.HandleMessage(s.h.addrs[1], s.envelope(msgVote, v)))
	v.Signer = s.h.addrs[1]
	assert.True(t, errors.Is(s.c.HandleMessage(s.h.addrs[1], s.envelope(msgVote, v)), errBadMessage))
	g := s.qc(s.h.genesis, 0)
	tm := s.timeoutOf(1, r, g)
	assert.NoError(t, s.c.HandleMessage(s.h.addrs[1], s.envelope(msgTimeout, tm)))
	tm.Signer = s.h.addrs[1]
	assert.True(t, errors.Is(s.c.HandleMessage(s.h.addrs[1], s.envelope(msgTimeout, tm)), errBadMessage))
}

// Without a relay a vote which names another validator than the peer which sent it is refused before the pairing; with a relay it is
// checked (the signature says who signed it, whoever delivered it).
func TestBLSMayBeAuthor(t *testing.T) {
	s := newSceneBLS(t, 4, false)
	assert.True(t, s.c.mayBeAuthor(s.h.addrs[1], s.h.addrs[1]))
	assert.False(t, s.c.mayBeAuthor(s.h.addrs[2], s.h.addrs[1]))
	r := newSceneBLS(t, 4, true)
	assert.True(t, r.c.mayBeAuthor(r.h.addrs[2], r.h.addrs[1]))
	plain := newScene(t, 4)
	assert.True(t, plain.c.mayBeAuthor(plain.h.addrs[2], plain.h.addrs[1]), "on a chain with signatures the signature decides")
}

// A relaying validator passes a BLS vote on only when it is of the window and names a validator: a vote of a far round costs no pairing.
func TestBLSRelayPassesOnlyAVoteOfTheWindow(t *testing.T) {
	s := newSceneBLS(t, 4, true, 1, 2, 3)
	l := s.leaderOtherThanThis(3)
	voter := aPeerOtherThan(4, l)
	hash := common.HexToHash("0xabc")
	s.feed(voter, msgVote, s.voteBLS(voter, 2, hash))
	require.Len(t, s.rec.take(msgVote), 1, "a vote of the window goes towards the leader")
	// the same vote again is held back (once)
	s.feed(voter, msgVote, s.voteBLS(voter, 2, hash))
	assert.Empty(t, s.rec.take(msgVote))
	// a round far above, and a vote which names a stranger
	s.feed(voter, msgVote, s.voteBLS(voter, 2+10*maxAhead, hash))
	assert.Empty(t, s.rec.take(msgVote))
	assert.Empty(t, s.rec.passedOn(msgVote))
	stranger := s.voteBLS(voter, 2, hash)
	stranger.Signer = common.Address{9}
	s.feed(voter, msgVote, stranger)
	assert.Empty(t, s.rec.take(msgVote))
	assert.Empty(t, s.rec.passedOn(msgVote))
	// and one which names another validator than the one whose key signed it
	liar := s.voteBLS(voter, 2, common.HexToHash("0xdef"))
	liar.Signer = s.h.addrs[aPeerOtherThan(4, l, voter)]
	s.feed(voter, msgVote, liar)
	assert.Empty(t, s.rec.take(msgVote))
	assert.Empty(t, s.rec.passedOn(msgVote))
}
