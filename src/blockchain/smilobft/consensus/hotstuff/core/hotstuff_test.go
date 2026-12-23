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

package core

import (
	"bytes"
	"crypto/ecdsa"
	"errors"
	"math/big"
	"sort"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/core/types"
)

func view(seq, v int64) *istanbul.View {
	return &istanbul.View{Sequence: big.NewInt(seq), Round: big.NewInt(v)}
}

func TestQuorumSize(t *testing.T) {
	for n := 1; n <= 100; n++ {
		q := quorumSize(n)
		if float64(q) < 2*float64(n)/3 || float64(q-1) >= 2*float64(n)/3 {
			t.Fatalf("n=%d: quorum %d is not ceil(2n/3)", n, q)
		}
		f := newTestValidatorSet(n).F()
		if shared := 2*q - n; shared <= f {
			t.Errorf("n=%d f=%d: two quorums of %d share only %d validators", n, f, q, shared)
		}
		if n-f < q && n > 3 {
			t.Errorf("n=%d f=%d: a quorum of %d is more than the honest validators %d", n, f, q, n-f)
		}
	}
}

func TestPayloadCodecs(t *testing.T) {
	q := &qc{Phase: phasePrepare, View: view(3, 1), Digest: common.Hash{1}, Sigs: [][]byte{{1, 2}, {3}}}
	for name, in := range map[string]*proposeMsg{
		"without justify": {View: view(3, 2), Proposal: makeBlock(3)},
		"with justify":    {View: view(3, 2), Proposal: makeBlock(3), Justify: []*qc{q}},
	} {
		raw, err := rlp.EncodeToBytes(in)
		if err != nil {
			t.Fatal(name, err)
		}
		var out proposeMsg
		if err := rlp.DecodeBytes(raw, &out); err != nil {
			t.Fatal(name, err)
		}
		if out.Proposal.Hash() != in.Proposal.Hash() || len(out.Justify) != len(in.Justify) {
			t.Fatalf("%s: got %+v", name, out)
		}
	}
	// more than one justification, no block, a view which does not fit
	two, _ := rlp.EncodeToBytes([]interface{}{view(3, 2), makeBlock(3), []*qc{q, q}})
	none, _ := rlp.EncodeToBytes([]interface{}{view(3, 2), []byte{}, []*qc{}})
	huge, _ := rlp.EncodeToBytes(&proposeMsg{View: &istanbul.View{Sequence: big.NewInt(3), Round: new(big.Int).Lsh(big.NewInt(1), 64)}, Proposal: makeBlock(3)})
	for name, raw := range map[string][]byte{"two justifications": two, "no block": none, "view 2^64": huge} {
		var out proposeMsg
		if err := rlp.DecodeBytes(raw, &out); err == nil {
			t.Errorf("%s was decoded", name)
		}
	}
	nv := &newViewMsg{View: view(3, 2), HighQC: []*qc{q}}
	raw, _ := rlp.EncodeToBytes(nv)
	var back newViewMsg
	if err := rlp.DecodeBytes(raw, &back); err != nil || len(back.HighQC) != 1 {
		t.Fatalf("NEW-VIEW: %v %+v", err, back)
	}
	if b, err := back.block(); b != nil || err != nil {
		t.Fatalf("a NEW-VIEW without a block gave %v %v", b, err)
	}
}

// All validators decide the block of the leader in view zero, with the seals of a quorum which sign the hash of the block
// with that view, and the next height follows.
func TestHappyPath(t *testing.T) {
	for _, n := range []int{1, 4, 5, 7} {
		n := n
		t.Run(string(rune('0'+n))+" validators", func(t *testing.T) {
			sys := newTestSystem(n, 2000)
			sys.start(t)
			block := sys.blockOf(sys.proposerID(0), 1)
			sys.request(1)
			sys.waitCommits(t, allIDs(n), 1, 10*time.Second)
			sys.request(2)
			sys.waitCommits(t, allIDs(n), 2, 10*time.Second)
			for i, b := range sys.backends {
				c := b.commits()
				if c[0].proposal.Hash() != block.Hash() || c[0].round != 0 {
					t.Fatalf("validator %d decided %v in view %d", i, c[0].proposal.Hash(), c[0].round)
				}
				if len(c[0].seals) < quorumSize(n) {
					t.Fatalf("validator %d: %d seals, a quorum is %d", i, len(c[0].seals), quorumSize(n))
				}
				signed, _ := sealData(c[0].proposal, big.NewInt(0))
				seen := map[common.Address]bool{}
				for _, seal := range c[0].seals {
					addr, err := types.GetSignatureAddress(signed, seal)
					if err != nil || seen[addr] {
						t.Fatalf("bad or repeated seal: %v %v", addr, err)
					}
					seen[addr] = true
					if _, v := b.vset.GetByAddress(addr); v == nil {
						t.Fatalf("seal of a non validator %v", addr)
					}
				}
			}
		})
	}
}

// The leader of view 0 is silent: the others time out, enter view 1, and its leader decides its block.
func TestSilentLeaderViewChange(t *testing.T) {
	sys := newTestSystem(4, 300)
	silent := sys.proposerID(0)
	sys.setDrop(func(from, to int, msg *message) bool { return from == silent && to != silent })
	sys.start(t)
	sys.request(1)
	var others []int
	for i := range sys.backends {
		if i != silent {
			others = append(others, i)
		}
	}
	sys.waitCommits(t, others, 1, 20*time.Second)
	for _, i := range others {
		if r := sys.backends[i].commits()[0].round; r == 0 {
			t.Fatalf("validator %d decided in view 0 without its leader", i)
		}
	}
}

// phaseOf is the phase of a VOTE message, 0 for another message.
func phaseOf(msg *message) (uint64, *istanbul.View) {
	if msg.Code != msgVote {
		return 0, nil
	}
	var v *voteMsg
	if err := msg.Decode(&v); err != nil || v == nil {
		return 0, nil
	}
	return v.Phase, v.View
}

// A quorum voted PRECOMMIT in view 0 and holds the prepare QC and the lock on block A, but the COMMIT votes are lost. The
// leader of view 1 has a block B of its own: it has to propose A, the block of the highest prepare QC among the NEW-VIEW
// messages, and the replicas which are locked on A accept it.
func TestLockedBlockIsProposedAgain(t *testing.T) {
	sys := newTestSystem(4, 1000)
	p0 := sys.proposerID(0)
	sys.setDrop(func(from, to int, msg *message) bool {
		phase, v := phaseOf(msg)
		return phase == phaseCommit && v.Round.Sign() == 0
	})
	sys.start(t)
	blocks := make([]*types.Block, 4)
	for i := range blocks {
		blocks[i] = makeBlockBy(1, uint64(i+1), sys.backends[i].address)
	}
	sys.requestEach(blocks)
	sys.waitCommits(t, allIDs(4), 1, 30*time.Second)
	for i, b := range sys.backends {
		c := b.commits()[0]
		if c.proposal.Hash() != blocks[p0].Hash() {
			t.Fatalf("validator %d decided %v, the block of the leader of view 0 (%v) was locked", i, c.proposal.Hash(), blocks[p0].Hash())
		}
		if c.round != 1 {
			t.Fatalf("validator %d decided in view %d, want view 1", i, c.round)
		}
	}
}

