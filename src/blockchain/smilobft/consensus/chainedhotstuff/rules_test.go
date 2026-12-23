// Copyright 2017 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package chainedhotstuff

import (
	"crypto/ecdsa"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// ---------------------------------------------------------------------------------------------------------------------
// The rules of the core one at a time: a core of validator 0 which is not on the network, fed with messages which the
// test makes, and a host which says what the core sent.

type sent struct {
	to   common.Address
	code uint8
	raw  []byte
}

// recorder is the host of a core under test: it keeps what is sent, and stores blocks like the fake host.
type recorder struct {
	*fakeHost
	mu2  sync.Mutex
	sent []sent
	// the relay: the validators which are peers, and what was passed on
	peers map[common.Address]bool
	fwd   []forwarded
}

type forwarded struct {
	code   uint8
	except []common.Address
	raw    []byte
}

func (r *recorder) IsPeer(to common.Address) bool {
	r.mu2.Lock()
	defer r.mu2.Unlock()
	return r.peers[to]
}

func (r *recorder) Forward(payload []byte, except ...common.Address) error {
	var env envelope
	_ = rlp.DecodeBytes(payload, &env)
	r.mu2.Lock()
	r.fwd = append(r.fwd, forwarded{env.Code, except, payload})
	r.mu2.Unlock()
	return nil
}

// passedOn is what was passed on, of the code, and forgets it.
func (r *recorder) passedOn(code uint8) []forwarded {
	r.mu2.Lock()
	defer r.mu2.Unlock()
	var out, rest []forwarded
	for _, f := range r.fwd {
		if f.code == code {
			out = append(out, f)
		} else {
			rest = append(rest, f)
		}
	}
	r.fwd = rest
	return out
}

func (r *recorder) Send(to common.Address, payload []byte) error {
	var env envelope
	_ = rlp.DecodeBytes(payload, &env)
	r.mu2.Lock()
	r.sent = append(r.sent, sent{to, env.Code, env.Data})
	r.mu2.Unlock()
	return nil
}
func (r *recorder) Broadcast(payload []byte) error {
	var env envelope
	_ = rlp.DecodeBytes(payload, &env)
	r.mu2.Lock()
	r.sent = append(r.sent, sent{common.Address{}, env.Code, env.Data})
	r.mu2.Unlock()
	return nil
}
func (r *recorder) take(code uint8) []sent {
	r.mu2.Lock()
	defer r.mu2.Unlock()
	var out, rest []sent
	for _, s := range r.sent {
		if s.code == code {
			out = append(out, s)
		} else {
			rest = append(rest, s)
		}
	}
	r.sent = rest
	return out
}

// scene is a network of n validators which the test plays: validator 0 is the core under test.
type scene struct {
	t   testing.TB
	h   *hub
	rec *recorder
	c   *Core
	// blocks by round
	byRound map[uint64]*types.Block
}

func newScene(t testing.TB, n int) *scene {
	return newSceneKeys(t, n, nil)
}

// newSceneKeys is a scene with the keys of keyOf (see newNetworkKeys).
func newSceneKeys(t testing.TB, n int, keyOf func(i int) *ecdsa.PrivateKey) *scene {
	h := newNetworkKeys(t, n, keyOf)
	rec := &recorder{fakeHost: h.hosts[0]}
	c := NewCore(rec, Config{BlockPeriod: 0, RoundTimeout: time.Hour})
	require.NoError(t, c.Start(h.genesis))
	t.Cleanup(c.Stop)
	return &scene{t: t, h: h, rec: rec, c: c, byRound: map[uint64]*types.Block{0: h.genesis}}
}

// qc makes the certificate of a block, signed by the validators.
func (s *scene) qc(b *types.Block, round uint64, signers ...int) *types.JolteonQC {
	qc := &types.JolteonQC{Round: round, Hash: b.Hash()}
	if round == 0 {
		return qc
	}
	for _, i := range signers {
		sig, err := crypto.Sign(types.JolteonVoteHash(round, b.Hash()).Bytes(), s.h.hosts[i].key)
		require.NoError(s.t, err)
		qc.Sigs = append(qc.Sigs, sig)
	}
	return qc
}

func (s *scene) quorum() []int { return all(s.c.q) }

// tc makes a TC of the round, each of the signers with the highest QC round given (the QC of that round is high).
func (s *scene) tc(round uint64, high *types.JolteonQC, entries map[int]uint64) *types.JolteonTC {
	tc := &types.JolteonTC{Round: round, HighQC: high}
	for i := 0; i < len(s.h.hosts); i++ {
		r, ok := entries[i]
		if !ok {
			continue
		}
		sig, err := crypto.Sign(types.JolteonTimeoutHash(s.h.genesis.Hash(), round, r).Bytes(), s.h.hosts[i].key)
		require.NoError(s.t, err)
		tc.Entries = append(tc.Entries, types.JolteonTimeout{HighQCRound: r, Sig: sig})
	}
	return tc
}

// block makes the proposal of the leader of the round on the parent, with the QC and the TC.
func (s *scene) block(parent *types.Block, round uint64, qc *types.JolteonQC, tc *types.JolteonTC) *types.Block {
	leader := s.index(types.ChainedHotStuffLeader(s.h.addrs, round))
	header := &types.Header{ParentHash: parent.Hash(), Number: new(big.Int).Add(parent.Number(), big.NewInt(1)), GasLimit: parent.GasLimit(), Root: parent.Root(),
		Coinbase: s.h.addrs[leader], MixDigest: types.ChainedHotStuffDigest, TxHash: types.EmptyTxsHash, Difficulty: big.NewInt(1), UncleHash: nilUncleHash,
		Time: parent.Time(), Extra: make([]byte, types.BFTExtraVanity)}
	extra := &types.JolteonExtra{Round: round, QC: qc, TC: tc}
	require.NoError(s.t, types.SetJolteonExtra(header, extra))
	hash, err := types.JolteonSealHash(header)
	require.NoError(s.t, err)
	extra.Seal, err = crypto.Sign(hash.Bytes(), s.h.hosts[leader].key)
	require.NoError(s.t, err)
	require.NoError(s.t, types.SetJolteonExtra(header, extra))
	b := types.NewBlockWithHeader(header)
	s.byRound[round] = b
	return b
}

func (s *scene) index(a common.Address) int {
	for i, x := range s.h.addrs {
		if x == a {
			return i
		}
	}
	s.t.Fatalf("not a validator: %x", a)
	return -1
}

// propose gives the core the proposal as the leader of its round sent it.
func (s *scene) propose(b *types.Block) {
	e, err := types.ExtractJolteonExtra(b.Header())
	require.NoError(s.t, err)
	leader := types.ChainedHotStuffLeader(s.h.addrs, e.Round)
	data, _ := rlp.EncodeToBytes(b)
	env, _ := rlp.EncodeToBytes(&envelope{Code: msgProposal, Data: data})
	require.NoError(s.t, s.c.HandleMessage(leader, env))
}

func (s *scene) votes() []voteMsg {
	var out []voteMsg
	for _, m := range s.rec.take(msgVote) {
		var v voteMsg
		require.NoError(s.t, rlp.DecodeBytes(m.raw, &v))
		out = append(out, v)
		assert.Equal(s.t, types.ChainedHotStuffLeader(s.h.addrs, v.Round+1), m.to, "a vote goes to the leader of the next round")
	}
	return out
}

func (s *scene) round() uint64 { snap := s.c.Snapshot(); return snap.Round }

// The first proposal of a round is voted for, once, and the vote goes to the leader of the next round.
func TestVoteOnceInARound(t *testing.T) {
	s := newScene(t, 4)
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	v := s.votes()
	require.Len(t, v, 1)
	assert.Equal(t, uint64(1), v[0].Round)
	assert.Equal(t, b1.Hash(), v[0].Hash)
	signer, err := types.JolteonRecover(types.JolteonVoteHash(1, b1.Hash()), v[0].Sig)
	require.NoError(t, err)
	assert.Equal(t, s.h.addrs[0], signer)

	// the same proposal again, and another block of the same round by the same leader (it equivocates)
	s.propose(b1)
	other := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	hdr := other.Header()
	hdr.GasLimit += 2
	require.NoError(t, types.SetJolteonExtra(hdr, &types.JolteonExtra{Round: 1, QC: s.qc(s.h.genesis, 0)}))
	h2, _ := types.JolteonSealHash(hdr)
	sig, _ := crypto.Sign(h2.Bytes(), s.h.hosts[1].key)
	require.NoError(t, types.SetJolteonExtra(hdr, &types.JolteonExtra{Round: 1, QC: s.qc(s.h.genesis, 0), Seal: sig}))
	s.propose(types.NewBlockWithHeader(hdr))
	assert.Empty(t, s.votes(), "one vote in a round, whatever the leader sends")
}

// The voting rule: the round is the one after the QC, or the one after a TC with a QC as high as the ones it has seen.
func TestVotingRule(t *testing.T) {
	s := newScene(t, 4)
	q := s.quorum()
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	require.Len(t, s.votes(), 1)
	qc1 := s.qc(b1, 1, q...)
	b2 := s.block(b1, 2, qc1, nil)
	s.propose(b2)
	require.Len(t, s.votes(), 1, "round 2 after the QC of round 1")
	assert.Equal(t, uint64(2), s.round())

	// round 4 after the TC of round 3 (nobody voted in 3), with the QC of round 2
	qc2 := s.qc(b2, 2, q...)
	tc3 := s.tc(3, qc2, map[int]uint64{1: 2, 2: 2, 3: 1})
	b4 := s.block(b2, 4, qc2, tc3)
	s.propose(b4)
	v := s.votes()
	require.Len(t, v, 1, "round 4 after the TC of round 3 and a QC as high as the ones of the TC")
	assert.Equal(t, uint64(4), v[0].Round)
}

// A proposal of round r+2 after the QC of round r with no TC, one with a TC of another round, and one whose QC is below
// what the TC has seen: none is voted for (the header rule and the voting rule both refuse them).
func TestVotingRuleRefusals(t *testing.T) {
	s := newScene(t, 4)
	q := s.quorum()
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	s.votes()
	qc1 := s.qc(b1, 1, q...)

	gap := s.block(b1, 3, qc1, nil) // round 3 after the QC of round 1, no TC
	s.propose(gap)
	assert.Empty(t, s.votes(), "no TC, round 3 after QC 1")

	tc1 := s.tc(2, qc1, map[int]uint64{1: 1, 2: 1, 3: 1})
	wrong := s.block(b1, 4, qc1, tc1) // round 4 after the TC of round 2
	s.propose(wrong)
	assert.Empty(t, s.votes(), "a TC of round 2 is for round 3")

	// a TC which has seen a QC of round 5 does not let a proposal with a QC of round 1 through
	b2 := s.block(b1, 2, qc1, nil)
	s.propose(b2)
	s.votes()
	fake5 := &types.JolteonQC{Round: 5, Hash: common.Hash{5}}
	badTC := s.tc(3, fake5, map[int]uint64{1: 5, 2: 5, 3: 1})
	low := s.block(b2, 4, s.qc(b2, 2, q...), badTC)
	s.propose(low)
	assert.Empty(t, s.votes(), "the QC of the proposal is below the highest QC of the TC (and the QC of the TC does not hold)")
}

// Once the round has timed out the validator does not vote in it, and it tells the others (with its highest QC).
func TestNoVoteAfterTimeout(t *testing.T) {
	s := newScene(t, 4)
	s.c.onTimer(s.round())
	to := s.rec.take(msgTimeout)
	require.Len(t, to, 1)
	var m timeoutMsg
	require.NoError(t, rlp.DecodeBytes(to[0].raw, &m))
	assert.Equal(t, uint64(1), m.Round)
	assert.Equal(t, uint64(0), m.HighQC.Round)
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	assert.Empty(t, s.votes(), "no vote in a round which timed out")
	// a timer of an old round does nothing
	s.c.onTimer(0)
	assert.Empty(t, s.rec.take(msgTimeout))
}

// What the validator voted survives a restart: the core which starts on the safety data does not vote in the round again.
func TestSafetyDataSurvivesARestart(t *testing.T) {
	s := newScene(t, 4)
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	require.Len(t, s.votes(), 1)
	state, _ := s.rec.Load()
	require.NotEmpty(t, state)
	s.c.Stop()

	again := NewCore(s.rec, Config{RoundTimeout: time.Hour})
	require.NoError(t, again.Start(s.h.genesis))
	defer again.Stop()
	s.c = again
	s.propose(b1)
	assert.Empty(t, s.votes(), "the restarted validator votes once in a round")
}

// The safety data cannot be written: no vote leaves.
func TestNoVoteWithoutSafetyData(t *testing.T) {
	s := newScene(t, 4)
	s.rec.stateErr = assert.AnError
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	assert.Empty(t, s.votes())
}

// The 3-chain rule: three certified blocks of rounds in a row commit the first; rounds which are not adjacent do not.
func TestCommitRule(t *testing.T) {
	s := newScene(t, 4)
	q := s.quorum()
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	s.propose(b1)
	b2 := s.block(b1, 2, s.qc(b1, 1, q...), nil)
	s.propose(b2)
	b3 := s.block(b2, 3, s.qc(b2, 2, q...), nil)
	s.propose(b3)
	assert.Equal(t, uint64(0), s.rec.finalized, "two certified blocks in a row commit nothing")
	b4 := s.block(b3, 4, s.qc(b3, 3, q...), nil)
	s.propose(b4)
	assert.Equal(t, uint64(1), s.rec.finalized, "b1, b2, b3 are certified in the rounds 1, 2, 3")
	b5 := s.block(b4, 5, s.qc(b4, 4, q...), nil)
	s.propose(b5)
	assert.Equal(t, uint64(2), s.rec.finalized)

	// a gap: b6 is made in round 7 after a TC. The certified blocks of the rounds 4, 5 and 7 are not three in a row
	qc5 := s.qc(b5, 5, q...)
	tc6 := s.tc(6, qc5, map[int]uint64{1: 5, 2: 5, 3: 5})
	b6 := s.block(b5, 7, qc5, tc6)
	s.propose(b6)
	assert.Equal(t, uint64(3), s.rec.finalized, "rounds 3, 4, 5")
	b7 := s.block(b6, 8, s.qc(b6, 7, q...), nil)
	s.propose(b7)
	assert.Equal(t, uint64(3), s.rec.finalized, "rounds 4, 5, 7")
	b8 := s.block(b7, 9, s.qc(b7, 8, q...), nil)
	s.propose(b8)
	assert.Equal(t, uint64(3), s.rec.finalized, "rounds 5, 7, 8")
	b9 := s.block(b8, 10, s.qc(b8, 9, q...), nil)
	s.propose(b9)
	assert.Equal(t, uint64(6), s.rec.finalized, "rounds 7, 8, 9 commit b6, and with it b4 and b5")
}

// Proposals from the wrong sender, with a seal of another validator, too far ahead or behind, with a QC which does not hold, are ignored.
func TestProposalChecks(t *testing.T) {
	s := newScene(t, 4)
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	data, _ := rlp.EncodeToBytes(b1)
	env, _ := rlp.EncodeToBytes(&envelope{Code: msgProposal, Data: data})
	// from a validator which is not the leader
	require.NoError(t, s.c.HandleMessage(s.h.addrs[2], env))
	assert.Empty(t, s.votes())
	// from a stranger
	assert.Error(t, s.c.HandleMessage(common.Address{9}, env))
	// a QC with too few signatures
	short := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	_ = short
	b2 := s.block(b1, 2, s.qc(b1, 1, 1), nil) // a QC of one signature
	s.propose(b1)
	s.votes()
	s.propose(b2)
	assert.Empty(t, s.votes(), "a QC of one signature")
	// too far ahead
	far := s.block(b1, 1000, s.qc(b1, 1, s.quorum()...), nil)
	s.propose(far)
	assert.Empty(t, s.votes())
}

// The voting rule of the core, alone: the host does not check the header, so a proposal which the rules of the header would refuse
// reaches the core, which must not vote for it either.
func TestVotingRuleOfTheCoreAlone(t *testing.T) {
	s := newScene(t, 4)
	s.rec.noVerify = true
	q := s.quorum()
	g := s.qc(s.h.genesis, 0)
	b1 := s.block(s.h.genesis, 1, g, nil)
	s.propose(b1)
	require.Len(t, s.votes(), 1)
	qc1 := s.qc(b1, 1, q...)

	// the validators timed out in round 2: this one is in round 3, and a proposal of round 3 with the QC of round 1 and no TC is not
	// the round after its QC
	s.c.mu.Lock()
	s.c.processTCLocked(s.tc(2, qc1, map[int]uint64{1: 1, 2: 1, 3: 1}), s.h.addrs[1])
	s.c.mu.Unlock()
	require.Equal(t, uint64(3), s.round())
	gap := s.block(b1, 3, qc1, nil)
	s.propose(gap)
	assert.Empty(t, s.votes(), "no TC in the block and not the round after the QC")

	// round 4 after the TC of round 3 which has seen the QC of round 2: a block with the QC of round 1 is below it
	b2 := s.block(b1, 2, qc1, nil)
	require.NoError(t, s.rec.StoreBlock(b2))
	qc2 := s.qc(b2, 2, q...)
	tc3 := s.tc(3, qc2, map[int]uint64{1: 2, 2: 2, 3: 1})
	low := s.block(b1, 4, qc1, tc3)
	s.propose(low)
	assert.Empty(t, s.votes(), "the QC of the proposal is below the highest QC of the TC")
	assert.Equal(t, uint64(4), s.round())
	ok := s.block(b2, 4, qc2, tc3)
	s.propose(ok)
	assert.Len(t, s.votes(), 1, "with the QC the TC has seen it is voted for")

	// a QC of round 0 on a block which is not on the genesis is not the genesis QC: with a TC which has seen nothing it would pass the rule
	tc4 := s.tc(4, &types.JolteonQC{Hash: s.h.genesis.Hash()}, map[int]uint64{1: 0, 2: 0, 3: 0})
	fake := s.block(ok, 5, &types.JolteonQC{Round: 0, Hash: ok.Hash()}, tc4)
	s.propose(fake)
	assert.Empty(t, s.votes(), "the genesis QC is for the block on the genesis")
}

// A proposal which the leader sent but another validator sealed is not voted for (the seal is checked by the core before it executes).
func TestProposalWithAnotherSeal(t *testing.T) {
	s := newScene(t, 4)
	s.rec.noVerify = true
	b1 := s.block(s.h.genesis, 1, s.qc(s.h.genesis, 0), nil)
	h := b1.Header()
	e, _ := types.ExtractJolteonExtra(h)
	e.Seal = nil
	require.NoError(t, types.SetJolteonExtra(h, e))
	hash, _ := types.JolteonSealHash(h)
	e.Seal, _ = crypto.Sign(hash.Bytes(), s.h.hosts[3].key)
	require.NoError(t, types.SetJolteonExtra(h, e))
	s.propose(types.NewBlockWithHeader(h))
	assert.Empty(t, s.votes())
	s.propose(b1)
	assert.Len(t, s.votes(), 1, "the same block with the seal of its leader")
}