// The same with the PRECOMMIT votes lost: the replicas hold the prepare QC and no lock.
func TestPrepareQCIsProposedAgain(t *testing.T) {
	sys := newTestSystem(4, 1000)
	p0 := sys.proposerID(0)
	sys.setDrop(func(from, to int, msg *message) bool {
		phase, v := phaseOf(msg)
		return phase == phasePreCommit && v.Round.Sign() == 0
	})
	sys.start(t)
	blocks := make([]*types.Block, 4)
	for i := range blocks {
		blocks[i] = makeBlockBy(1, uint64(i+1), sys.backends[i].address)
	}
	sys.requestEach(blocks)
	sys.waitCommits(t, allIDs(4), 1, 30*time.Second)
	for i, b := range sys.backends {
		c := b.commits()[0]
		if c.proposal.Hash() != blocks[p0].Hash() || c.round != 1 {
			t.Fatalf("validator %d decided %v in view %d, want the block of view 0 in view 1", i, c.proposal.Hash(), c.round)
		}
	}
}

// A proposal which does not verify costs one view: nobody votes for it, the next leader decides its block.
func TestProposalWhichDoesNotVerifyCostsOneView(t *testing.T) {
	sys := newTestSystem(4, 400)
	p0, p1 := sys.proposerID(0), sys.proposerID(1)
	bad := sys.blockOf(p0, 1)
	for _, b := range sys.backends {
		b.badHash = bad.Hash()
	}
	sys.start(t)
	sys.request(1)
	sys.waitCommits(t, allIDs(4), 1, 30*time.Second)
	want := sys.blockOf(p1, 1).Hash()
	for i, b := range sys.backends {
		c := b.commits()[0]
		if c.proposal.Hash() != want || c.round != 1 {
			t.Fatalf("validator %d decided %v in view %d, want the block of the leader of view 1 in view 1", i, c.proposal.Hash(), c.round)
		}
	}
	sys.request(2)
	sys.waitCommits(t, allIDs(4), 2, 30*time.Second)
}

// ----------------------------------------------------------------------------
// the rules one by one, on a core which is not running

type fixture struct {
	t   testing.TB
	sys *testSystem
	c   *core // validator 0, at height 1
}

// newFixture is a core at height 1 in the view v, its validator set made, nothing voted.
func newFixture(t testing.TB, n int, v int64) *fixture {
	return newFixtureKeys(t, n, v, nil)
}

// newFixtureKeys is a fixture with the keys of keyOf (see newTestSystemKeys).
func newFixtureKeys(t testing.TB, n int, v int64, keyOf func(i int) *ecdsa.PrivateKey) *fixture {
	sys := newTestSystemKeys(n, 60000, keyOf)
	sys.setDrop(func(from, to int, msg *message) bool { return true }) // nothing is delivered: the test drives the core
	c := sys.backends[0].engine
	c.valSet = sys.backends[0].vset
	c.current = newViewState(view(1, v), nil)
	c.valSet.CalcProposer(common.Address{}, uint64(v))
	c.voted = votedRecord{Height: 1}
	return &fixture{t: t, sys: sys, c: c}
}

func (f *fixture) leader() int {
	for i, b := range f.sys.backends {
		if b.address == f.c.valSet.GetProposer().Address() {
			return i
		}
	}
	panic("no leader")
}

// block is a block of height 1 made by validator i, salt tells blocks apart.
func (f *fixture) block(i int, salt uint64) *types.Block {
	return makeBlockBy(1, salt, f.sys.backends[i].address)
}

func (f *fixture) sig(i int, phase uint64, v int64, b *types.Block) []byte {
	data, err := signData(phase, view(1, v), b)
	if err != nil {
		f.t.Fatal(err)
	}
	s, err := f.sys.backends[i].Sign(data)
	if err != nil {
		f.t.Fatal(err)
	}
	return s
}

// qc is the QC of the phase for the block in the view v, made of the votes of the validators ids.
func (f *fixture) qc(phase uint64, v int64, b *types.Block, ids ...int) *qc {
	q := &qc{Phase: phase, View: view(1, v), Digest: b.Hash()}
	for _, i := range ids {
		q.Sigs = append(q.Sigs, f.sig(i, phase, v, b))
	}
	return q
}

// propose delivers a PROPOSE of the current view from the leader.
func (f *fixture) propose(b *types.Block, justify *qc) error {
	var j []*qc
	if justify != nil {
		j = []*qc{justify}
	}
	enc, err := Encode(&proposeMsg{View: f.c.currentView(), Proposal: b, Justify: j})
	if err != nil {
		f.t.Fatal(err)
	}
	src := f.c.valSet.GetProposer()
	return f.c.handlePropose(&message{Code: msgPropose, Msg: enc, Address: src.Address()}, src)
}

// The proposal of a leader is voted for when it does not conflict with the lock. The justification has to be the QC of the
// block which is proposed: without that a leader could propose another block with the QC of the locked one of a later view.
func TestSafeNodeRule(t *testing.T) {
	f := newFixture(t, 4, 7)
	leader := f.leader()
	locked := f.block((leader+1)%4, 1) // the block of the lock, made by another validator (a re-proposal keeps its coinbase)
	other := f.block(leader, 2)        // a new block of the leader of view 7
	f.c.lockedQC, f.c.lockedBlock = f.qc(phasePreCommit, 3, locked, 0, 1, 2), locked

	reset := func() {
		f.c.state = StateAcceptRequest
		f.c.current.setProposal(nil)
		f.c.voted = votedRecord{Height: 1}
	}

	// 1. another block, without a justification: refused
	if err := f.propose(other, nil); !errors.Is(err, errUnsafeProposal) {
		t.Fatalf("a block against the lock: %v", err)
	}
	// 2. another block with the QC of its own in a view above the lock: voted for
	reset()
	if err := f.propose(other, f.qc(phasePrepare, 5, other, 0, 1, 2)); err != nil {
		t.Fatalf("a block with a QC above the lock: %v", err)
	}
	// 3. the same with a QC of a view below the lock, and at the view of the lock: refused
	reset()
	if err := f.propose(other, f.qc(phasePrepare, 2, other, 0, 1, 2)); !errors.Is(err, errUnsafeProposal) {
		t.Fatalf("a QC below the lock: %v", err)
	}
	reset()
	if err := f.propose(other, f.qc(phasePrepare, 3, other, 0, 1, 2)); !errors.Is(err, errUnsafeProposal) {
		t.Fatalf("a QC at the view of the lock: %v", err)
	}
	// 4. THE ATTACK: another block with the QC of the LOCKED block in a later view. The justification is not for this block.
	reset()
	if err := f.propose(other, f.qc(phasePrepare, 5, locked, 0, 1, 2)); !errors.Is(err, errBadJustify) {
		t.Fatalf("a justification for another block: %v", err)
	}
	// 5. the locked block itself, without a justification, is voted for when its coinbase is the leader's... it is not (it
	// was made by validator 1): a block which is not justified is a new one and names its leader
	reset()
	if err := f.propose(locked, nil); !errors.Is(err, errBadJustify) {
		t.Fatalf("an old block without its justification: %v", err)
	}
	// 6. the locked block with a justification: voted for (and a view of the QC below the lock is fine: it is the same block)
	reset()
	if err := f.propose(locked, f.qc(phasePrepare, 2, locked, 0, 1, 2)); err != nil {
		t.Fatalf("the locked block with its prepare QC: %v", err)
	}
	if f.c.state != StateVotedPrepare {
		t.Fatalf("state %v after the vote", f.c.state)
	}
}

// What a justification is: a QC of the PREPARE phase of this block, of this height, of a view below the current one.
func TestJustifyChecks(t *testing.T) {
	f := newFixture(t, 4, 7)
	b := f.block(1, 1)
	reset := func() {
		f.c.state = StateAcceptRequest
		f.c.current.setProposal(nil)
		f.c.voted = votedRecord{Height: 1}
	}
	good := f.qc(phasePrepare, 4, b, 0, 1, 2)
	if err := f.propose(b, good); err != nil {
		t.Fatalf("a good justification: %v", err)
	}
	for name, q := range map[string]*qc{
		"the PRECOMMIT phase":               f.qc(phasePreCommit, 4, b, 0, 1, 2),
		"the COMMIT phase":                  f.qc(phaseCommit, 4, b, 0, 1, 2),
		"the current view":                  f.qc(phasePrepare, 7, b, 0, 1, 2),
		"a view above":                      f.qc(phasePrepare, 9, b, 0, 1, 2),
		"another height":                    {Phase: phasePrepare, View: view(2, 4), Digest: b.Hash(), Sigs: good.Sigs},
		"two signatures":                    f.qc(phasePrepare, 4, b, 0, 1),
		"a signature twice":                 f.qc(phasePrepare, 4, b, 0, 1, 1),
		"signatures of the view 5":          {Phase: phasePrepare, View: view(1, 4), Digest: b.Hash(), Sigs: f.qc(phasePrepare, 5, b, 0, 1, 2).Sigs},
		"signatures of the PRECOMMIT phase": {Phase: phasePrepare, View: view(1, 4), Digest: b.Hash(), Sigs: f.qc(phasePreCommit, 4, b, 0, 1, 2).Sigs},
	} {
		reset()
		if err := f.propose(b, q); err == nil {
			t.Errorf("a justification with %s was accepted", name)
		}
	}
}

// A new block names its leader as the coinbase.
func TestCoinbaseOfAProposal(t *testing.T) {
	f := newFixture(t, 4, 3)
	leader := f.leader()
	other := (leader + 1) % 4
	reset := func() {
		f.c.state = StateAcceptRequest
		f.c.current.setProposal(nil)
		f.c.voted = votedRecord{Height: 1}
	}
	if err := f.propose(f.block(leader, 1), nil); err != nil {
		t.Fatalf("a new block of the leader: %v", err)
	}
	reset()
	if err := f.propose(f.block(other, 1), nil); err == nil {
		t.Fatal("a new block which names another validator as the coinbase")
	}
	// a block which was prepared before keeps its first leader's coinbase
	reset()
	b := f.block(other, 2)
	if err := f.propose(b, f.qc(phasePrepare, 1, b, 0, 1, 2)); err != nil {
		t.Fatalf("a justified block: %v", err)
	}
}

func TestProposeFromAnotherValidatorIsRefused(t *testing.T) {
	f := newFixture(t, 4, 0)
	leader := f.leader()
	other := f.sys.backends[(leader+1)%4]
	_, src := f.c.valSet.GetByAddress(other.address)
	enc, _ := Encode(&proposeMsg{View: f.c.currentView(), Proposal: f.block(leader, 1)})
	if err := f.c.handlePropose(&message{Code: msgPropose, Msg: enc, Address: other.address}, src); !errors.Is(err, errNotFromProposer) {
		t.Fatalf("got %v", err)
	}
	// one PROPOSE per view: a second one is ignored, whatever block it has
	if err := f.propose(f.block(leader, 1), nil); err != nil {
		t.Fatal(err)
	}
	if err := f.propose(f.block(leader, 2), nil); !errors.Is(err, errIgnored) {
		t.Fatalf("a second PROPOSE in the view: %v", err)
	}
}

func TestQCVerification(t *testing.T) {
	f := newFixture(t, 4, 3)
	c := f.c
	b := f.block(1, 1)
	good := f.qc(phasePrepare, 2, b, 0, 1, 2)
	if err := c.verifyQC(good, nil); err != nil {
		t.Fatalf("a good QC: %v", err)
	}
	four := f.qc(phasePrepare, 2, b, 0, 1, 2, 3)
	if err := c.verifyQC(four, nil); err != nil {
		t.Fatalf("a QC of all validators: %v", err)
	}
	stranger := f.sys.backends[0]
	_ = stranger
	short := f.qc(phasePrepare, 2, b, 0, 1)
	dup := f.qc(phasePrepare, 2, b, 0, 1, 1)
	many := f.qc(phasePrepare, 2, b, 0, 1, 2, 3)
	many.Sigs = append(many.Sigs, many.Sigs[0]) // more signatures than validators
	badLen := f.qc(phasePrepare, 2, b, 0, 1, 2)
	badLen.Sigs[2] = badLen.Sigs[2][:60]
	wrongView := f.qc(phasePrepare, 2, b, 0, 1, 2)
	wrongView.View = view(1, 4)
	wrongPhase := f.qc(phasePrepare, 2, b, 0, 1, 2)
	wrongPhase.Phase = phasePreCommit
	wrongDigest := f.qc(phasePrepare, 2, b, 0, 1, 2)
	wrongDigest.Digest = common.Hash{9}
	zeroPhase := f.qc(phasePrepare, 2, b, 0, 1, 2)
	zeroPhase.Phase = 0
	garbage := f.qc(phasePrepare, 2, b, 0, 1, 2)
	garbage.Sigs[0] = make([]byte, types.BFTExtraSeal)
	for name, q := range map[string]*qc{"two votes": short, "a signer twice": dup, "more than validators": many, "a short signature": badLen,
		"another view": wrongView, "another phase": wrongPhase, "another digest": wrongDigest, "phase 0": zeroPhase, "garbage": garbage} {
		if err := c.verifyQC(q, nil); err == nil {
			t.Errorf("a QC with %s was accepted", name)
		}
	}
	// a COMMIT QC is checked against the block: its seals sign the header
	commit := f.qc(phaseCommit, 2, b, 0, 1, 2)
	if err := c.verifyQC(commit, b); err != nil {
		t.Fatalf("a COMMIT QC: %v", err)
	}
	if err := c.verifyQC(commit, nil); err == nil {
		t.Error("a COMMIT QC without its block was accepted")
	}
	if err := c.verifyQC(commit, f.block(2, 9)); err == nil {
		t.Error("a COMMIT QC against another block was accepted")
	}
	// a seal of the view 2 is not the seal of the view 3
	moved := f.qc(phaseCommit, 2, b, 0, 1, 2)
	moved.View = view(1, 3)
	if err := c.verifyQC(moved, b); err == nil {
		t.Error("a COMMIT QC of another view with the seals of view 2 was accepted")
	}
	// the cache: a QC which was accepted does not make another one with the same hash fields valid
	if err := c.verifyQC(good, nil); err != nil {
		t.Fatalf("again: %v", err)
	}
	if err := c.verifyQC(short, nil); err == nil {
		t.Error("a short QC after a good one")
	}
}

// ----------------------------------------------------------------------------
// votes

func (f *fixture) voteMessage(from int, phase uint64, v int64, b *types.Block, sig []byte) (*message, istanbul.Validator) {
	enc, _ := Encode(&voteMsg{Phase: phase, View: view(1, v), Digest: b.Hash()})
	addr := f.sys.backends[from].address
	_, src := f.c.valSet.GetByAddress(addr)
	return &message{Code: msgVote, Msg: enc, Address: addr, CommittedSeal: sig}, src
}

func TestLeaderCollectsVotes(t *testing.T) {
	f := newFixture(t, 4, 0)
	var qcs atomic.Int32
	f.sys.setDrop(func(from, to int, msg *message) bool {
		if msg.Code == msgQC && to == 0 {
			qcs.Add(1)
		}
		return true
	})
	// the validator 0 leads view 0 of the first height only when it is the proposer: make it so
	for i := range f.sys.backends {
		if f.sys.backends[i].address == f.c.valSet.GetProposer().Address() {
			f.c = f.sys.backends[i].engine
			f.c.valSet = f.sys.backends[i].vset
			f.c.current = newViewState(view(1, 0), nil)
			f.c.valSet.CalcProposer(common.Address{}, 0)
			f.c.voted = votedRecord{Height: 1}
		}
	}
	leader := f.leader()
	_ = leader
	b := f.block(f.leader(), 1)
	f.c.current.setProposal(b)
	f.c.votes = map[uint64]map[common.Address][]byte{}
	f.c.qcSent = map[uint64]bool{}
	f.c.state = StateVotedPrepare
	f.c.proposer.Store(f.c.isLeader())

	send := func(from int, phase uint64, sig []byte) error {
		m, src := f.voteMessage(from, phase, 0, b, sig)
		return f.c.handleVote(m, src)
	}
	if err := send(1, phasePrepare, f.sig(2, phasePrepare, 0, b)); !errors.Is(err, errInvalidVoteSignature) {
		t.Fatalf("a vote signed by another validator: %v", err)
	}
	if err := send(1, phasePrepare, f.sig(1, phasePreCommit, 0, b)); !errors.Is(err, errInvalidVoteSignature) {
		t.Fatalf("a PRECOMMIT signature on a PREPARE vote: %v", err)
	}
	if err := send(1, phasePrepare, []byte{1, 2, 3}); !errors.Is(err, errInvalidVoteSignature) {
		t.Fatalf("a short signature: %v", err)
	}
	other := f.block(2, 9)
	if m, src := f.voteMessage(1, phasePrepare, 0, other, f.sig(1, phasePrepare, 0, other)); f.c.handleVote(m, src) == nil {
		t.Fatal("a vote for another block was taken")
	}
	// a validator counts once, whatever number of votes it sends
	for i := 0; i < 5; i++ {
		if err := send(1, phasePrepare, f.sig(1, phasePrepare, 0, b)); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.c.votes[phasePrepare]) != 1 {
		t.Fatalf("%d votes from one validator", len(f.c.votes[phasePrepare]))
	}
	if err := send(2, phasePrepare, f.sig(2, phasePrepare, 0, b)); err != nil {
		t.Fatal(err)
	}
	if f.c.qcSent[phasePrepare] {
		t.Fatal("a QC with two votes of four")
	}
	if err := send(3, phasePrepare, f.sig(3, phasePrepare, 0, b)); err != nil {
		t.Fatal(err)
	}
	if !f.c.qcSent[phasePrepare] {
		t.Fatal("no QC with three votes of four")
	}
	// the QC is made of the votes, ordered by validator, and verifies
	q := &qc{Phase: phasePrepare, View: view(1, 0), Digest: b.Hash(), Sigs: sortedVotes(f.c.votes[phasePrepare])}
	if err := f.c.verifyQC(q, nil); err != nil {
		t.Fatalf("the QC of the votes: %v", err)
	}
}

// ----------------------------------------------------------------------------
// the safety data

// A vote does not leave the process when it cannot be written to disk first, and a validator does not vote twice for a phase.
func TestNoVoteWithoutTheDisk(t *testing.T) {
	f := newFixture(t, 4, 0)
	b := f.block(f.leader(), 1)
	f.c.current.setProposal(b)
	f.sys.backends[0].failSave = true
	if f.c.vote(phasePrepare) {
		t.Fatal("a vote was sent although the safety data could not be saved")
	}
	if f.c.voted.Phase != 0 {
		t.Fatalf("the record says %+v after a failed save", f.c.voted)
	}
	f.sys.backends[0].failSave = false
	if !f.c.vote(phasePrepare) {
		t.Fatal("no vote with a disk")
	}
	if f.c.vote(phasePrepare) {
		t.Fatal("a second PREPARE vote in the same view")
	}
	if !f.c.vote(phasePreCommit) {
		t.Fatal("the PRECOMMIT vote after the PREPARE vote")
	}
	if f.c.vote(phasePrepare) {
		t.Fatal("a PREPARE vote after a PRECOMMIT vote in the same view")
	}
	if f.sys.backends[0].saves != 2 {
		t.Fatalf("%d records written for two votes", f.sys.backends[0].saves)
	}
}

// After a restart in the middle of a height the validator has its QC and its lock back, and it starts above the last view it
// voted in: it can not vote again in that view.
func TestRestartKeepsTheVotesAndTheLock(t *testing.T) {
	f := newFixture(t, 4, 5)
	b := f.block(1, 1)
	f.c.current.setProposal(b)
	f.c.prepareQC, f.c.prepareBlock = f.qc(phasePrepare, 5, b, 0, 1, 2), b
	f.c.lockedQC, f.c.lockedBlock = f.qc(phasePreCommit, 5, b, 0, 1, 2), b
	if !f.c.vote(phaseCommit) {
		t.Fatal("no vote")
	}
	saved := f.sys.backends[0].state
	if len(saved) == 0 {
		t.Fatal("nothing saved")
	}

	// a new core of the same validator, whose disk has the record
	g := newFixture(t, 4, 0)
	g.sys.backends[0].loadFrom = saved
	floor, ok := g.c.restore(1)
	if !ok || floor != 6 {
		t.Fatalf("restore: view %d, %v; want 6", floor, ok)
	}
	if g.c.lockedQC == nil || g.c.lockedQC.Digest != b.Hash() || g.c.lockedBlock.Hash() != b.Hash() {
		t.Fatal("the lock did not come back")
	}
	if g.c.prepareQC == nil || g.c.prepareBlock.Hash() != b.Hash() {
		t.Fatal("the prepare QC did not come back")
	}
	if g.c.voted.View != 5 || g.c.voted.Phase != phaseCommit {
		t.Fatalf("the vote did not come back: %+v", g.c.voted)
	}
	// the record of another height is not used, and garbage is not a record
	if _, ok := g.c.restore(2); ok {
		t.Fatal("the record of height 1 restored at height 2")
	}
	g.sys.backends[0].loadFrom = []byte{1, 2, 3}
	if _, ok := g.c.restore(1); ok {
		t.Fatal("garbage restored")
	}
	// the validator which comes back votes in view 5 for nothing
	g.sys.backends[0].loadFrom = saved
	g.c.restore(1)
	g.c.current = newViewState(view(1, 5), nil)
	g.c.current.setProposal(b)
	if g.c.vote(phasePrepare) || g.c.vote(phaseCommit) {
		t.Fatal("a vote in the view of the last vote after the restart")
	}
}

// ----------------------------------------------------------------------------
// the synchronisation of the views and the bounds

func (f *fixture) timeout(from int, v int64) error {
	enc, _ := Encode(&timeoutMsg{View: view(1, v)})
	addr := f.sys.backends[from].address
	_, src := f.c.valSet.GetByAddress(addr)
	return f.c.handleTimeout(&message{Code: msgTimeout, Msg: enc, Address: addr}, src)
}

// F+1 validators in views above ours move us to the smallest, however far they are; one is not enough; a validator keeps
// only its highest messages.
func TestTimeoutsMoveTheView(t *testing.T) {
	f := newFixture(t, 4, 1)
	var sent atomic.Int32
	f.sys.setDrop(func(from, to int, msg *message) bool {
		if msg.Code == msgTimeout && from == 0 && to == 0 {
			sent.Add(1)
		}
		return true
	})
	if err := f.timeout(1, 5000); err != nil {
		t.Fatal(err)
	}
	if v := f.c.current.Round().Uint64(); v != 1 {
		t.Fatalf("one validator (F = 1) moved us to view %d", v)
	}
	if err := f.timeout(2, 5001); err != nil {
		t.Fatal(err)
	}
	if v := f.c.current.Round().Uint64(); v != 5000 {
		t.Fatalf("F+1 validators in views 5000 and 5001: we are in view %d", v)
	}
	if sent.Load() != 1 {
		t.Fatalf("%d TIMEOUT messages sent, want 1", sent.Load())
	}
	for v := int64(6000); v < 6100; v++ {
		_ = f.timeout(3, v)
	}
	kept := 0
	for _, set := range f.c.timeouts.byView {
		if _, ok := set[f.sys.backends[3].address]; ok {
			kept++
		}
	}
	if kept != maxPerSender {
		t.Fatalf("%d messages of one validator kept, want %d", kept, maxPerSender)
	}
}

func TestViewsOfTheNetworkAreBounded(t *testing.T) {
	f := newFixture(t, 4, 1)
	big64 := new(big.Int).Lsh(big.NewInt(1), 64)
	for name, v := range map[string]*istanbul.View{
		"2^64+1":          {Sequence: big.NewInt(1), Round: new(big.Int).Add(big64, big.NewInt(1))},
		"above uint32":    {Sequence: big.NewInt(1), Round: big.NewInt(1 << 32)},
		"negative":        {Sequence: big.NewInt(1), Round: big.NewInt(-1)},
		"negative height": {Sequence: big.NewInt(-1), Round: big.NewInt(1)},
		"height 2^64":     {Sequence: big64, Round: big.NewInt(1)},
		"nil view":        nil,
	} {
		for _, code := range []uint64{msgPropose, msgVote, msgQC, msgNewView, msgTimeout} {
			if err := f.c.checkMessage(code, v); err == nil {
				t.Errorf("%s: code %d accepted", name, code)
			}
		}
	}
	if err := f.c.checkMessage(msgTimeout, view(1, 1<<31)); err != nil {
		t.Errorf("a TIMEOUT of a far view: %v", err)
	}
	if err := f.c.checkMessage(msgPropose, view(1, 1<<31)); !errors.Is(err, errFutureMessage) {
		t.Errorf("a PROPOSE of a far view waits: %v", err)
	}
}

func TestStaleTimeoutIsIgnored(t *testing.T) {
	f := newFixture(t, 4, 1)
	c := f.c
	for name, tc := range map[string]struct {
		ev   timeoutEvent
		want bool
	}{
		"this view":       {timeoutEvent{sequence: 1, view: 1}, true},
		"the view before": {timeoutEvent{sequence: 1, view: 0}, false},
		"a view after":    {timeoutEvent{sequence: 1, view: 2}, false},
		"another height":  {timeoutEvent{sequence: 2, view: 1}, false},
	} {
		if got := c.isCurrentTimeout(tc.ev); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
}

// Through the event loop: a timeout event of an old view does not make the validator leave its view.
func TestStaleTimeoutDoesNotChangeTheView(t *testing.T) {
	sys := newTestSystem(4, 60000)
	var timeouts atomic.Int32
	sys.setDrop(func(from, to int, msg *message) bool {
		if msg.Code == msgTimeout {
			timeouts.Add(1)
		}
		return false
	})
	sys.start(t)
	time.Sleep(200 * time.Millisecond)
	for _, b := range sys.backends {
		_ = b.events.Post(timeoutEvent{sequence: 1, view: 7})
		_ = b.events.Post(timeoutEvent{sequence: 9, view: 0})
	}
	time.Sleep(300 * time.Millisecond)
	if n := timeouts.Load(); n != 0 {
		t.Fatalf("%d TIMEOUT messages after the timeouts of views which are not the current one", n)
	}
	_ = sys.backends[0].events.Post(timeoutEvent{sequence: 1, view: 0})
	deadline := time.Now().Add(5 * time.Second)
	for timeouts.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if timeouts.Load() == 0 {
		t.Fatal("the timeout of the current view did not move the validator on")
	}
}

// NEW-VIEW: the leader of the view keeps the ones which are valid, and proposes the block of the highest prepare QC.
func TestLeaderProposesTheHighestPrepareQC(t *testing.T) {
	f := newFixture(t, 4, 2)
	leaderID := f.leader()
	f.c = f.sys.backends[leaderID].engine
	f.c.valSet = f.sys.backends[leaderID].vset
	f.c.current = newViewState(view(1, 2), nil)
	f.c.valSet.CalcProposer(common.Address{}, 2)
	f.c.voted = votedRecord{Height: 1}
	f.c.address = f.sys.backends[leaderID].address
	var proposed atomic.Value
	f.sys.setDrop(func(from, to int, msg *message) bool {
		if msg.Code == msgPropose && to == leaderID {
			var p *proposeMsg
			if msg.Decode(&p) == nil {
				proposed.Store(p)
			}
		}
		return true
	})
	f.c.setPending(&istanbul.Request{Proposal: f.block(leaderID, 99)})
	low, high := f.block(1, 1), f.block((leaderID+1)%4, 2)
	send := func(from int, q *qc, b *types.Block) error {
		nv := &newViewMsg{View: view(1, 2), HighQC: []*qc{}}
		if q != nil {
			raw, _ := rlp.EncodeToBytes(b)
			nv.HighQC, nv.Block = []*qc{q}, raw
		}
		enc, _ := Encode(nv)
		addr := f.sys.backends[from].address
		_, src := f.c.valSet.GetByAddress(addr)
		return f.c.handleNewView(&message{Code: msgNewView, Msg: enc, Address: addr}, src)
	}
	if err := send(0, f.qc(phasePrepare, 0, low, 0, 1, 2), low); err != nil {
		t.Fatal(err)
	}
	if err := send(1, f.qc(phasePrepare, 1, high, 0, 1, 2), high); err != nil {
		t.Fatal(err)
	}
	if proposed.Load() != nil {
		t.Fatal("a proposal with two NEW-VIEW messages of four")
	}
	// invalid ones are refused: the QC of another block, of the wrong phase, a block of another height, no block
	bad := map[string]func() error{
		"a QC for another block": func() error { return send(2, f.qc(phasePrepare, 1, high, 0, 1, 2), low) },
		"a PRECOMMIT QC":         func() error { return send(2, f.qc(phasePreCommit, 1, high, 0, 1, 2), high) },
		"a QC of the same view":  func() error { return send(2, f.qc(phasePrepare, 2, high, 0, 1, 2), high) },
		"too few signatures":     func() error { return send(2, f.qc(phasePrepare, 1, high, 0, 1), high) },
	}
	for name, run := range bad {
		if err := run(); err == nil {
			t.Errorf("a NEW-VIEW with %s was accepted", name)
		}
	}
	if err := send(2, nil, nil); err != nil {
		t.Fatal(err)
	}
	p, _ := proposed.Load().(*proposeMsg)
	if p == nil {
		t.Fatal("no proposal with three NEW-VIEW messages of four")
	}
	if p.Proposal.Hash() != high.Hash() || len(p.Justify) != 1 || p.Justify[0].View.Round.Int64() != 1 {
		t.Fatalf("the proposal is %v with %d justifications, want the block of the QC of view 1", p.Proposal.Hash(), len(p.Justify))
	}
}

// A NEW-VIEW is for the leader of its view: another validator does not keep it.
func TestNewViewForAnotherLeaderIsIgnored(t *testing.T) {
	f := newFixture(t, 4, 0)
	enc, _ := Encode(&newViewMsg{View: view(1, 2), HighQC: []*qc{}})
	addr := f.sys.backends[1].address
	_, src := f.c.valSet.GetByAddress(addr)
	other := f.c.leaderOf(2) != f.c.address
	err := f.c.handleNewView(&message{Code: msgNewView, Msg: enc, Address: addr}, src)
	if other && !errors.Is(err, errIgnored) {
		t.Fatalf("got %v", err)
	}
}

// Twins, lightly: a leader which sends one block to one validator and another to the two others gets no QC for either, the
// views change and all the honest validators decide the same block.
func TestEquivocatingLeader(t *testing.T) {
	sys := newTestSystem(4, 500)
	byz := sys.proposerID(0)
	// the Byzantine leader says nothing by itself, the test speaks for it
	sys.setDrop(func(from, to int, msg *message) bool { return from == byz && to != byz })
	sys.start(t)
	time.Sleep(200 * time.Millisecond)
	a, b := makeBlockBy(1, 1, sys.backends[byz].address), makeBlockBy(1, 2, sys.backends[byz].address)
	var honest []int
	for i := range sys.backends {
		if i != byz {
			honest = append(honest, i)
		}
	}
	for n, i := range honest {
		blk := b
		if n == 0 {
			blk = a
		}
		raw := sys.signedBy(t, byz, msgPropose, &proposeMsg{View: view(1, 0), Proposal: blk}, nil)
		target := sys.backends[i]
		go func() { _ = target.events.Post(istanbul.MessageEvent{Payload: raw}) }()
	}
	sys.request(1)
	sys.waitCommits(t, honest, 1, 40*time.Second)
	first := sys.backends[honest[0]].commits()[0].proposal.Hash()
	for _, i := range honest {
		if got := sys.backends[i].commits()[0].proposal.Hash(); got != first {
			t.Fatalf("validator %d decided %v, validator %d decided %v", i, got, honest[0], first)
		}
	}
}

// ----------------------------------------------------------------------------
// what the review of the engine found

// A safety file which exists and cannot be read is not the same as no file: the validator has lost what it needs to vote
// safely, and it does not vote at this height (the next one is a new start).
func TestCorruptSafetyFileSilencesTheHeight(t *testing.T) {
	for name, raw := range map[string][]byte{
		"garbage":           {1, 2, 3},
		"a QC which is not": mustRLP(t, &record{Voted: votedRecord{Height: 1, View: 2, Phase: 1}, PrepareQC: []*qc{{Phase: 9, View: view(1, 1)}}}),
		"two locks":         mustRLP(t, &record{Voted: votedRecord{Height: 1}, LockedQC: []*qc{{Phase: 2, View: view(1, 1)}, {Phase: 2, View: view(1, 2)}}}),
	} {
		f := newFixture(t, 4, 0)
		f.sys.backends[0].loadFrom = raw
		if _, ok := f.c.restore(1); ok {
			t.Fatalf("%s: restored", name)
		}
		f.c.current.setProposal(f.block(f.leader(), 1))
		if f.c.vote(phasePrepare) {
			t.Fatalf("%s: a vote after a safety file which cannot be read", name)
		}
		// the next height is another one
		f.c.current = newViewState(view(2, 0), nil)
		f.c.voted = votedRecord{Height: 2}
		f.c.current.setProposal(makeBlockBy(2, 1, f.sys.backends[f.leader()].address))
		if !f.c.vote(phasePrepare) {
			t.Fatalf("%s: no vote at the next height", name)
		}
	}
	// no file is a start for the first time
	f := newFixture(t, 4, 0)
	if _, ok := f.c.restore(1); ok || f.c.silentHeight != 0 {
		t.Fatal("no file silenced the validator")
	}
}

func mustRLP(t *testing.T, v interface{}) []byte {
	b, err := rlp.EncodeToBytes(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// The lock is the QC: it holds when its block cannot be read, and it is saved again without the block.
func TestLockSurvivesALostBlock(t *testing.T) {
	f := newFixture(t, 4, 3)
	b := f.block(1, 1)
	f.c.current.setProposal(b)
	f.c.lockedQC = f.qc(phasePreCommit, 3, b, 0, 1, 2) // locked, and no block with it
	if !f.c.vote(phaseCommit) {
		t.Fatal("no vote")
	}
	saved := f.sys.backends[0].state
	g := newFixture(t, 4, 0)
	g.sys.backends[0].loadFrom = saved
	if floor, ok := g.c.restore(1); !ok || floor != 4 {
		t.Fatalf("restore %d %v", floor, ok)
	}
	if g.c.lockedQC == nil || g.c.lockedQC.Digest != b.Hash() || g.c.lockedBlock != nil {
		t.Fatalf("the lock: %v %v", g.c.lockedQC, g.c.lockedBlock)
	}
	other := g.block(2, 9)
	g.c.current = newViewState(view(1, 7), nil)
	g.c.valSet.CalcProposer(common.Address{}, 7)
	leader := g.leader()
	// the validator is locked: a block against the lock is refused
	if err := g.propose(g.block(leader, 5), nil); !errors.Is(err, errUnsafeProposal) {
		t.Fatalf("a block against a lock whose block is lost: %v", err)
	}
	_ = other
}

// A locked block in the safety data with another body than its header names is not taken back: it would be sent on as
// it is. The lock holds.
func TestBlockWithAnotherBodyIsNotRestored(t *testing.T) {
	f := newFixture(t, 4, 3)
	b := f.block(1, 1)
	f.c.current.setProposal(b)
	f.c.lockedQC = f.qc(phasePreCommit, 3, b, 0, 1, 2)
	f.c.lockedBlock = b.WithBody(types.Body{Transactions: []*types.Transaction{types.NewTransaction(0, common.Address{1}, big.NewInt(1), 21000, big.NewInt(1), nil)}})
	if !f.c.vote(phaseCommit) {
		t.Fatal("no vote")
	}
	g := newFixture(t, 4, 0)
	g.sys.backends[0].loadFrom = f.sys.backends[0].state
	if _, ok := g.c.restore(1); !ok {
		t.Fatal("not restored")
	}
	if g.c.lockedQC == nil || g.c.lockedQC.Digest != b.Hash() || g.c.lockedBlock != nil {
		t.Fatalf("the lock: %v %v", g.c.lockedQC, g.c.lockedBlock)
	}
}

// The replicas: what a QC of the leader does, and from whom.
func TestQCHandling(t *testing.T) {
	f := newFixture(t, 4, 0)
	leader := f.leader()
	b := f.block(leader, 1)
	f.c.current.setProposal(b)
	f.c.state = StateVotedPrepare
	votes := func() int { return f.sys.backends[0].saves }
	qcMessage := func(from int, q *qc) error {
		enc, _ := Encode(&qcMsg{QC: q})
		addr := f.sys.backends[from].address
		_, src := f.c.valSet.GetByAddress(addr)
		return f.c.handleQC(&message{Code: msgQC, Msg: enc, Address: addr}, src)
	}
	notLeader := (leader + 1) % 4
	if err := qcMessage(notLeader, f.qc(phasePrepare, 0, b, 0, 1, 2)); !errors.Is(err, errNotFromProposer) {
		t.Fatalf("a QC from a validator which is not the leader: %v", err)
	}
	other := f.block(leader, 2)
	if err := qcMessage(leader, f.qc(phasePrepare, 0, other, 0, 1, 2)); !errors.Is(err, errInconsistentSubject) {
		t.Fatalf("a QC for another block: %v", err)
	}
	if err := qcMessage(leader, f.qc(phasePrepare, 0, b, 0, 1)); err == nil {
		t.Fatal("a QC with two signatures")
	}
	if f.c.prepareQC != nil || f.c.lockedQC != nil {
		t.Fatal("a QC which is not valid changed the state")
	}
	before := votes()
	// the PREPARE QC: the validator keeps it and votes PRECOMMIT, and does not lock
	if err := qcMessage(leader, f.qc(phasePrepare, 0, b, 0, 1, 2)); err != nil {
		t.Fatal(err)
	}
	if f.c.prepareQC == nil || f.c.lockedQC != nil || f.c.state != StateVotedPreCommit || votes() != before+1 {
		t.Fatalf("after the PREPARE QC: prepare %v lock %v state %v votes %d", f.c.prepareQC != nil, f.c.lockedQC != nil, f.c.state, votes()-before)
	}
	if f.c.voted.Phase != phasePreCommit {
		t.Fatalf("voted %+v", f.c.voted)
	}
	// the same QC again is not verified nor voted for again
	if err := qcMessage(leader, f.qc(phasePrepare, 0, b, 0, 1, 2)); err != nil || votes() != before+1 {
		t.Fatalf("the same QC again: %v, %d votes", err, votes()-before)
	}
	// the PRECOMMIT QC locks and the validator votes COMMIT: the COMMIT vote comes after it, never before
	if f.c.voted.Phase >= phaseCommit {
		t.Fatal("a COMMIT vote before the PRECOMMIT QC")
	}
	if err := qcMessage(leader, f.qc(phasePreCommit, 0, b, 0, 1, 2)); err != nil {
		t.Fatal(err)
	}
	if f.c.lockedQC == nil || f.c.lockedQC.Digest != b.Hash() || f.c.state != StateVotedCommit || f.c.voted.Phase != phaseCommit {
		t.Fatalf("after the PRECOMMIT QC: lock %v state %v voted %+v", f.c.lockedQC, f.c.state, f.c.voted)
	}
	// the COMMIT QC decides
	if err := qcMessage(leader, f.qc(phaseCommit, 0, b, 0, 1, 2)); err != nil {
		t.Fatal(err)
	}
	if f.c.state != StateDecided || len(f.sys.backends[0].commits()) != 1 || f.sys.backends[0].commits()[0].proposal.Hash() != b.Hash() {
		t.Fatalf("state %v, %d commits", f.c.state, len(f.sys.backends[0].commits()))
	}
}

// A validator which did not see the PREPARE QC and gets the PRECOMMIT QC locks and votes COMMIT; one which did not see
// either and gets the COMMIT QC (Q validators voted COMMIT, so the block is final) decides.
func TestQCsOutOfOrder(t *testing.T) {
	f := newFixture(t, 4, 0)
	leader := f.leader()
	b := f.block(leader, 1)
	f.c.current.setProposal(b)
	f.c.state = StateVotedPrepare
	enc, _ := Encode(&qcMsg{QC: f.qc(phasePreCommit, 0, b, 0, 1, 2)})
	_, src := f.c.valSet.GetByAddress(f.sys.backends[leader].address)
	if err := f.c.handleQC(&message{Code: msgQC, Msg: enc, Address: f.sys.backends[leader].address}, src); err != nil {
		t.Fatal(err)
	}
	if f.c.lockedQC == nil || f.c.prepareQC != nil {
		t.Fatalf("lock %v prepare %v", f.c.lockedQC != nil, f.c.prepareQC != nil)
	}
}

// A second NEW-VIEW of a validator for a view is not looked at, however it is made (the QC with its signatures in another
// order was a new QC to the cache, and cost a quorum of signature checks each time).
func TestNewViewIsVerifiedOnce(t *testing.T) {
	f := newFixture(t, 4, 2)
	lead := f.leader()
	f.c = f.sys.backends[lead].engine
	f.c.valSet = f.sys.backends[lead].vset
	f.c.current = newViewState(view(1, 2), nil)
	f.c.valSet.CalcProposer(common.Address{}, 2)
	f.c.voted = votedRecord{Height: 1}
	sender := (lead + 1) % 4
	b := f.block((lead+2)%4, 1)
	q := f.qc(phasePrepare, 1, b, 0, 1, 2)
	raw, _ := rlp.EncodeToBytes(b)
	send := func(q *qc) error {
		enc, _ := Encode(&newViewMsg{View: view(1, 2), HighQC: []*qc{q}, Block: raw})
		addr := f.sys.backends[sender].address
		_, src := f.c.valSet.GetByAddress(addr)
		return f.c.handleNewView(&message{Code: msgNewView, Msg: enc, Address: addr}, src)
	}
	if err := send(q); err != nil {
		t.Fatal(err)
	}
	cached := len(f.c.verified)
	reordered := &qc{Phase: q.Phase, View: q.View, Digest: q.Digest, Sigs: [][]byte{q.Sigs[2], q.Sigs[0], q.Sigs[1]}}
	if qcKey(q) != qcKey(reordered) {
		t.Fatal("the key of a QC depends on the order of its signatures")
	}
	for i := 0; i < 5; i++ {
		if err := send(reordered); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.c.verified) != cached || f.c.newViews.count(2) != 1 {
		t.Fatalf("%d QCs cached (was %d), %d NEW-VIEW messages kept", len(f.c.verified), cached, f.c.newViews.count(2))
	}
}

// A restart in the middle of a height, through the start of the core: the lock comes back, and the view is above the last
// one the validator voted in.
func TestRestartThroughStartNewView(t *testing.T) {
	f := newFixture(t, 4, 5)
	b := f.block(1, 1)
	f.c.current.setProposal(b)
	f.c.lockedQC, f.c.lockedBlock = f.qc(phasePreCommit, 5, b, 0, 1, 2), b
	if !f.c.vote(phaseCommit) {
		t.Fatal("no vote")
	}
	saved := f.sys.backends[0].state

	sys := newTestSystem(4, 60000)
	sys.setDrop(func(from, to int, msg *message) bool { return true })
	sys.backends[0].loadFrom = saved
	// the same validators: the restarted core must have the same set, with the same addresses
	for i := range sys.backends {
		sys.backends[i].vset = f.sys.backends[i].vset
		sys.backends[i].address = f.sys.backends[i].address
		sys.backends[i].key = f.sys.backends[i].key
	}
	c := sys.backends[0].engine
	c.address = f.sys.backends[0].address
	c.startNewView(common.Big0)
	if got := c.current.Round().Uint64(); got != 6 {
		t.Fatalf("the validator starts in view %d after a vote in view 5, want 6", got)
	}
	if c.lockedQC == nil || c.lockedQC.Digest != b.Hash() {
		t.Fatal("the lock did not come back through startNewView")
	}
	if c.voted.View != 5 {
		t.Fatalf("voted %+v", c.voted)
	}
}

func TestBacklogOrderHotStuff(t *testing.T) {
	q := newBacklogQueue()
	type key struct{ seq, round, code uint64 }
	want := []key{
		{20_000_000, 2, msgPropose}, {20_000_000, 2, msgQC}, {20_000_000, 2, msgVote},
		{20_000_000, 3, msgPropose}, {20_000_001, 0, msgPropose}, {4_000_000_000, 7, msgQC},
	}
	for _, i := range []int{5, 3, 1, 0, 4, 2} {
		k := want[i]
		q.Push(&backlogItem{msg: &message{Code: k.code}, seq: k.seq, round: k.round, rank: msgPriority[k.code], size: 1})
	}
	for i, k := range want {
		got := q.Pop()
		if got.seq != k.seq || got.round != k.round || got.msg.Code != k.code {
			t.Fatalf("pop %d: %d %d %d, want %+v", i, got.seq, got.round, got.msg.Code, k)
		}
	}
}

func TestSealOfAHeaderWithoutExtra(t *testing.T) {
	b := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(1), Extra: []byte{1, 2, 3}})
	if data, err := sealData(b, big.NewInt(0)); err == nil {
		t.Fatalf("a seal of %x for a header without extra data", data)
	}
}

// The same signature bytes cut in other places are not the QC which was verified: the cache could be fed a QC with
// signatures of the wrong lengths by a QC which had been checked (it was a hit before the lengths were looked at).
func TestQCCacheDoesNotTakeResplitSignatures(t *testing.T) {
	f := newFixture(t, 4, 3)
	b := f.block(1, 1)
	good := f.qc(phasePrepare, 2, b, 0, 1, 2)
	if err := f.c.verifyQC(good, nil); err != nil {
		t.Fatal(err)
	}
	// the signatures in the order of the key (sorted), as one string of bytes, cut in other places
	sorted := append([][]byte{}, good.Sigs...)
	sort.Slice(sorted, func(i, j int) bool { return bytes.Compare(sorted[i], sorted[j]) < 0 })
	var all []byte
	for _, s := range sorted {
		all = append(all, s...)
	}
	// cut points such that the pieces are in the order of their bytes too, so the key of the pieces would be the same string
	var split *qc
	for k1 := 1; k1 < 40 && split == nil; k1++ {
		for k2 := k1 + 1; k2 < 120; k2++ {
			p := [][]byte{all[:k1], all[k1:k2], all[k2:]}
			if bytes.Compare(p[0], p[1]) < 0 && bytes.Compare(p[1], p[2]) < 0 {
				split = &qc{Phase: good.Phase, View: good.View, Digest: good.Digest, Sigs: p}
				break
			}
		}
	}
	if split == nil {
		t.Fatal("no cut found")
	}
	if err := f.c.verifyQC(split, nil); err == nil {
		t.Fatal("the signatures of a verified QC, cut in other places, were taken for a QC")
	}
	if qcKey(good) == qcKey(split) {
		t.Fatal("the key of a QC does not tell where its signatures end")
	}
	// the same with hand made signatures
	a65, b65 := bytes.Repeat([]byte{1}, 65), bytes.Repeat([]byte{2}, 65)
	q1 := &qc{Phase: 1, View: view(1, 1), Sigs: [][]byte{a65, b65}}
	q2 := &qc{Phase: 1, View: view(1, 1), Sigs: [][]byte{append(append([]byte{}, a65...), 2), b65[1:]}}
	if qcKey(q1) == qcKey(q2) {
		t.Fatal("two QCs with the same bytes of signatures cut in other places have the same key")
	}
}

// An unreadable safety file silences the validator for one height, not for ever: at the next height the old file is
// written over, and the validator votes again. An empty file is an unreadable one.
func TestSilenceEndsWithTheHeight(t *testing.T) {
	for name, raw := range map[string][]byte{"garbage": {1, 2, 3}, "an empty file": {}} {
		f := newFixture(t, 4, 0)
		be := f.sys.backends[0]
		be.loadFrom = raw
		if _, ok := f.c.restore(1); ok || f.c.silentHeight != 1 {
			t.Fatalf("%s: restored %v, silent height %d", name, ok, f.c.silentHeight)
		}
		before := be.saves
		if _, ok := f.c.restore(2); ok {
			t.Fatalf("%s: restored at height 2", name)
		}
		if f.c.silentHeight != 0 || be.saves != before+1 {
			t.Fatalf("%s: silent height %d, %d writes: the old file was not written over", name, f.c.silentHeight, be.saves-before)
		}
		var r record
		if err := rlp.DecodeBytes(be.state, &r); err != nil || r.Voted.Height != 2 {
			t.Fatalf("%s: the new record is %+v (%v)", name, r, err)
		}
		f.c.current = newViewState(view(2, 0), nil)
		f.c.current.setProposal(makeBlockBy(2, 1, f.sys.backends[f.leader()].address))
		if !f.c.vote(phasePrepare) {
			t.Fatalf("%s: no vote at height 2", name)
		}
	}
}

// A future message at the head of the queue does not hold back one which is processable: a TIMEOUT of a later view is, a
// VOTE of an earlier one which waits for the proposal is not.
func TestBacklogDoesNotStopAtAFutureMessage(t *testing.T) {
	f := newFixture(t, 4, 1)
	c := f.c
	sub := f.sys.backends[0].events.Subscribe(backlogEvent{})
	defer sub.Unsubscribe()
	addr := f.sys.backends[2].address
	_, src := c.valSet.GetByAddress(addr)
	vote, _ := Encode(&voteMsg{Phase: phasePrepare, View: view(1, 3), Digest: common.Hash{1}})
	tmo, _ := Encode(&timeoutMsg{View: view(1, 5)})
	c.storeBacklog(&message{Code: msgVote, Msg: vote, Address: addr}, src)
	c.storeBacklog(&message{Code: msgTimeout, Msg: tmo, Address: addr}, src)
	c.processBacklog()
	select {
	case ev := <-sub.Chan():
		if e, ok := ev.Data.(backlogEvent); !ok || e.msg.Code != msgTimeout {
			t.Fatalf("the event is %+v", ev.Data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the TIMEOUT behind a future VOTE was not processed")
	}
	if n := c.backlogs[addr].Size(); n != 1 {
		t.Fatalf("%d messages left in the queue, want the VOTE", n)
	}
}
