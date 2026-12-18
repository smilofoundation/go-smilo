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
	"errors"
	"math/big"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// ceil(2N/3), and two quorums always share more validators than the faulty ones can be: with 2F+1 they do not for
// N = 5 (F = 1: two quorums of 3 can share one validator, the faulty one).
func TestQuorumSize(t *testing.T) {
	for n := 1; n <= 100; n++ {
		q := quorumSize(n)
		want := (2*n + 2) / 3
		if float64(q) < 2*float64(n)/3 || float64(q-1) >= 2*float64(n)/3 {
			t.Fatalf("n=%d: quorum %d is not ceil(2n/3)", n, q)
		}
		if q != want {
			t.Fatalf("n=%d: %d != %d", n, q, want)
		}
		f := newTestValidatorSet(n).F()
		if shared := 2*q - n; shared <= f {
			t.Errorf("n=%d f=%d: two quorums of %d share only %d validators, they must share more than f", n, f, q, shared)
		}
		if n-f < q && n > 3 {
			t.Errorf("n=%d f=%d: a quorum of %d is more than the honest validators %d: no progress with f faulty", n, f, q, n-f)
		}
	}
	for n, q := range map[int]int{1: 1, 2: 2, 3: 2, 4: 3, 5: 4, 6: 4, 7: 5, 9: 6, 10: 7} {
		if got := quorumSize(n); got != q {
			t.Errorf("quorumSize(%d) = %d, want %d", n, got, q)
		}
	}
}

func TestRoundChangeMsgCodec(t *testing.T) {
	view := &istanbul.View{Sequence: big.NewInt(3), Round: big.NewInt(2)}
	for name, rc := range map[string]*roundChangeMsg{
		"nothing prepared": {View: view},
		"prepared":         {View: view, Prepared: true, PreparedRound: big.NewInt(1), Proposal: makeBlock(3), Prepares: [][]byte{{1, 2}, {3}}},
		"prepared round 0": {View: view, Prepared: true, PreparedRound: big.NewInt(0), Proposal: makeBlock(3), Prepares: [][]byte{{1}}},
	} {
		t.Run(name, func(t *testing.T) {
			b, err := rlp.EncodeToBytes(rc)
			if err != nil {
				t.Fatal(err)
			}
			var got roundChangeMsg
			if err := rlp.DecodeBytes(b, &got); err != nil {
				t.Fatal(err)
			}
			if got.Prepared != rc.Prepared || got.View.Cmp(rc.View) != 0 || got.Proposal != nil || got.Prepares != nil {
				t.Fatalf("got %+v", got)
			}
			if rc.Prepared && (got.PreparedRound.Cmp(rc.PreparedRound) != 0 || got.Digest != rc.Proposal.Hash()) {
				t.Fatalf("prepared round or block lost: %+v", got)
			}
		})
	}
	// a message which says nothing was prepared and names a block or a round is malformed
	for name, raw := range map[string]interface{}{
		"flag 2":                  []interface{}{view, uint64(2), big.NewInt(0), common.Hash{}},
		"block without prepared":  []interface{}{view, uint64(0), big.NewInt(0), common.Hash{1}},
		"round without prepared":  []interface{}{view, uint64(0), big.NewInt(4), common.Hash{}},
		"the block in the signed": []interface{}{view, uint64(1), big.NewInt(0), []byte{1}, [][]byte{}},
	} {
		t.Run("malformed "+name, func(t *testing.T) {
			b, _ := rlp.EncodeToBytes(raw)
			var got roundChangeMsg
			if err := rlp.DecodeBytes(b, &got); err == nil {
				t.Fatal("accepted")
			}
		})
	}
}

func TestPreprepareMsgCodec(t *testing.T) {
	view := &istanbul.View{Sequence: big.NewInt(1), Round: big.NewInt(1)}
	in := &preprepareMsg{View: view, Proposal: makeBlock(1), RoundChanges: [][]byte{{9, 9}}}
	b, err := rlp.EncodeToBytes(in)
	if err != nil {
		t.Fatal(err)
	}
	var out preprepareMsg
	if err := rlp.DecodeBytes(b, &out); err != nil {
		t.Fatal(err)
	}
	if out.Proposal.Hash() != in.Proposal.Hash() || len(out.RoundChanges) != 1 || !bytes.Equal(out.RoundChanges[0], []byte{9, 9}) {
		t.Fatalf("got %+v", out)
	}
	if err := rlp.DecodeBytes([]byte{0xc0}, &out); err == nil {
		t.Fatal("an empty PRE-PREPARE was accepted")
	}
}

// All validators commit the block of the proposer in round zero, with the seals of a quorum which sign the hash of the
// block with that round, and the next height follows.
func TestHappyPath(t *testing.T) {
	for _, n := range []int{1, 4, 5, 7} {
		n := n
		t.Run(string(rune('0'+n))+" validators", func(t *testing.T) {
			sys := newTestSystem(n, 2000)
			sys.start(t)
			block := sys.blockOf(sys.proposerID(0), 1) // the block of the proposer of the first round
			sys.request(1)
			sys.waitCommits(t, allIDs(n), 1, 10*time.Second)
			sys.request(2)
			sys.waitCommits(t, allIDs(n), 2, 10*time.Second)

			for i, b := range sys.backends {
				c := b.commits()
				if c[0].proposal.Hash() != block.Hash() || c[0].round != 0 {
					t.Fatalf("validator %d committed %v in round %d", i, c[0].proposal.Hash(), c[0].round)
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

// The proposer of round zero is silent: the others ask for round one, whose proposer commits its block.
func TestSilentProposerRoundChange(t *testing.T) {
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
			t.Fatalf("validator %d committed in round 0 without its proposer", i)
		}
	}
}

// A quorum prepared block A in round zero but the COMMIT messages were lost. The proposer of round one has its own
// block B, and it must propose A: the ROUND-CHANGE messages prove that A was prepared.
func TestPreparedBlockIsProposedAgain(t *testing.T) {
	sys := newTestSystem(4, 1000) // round 0 has a second for its PREPARE messages, on a loaded machine too
	p0, p1 := sys.proposerID(0), sys.proposerID(1)
	sys.setDrop(func(from, to int, msg *message) bool {
		if msg.Code != msgCommit {
			return false
		}
		var sub *istanbul.Subject
		if err := msg.Decode(&sub); err != nil {
			return false
		}
		return sub.View.Round.Sign() == 0 // the COMMIT messages of round zero are lost
	})
	sys.start(t)
	blocks := make([]*types.Block, 4)
	for i := range blocks {
		blocks[i] = makeBlockBy(1, uint64(i+1), sys.backends[i].address) // every validator built another block
	}
	sys.requestEach(blocks)
	sys.waitCommits(t, allIDs(4), 1, 30*time.Second)
	for i, b := range sys.backends {
		c := b.commits()[0]
		if c.proposal.Hash() != blocks[p0].Hash() {
			t.Fatalf("validator %d committed %v, the block of the proposer of round 0 (%v) was prepared; its own block was %v",
				i, c.proposal.Hash(), blocks[p0].Hash(), blocks[p1].Hash())
		}
		// round 1, by the proposer of round 1, whose own block is another one: a proposer which took its own
		// block would have been refused by the justification and the block of round 0 would have come later
		if c.round != 1 {
			t.Fatalf("validator %d committed in round %d, want round 1 (the COMMIT messages of round 0 were lost)", i, c.round)
		}
	}
}

// ----------------------------------------------------------------------------
// the justification of a PRE-PREPARE and the proof in a ROUND-CHANGE, checked on a core which is not running

type justificationFixture struct {
	t   *testing.T
	sys *testSystem
	c   *core
	a   *types.Block // the block which was prepared in round 0
	b   *types.Block // another block of the same height
}

func newJustificationFixture(t *testing.T, n int) *justificationFixture {
	sys := newTestSystem(n, 1000)
	c := sys.backends[0].engine
	c.valSet = sys.backends[0].vset
	c.valSet.CalcProposer(common.Address{}, 1)
	c.current = newRoundState(&istanbul.View{Sequence: big.NewInt(1), Round: big.NewInt(1)}, c.valSet, nil)
	// a was made by the proposer of round 0 and prepared, b is a block of the proposer of round 1
	proposer0 := sys.backends[sys.proposerID(0)].address
	proposer1 := c.valSet.GetProposer().Address()
	return &justificationFixture{t: t, sys: sys, c: c, a: makeBlockBy(1, 1, proposer0), b: makeBlockBy(1, 2, proposer1)}
}

func view(seq, round int64) *istanbul.View {
	return &istanbul.View{Sequence: big.NewInt(seq), Round: big.NewInt(round)}
}

// prepares are the signed PREPARE messages of the validators ids for block in round
func (f *justificationFixture) prepares(ids []int, round int64, block *types.Block) [][]byte {
	var out [][]byte
	for _, i := range ids {
		out = append(out, f.sys.signedBy(f.t, i, msgPrepare, &istanbul.Subject{View: view(1, round), Digest: block.Hash()}, nil))
	}
	return out
}

func (f *justificationFixture) roundChange(id int, round int64, rc *roundChangeMsg) []byte {
	rc.View = view(1, round)
	return f.sys.signedBy(f.t, id, msgRoundChange, rc, nil)
}

func (f *justificationFixture) preparedRC(id int, round int64) []byte {
	return f.roundChange(id, round, &roundChangeMsg{Prepared: true, PreparedRound: big.NewInt(0), Proposal: f.a, Prepares: f.prepares([]int{0, 1, 2}, 0, f.a)})
}

func TestJustificationOfPreprepare(t *testing.T) {
	f := newJustificationFixture(t, 4)             // a quorum is 3
	proposer := f.c.valSet.GetProposer().Address() // of round 1
	check := func(p *preprepareMsg) error { return f.c.checkJustification(p, proposer) }
	pp := func(block *types.Block, rcs ...[]byte) *preprepareMsg {
		return &preprepareMsg{View: view(1, 1), Proposal: block, RoundChanges: f.asLeader(rcs)}
	}
	rcA := [][]byte{f.preparedRC(0, 1), f.preparedRC(1, 1), f.preparedRC(2, 1)}
	nothing := func(id int) []byte { return f.roundChange(id, 1, &roundChangeMsg{}) }

	if err := check(pp(f.a, rcA...)); err != nil {
		t.Fatalf("the justified re-proposal of the prepared block: %v", err)
	}
	if err := check(pp(f.b, rcA...)); err == nil {
		t.Fatal("another block than the prepared one was accepted")
	}
	if err := check(pp(f.b, nothing(0), nothing(1), nothing(2))); err != nil {
		t.Fatalf("nothing prepared: any block goes: %v", err)
	}
	// one validator prepared A, the other two did not: the proposal must still be A (the quorum can hold the only one)
	if err := check(pp(f.b, f.preparedRC(0, 1), nothing(1), nothing(2))); err == nil {
		t.Fatal("a prepared block in one of the messages was dropped")
	}
	if err := check(pp(f.a, f.preparedRC(0, 1), nothing(1), nothing(2))); err != nil {
		t.Fatal(err)
	}
	// fewer than a quorum
	if err := check(pp(f.a, rcA[:2]...)); err == nil {
		t.Fatal("two messages are not a quorum of four")
	}
	// a validator counts once
	if err := check(pp(f.a, rcA[0], rcA[0], rcA[1])); err == nil {
		t.Fatal("a validator was counted twice")
	}
	// round zero has no justification, and a round above zero needs one
	if err := check(&preprepareMsg{View: view(1, 0), Proposal: f.a, RoundChanges: rcA}); err == nil {
		t.Fatal("round 0 with a justification")
	}
	if err := check(pp(f.a)); err == nil {
		t.Fatal("round 1 without a justification")
	}
	// a message of another round
	if err := check(pp(f.b, nothing(0), nothing(1), f.roundChange(2, 2, &roundChangeMsg{}))); err == nil {
		t.Fatal("a ROUND-CHANGE of round 2 in the justification of round 1")
	}
	// a PREPARE in the place of a ROUND-CHANGE
	if err := check(pp(f.b, nothing(0), nothing(1), f.prepares([]int{2}, 0, f.a)[0])); err == nil {
		t.Fatal("a PREPARE counted as a ROUND-CHANGE")
	}
	// a bad signature
	bad := append([]byte(nil), nothing(2)...)
	bad[len(bad)-3] ^= 0xff
	if err := check(pp(f.b, nothing(0), nothing(1), bad)); err == nil {
		t.Fatal("a damaged message was accepted")
	}
}

func TestProofOfPreparedBlock(t *testing.T) {
	f := newJustificationFixture(t, 4)
	check := func(rc *roundChangeMsg) error { rc.View = view(1, 1); return f.c.checkPreparedProof(rc) }
	good := func() *roundChangeMsg {
		return &roundChangeMsg{Prepared: true, PreparedRound: big.NewInt(0), Proposal: f.a, Prepares: f.prepares([]int{0, 1, 2}, 0, f.a)}
	}
	if err := check(&roundChangeMsg{}); err != nil {
		t.Fatalf("nothing prepared: %v", err)
	}
	if err := check(good()); err != nil {
		t.Fatalf("a good proof: %v", err)
	}
	rc := good()
	rc.Prepares = rc.Prepares[:2]
	if err := check(rc); err == nil {
		t.Fatal("two PREPARE messages are not a quorum")
	}
	rc = good()
	rc.Prepares = f.prepares([]int{0, 1, 2}, 0, f.b)
	if err := check(rc); err == nil {
		t.Fatal("PREPARE messages for another block")
	}
	rc = good()
	rc.Prepares = f.prepares([]int{0, 1, 2}, 5, f.a)
	if err := check(rc); err == nil {
		t.Fatal("PREPARE messages of another round")
	}
	rc = good()
	rc.Prepares = [][]byte{rc.Prepares[0], rc.Prepares[0], rc.Prepares[0]}
	if err := check(rc); err == nil {
		t.Fatal("one validator three times")
	}
	rc = good()
	rc.PreparedRound = big.NewInt(1) // not before the round of the message
	rc.Prepares = f.prepares([]int{0, 1, 2}, 1, f.a)
	if err := check(rc); err == nil {
		t.Fatal("prepared in the round of the ROUND-CHANGE itself")
	}
	rc = good()
	rc.Proposal = makeSaltedBlock(2, 1) // a block of another height
	if err := check(rc); err == nil {
		t.Fatal("a block of another height")
	}
}

// ----------------------------------------------------------------------------
// single messages

func TestCommitWithBadSealIsRefused(t *testing.T) {
	f := newJustificationFixture(t, 4)
	c := f.c
	c.current = newRoundState(view(1, 0), c.valSet, nil)
	c.current.setProposal(f.a)
	c.state = StatePrepared
	sub := c.current.Subject()

	seal := func(signer int, round int64) []byte {
		data, _ := sealData(f.a, big.NewInt(round))
		s, _ := f.sys.backends[signer].Sign(data)
		return s
	}
	commit := func(from int, s []byte) *message {
		enc, _ := Encode(sub)
		m := &message{Code: msgCommit, Msg: enc, Address: f.sys.backends[from].address, CommittedSeal: s, Signature: []byte{}}
		return m
	}
	src := func(i int) istanbul.Validator { _, v := c.valSet.GetByAddress(f.sys.backends[i].address); return v }

	if err := c.handleCommit(commit(1, seal(2, 0)), src(1)); !errors.Is(err, errInvalidCommittedSeal) {
		t.Fatalf("a seal of another validator: %v", err)
	}
	if err := c.handleCommit(commit(1, seal(1, 7)), src(1)); !errors.Is(err, errInvalidCommittedSeal) {
		t.Fatalf("a seal of another round: %v", err)
	}
	if err := c.handleCommit(commit(1, []byte{1, 2, 3}), src(1)); !errors.Is(err, errInvalidCommittedSeal) {
		t.Fatalf("a short seal: %v", err)
	}
	if c.current.commits.Size() != 0 {
		t.Fatalf("%d commits were recorded", c.current.commits.Size())
	}
	if err := c.handleCommit(commit(1, seal(1, 0)), src(1)); err != nil {
		t.Fatalf("a good commit: %v", err)
	}
	if c.current.commits.Size() != 1 {
		t.Fatal("the good commit was not recorded")
	}
}

func TestSecondPreprepareOfARoundIsIgnored(t *testing.T) {
	f := newJustificationFixture(t, 4)
	c := f.c
	c.current = newRoundState(view(1, 0), c.valSet, nil)
	c.valSet.CalcProposer(common.Address{}, 0)
	c.state = StatePreprepared
	c.current.setProposal(f.a)
	var proposer istanbul.Validator
	proposer = c.valSet.GetProposer()
	enc, _ := Encode(&preprepareMsg{View: view(1, 0), Proposal: f.b})
	m := &message{Code: msgPreprepare, Msg: enc, Address: proposer.Address()}
	if err := c.handlePreprepare(m, proposer); !errors.Is(err, errIgnored) {
		t.Fatalf("a second PRE-PREPARE in the same round: %v", err)
	}
	if c.current.Proposal().Hash() != f.a.Hash() {
		t.Fatal("the proposal of the round was replaced")
	}
}

func TestPreprepareFromAnotherValidatorIsRefused(t *testing.T) {
	f := newJustificationFixture(t, 4)
	c := f.c
	c.current = newRoundState(view(1, 0), c.valSet, nil)
	c.valSet.CalcProposer(common.Address{}, 0)
	var other istanbul.Validator
	for _, v := range c.valSet.List() {
		if !c.valSet.IsProposer(v.Address()) {
			other = v
			break
		}
	}
	enc, _ := Encode(&preprepareMsg{View: view(1, 0), Proposal: f.a})
	if err := c.handlePreprepare(&message{Code: msgPreprepare, Msg: enc, Address: other.Address()}, other); !errors.Is(err, errNotFromProposer) {
		t.Fatalf("got %v", err)
	}
	// and the same for a round above ours: the proposer is the one of that round
	other2 := c.valSet.GetProposer()
	enc, _ = Encode(&preprepareMsg{View: view(1, 1), Proposal: f.a})
	if err := c.handlePreprepare(&message{Code: msgPreprepare, Msg: enc, Address: other2.Address()}, other2); !errors.Is(err, errNotFromProposer) {
		t.Fatalf("the proposer of round 0 sent the PRE-PREPARE of round 1: %v", err)
	}
}

// The timer of a round which expired just before the validator moved to the next round posts its event after the move:
// the event must not end the round the validator is in now (it did, and a validator skipped a round it never waited for).
func TestStaleTimeoutIsIgnored(t *testing.T) {
	f := newJustificationFixture(t, 4)
	c := f.c // at height 1, round 1
	for name, tc := range map[string]struct {
		ev   timeoutEvent
		want bool
	}{
		"this round":       {timeoutEvent{sequence: 1, round: 1}, true},
		"the round before": {timeoutEvent{sequence: 1, round: 0}, false},
		"a round after":    {timeoutEvent{sequence: 1, round: 2}, false},
		"another height":   {timeoutEvent{sequence: 2, round: 1}, false},
	} {
		if got := c.isCurrentTimeout(tc.ev); got != tc.want {
			t.Errorf("%s: %v, want %v", name, got, tc.want)
		}
	}
	c.current = nil
	if c.isCurrentTimeout(timeoutEvent{sequence: 1, round: 1}) {
		t.Error("a timeout without a round")
	}
}

// Through the event loop: a timeout event of an old round does not make the validator ask for the next round, one of
// the current round does.
func TestStaleTimeoutDoesNotChangeRound(t *testing.T) {
	sys := newTestSystem(4, 60000) // the real timers do not fire in this test
	var changes atomic.Int32
	sys.setDrop(func(from, to int, msg *message) bool {
		if msg.Code == msgRoundChange {
			changes.Add(1)
		}
		return false
	})
	sys.start(t)
	time.Sleep(200 * time.Millisecond) // the first round of the first height is started

	for _, b := range sys.backends {
		_ = b.events.Post(timeoutEvent{sequence: 1, round: 7}) // the timer of a round which is over
		_ = b.events.Post(timeoutEvent{sequence: 9, round: 0}) // and one of another height
	}
	time.Sleep(300 * time.Millisecond)
	if n := changes.Load(); n != 0 {
		t.Fatalf("%d ROUND-CHANGE messages after timeouts of rounds which are not the current one", n)
	}

	_ = sys.backends[0].events.Post(timeoutEvent{sequence: 1, round: 0})
	deadline := time.Now().Add(5 * time.Second)
	for changes.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if changes.Load() == 0 {
		t.Fatal("the timeout of the current round did not ask for the next one")
	}
}

// A block which is proposed for the first time names its proposer as the coinbase. One which was prepared before keeps
// the coinbase of the proposer of the round in which it was proposed.
func TestCoinbaseOfAProposal(t *testing.T) {
	f := newJustificationFixture(t, 4)
	proposer := f.c.valSet.GetProposer().Address() // of round 1
	check := func(p *preprepareMsg) error { return f.c.checkJustification(p, proposer) }
	nothing := func(id int) []byte { return f.roundChange(id, 1, &roundChangeMsg{}) }
	rcs := [][]byte{nothing(0), nothing(1), nothing(2)}
	pp := func(b *types.Block) *preprepareMsg {
		return &preprepareMsg{View: view(1, 1), Proposal: b, RoundChanges: rcs}
	}

	mine := makeBlockBy(1, 5, proposer)
	other := makeBlockBy(1, 5, f.sys.backends[(f.sys.proposerID(1)+1)%4].address)
	if err := check(pp(mine)); err != nil {
		t.Fatalf("a new block of the proposer: %v", err)
	}
	if err := check(pp(other)); err == nil {
		t.Fatal("a new block which names another validator as the coinbase")
	}
	// round 0
	if err := check(&preprepareMsg{View: view(1, 0), Proposal: other}); err == nil {
		t.Fatal("round 0: a new block which names another validator as the coinbase")
	}
	// the block of a prepared round is proposed again by another validator: its coinbase is the first proposer's
	if err := check(&preprepareMsg{View: view(1, 1), Proposal: f.a, RoundChanges: f.asLeader([][]byte{f.preparedRC(0, 1), f.preparedRC(1, 1), f.preparedRC(2, 1)})}); err != nil {
		t.Fatalf("a prepared block: %v", err)
	}
}

// The highest prepared round of the messages decides, not the first or the last one.
func TestHighestPreparedRoundDecides(t *testing.T) {
	f := newJustificationFixture(t, 4)
	proposer := f.c.valSet.GetProposer().Address()
	f.c.current = newRoundState(view(1, 3), f.c.valSet, nil)
	preparedIn := func(id int, round int64, block *types.Block) []byte {
		return f.roundChange(id, 3, &roundChangeMsg{Prepared: true, PreparedRound: big.NewInt(round), Proposal: block, Prepares: f.prepares([]int{0, 1, 2}, round, block)})
	}
	pp := func(b *types.Block, rcs ...[]byte) *preprepareMsg {
		return &preprepareMsg{View: view(1, 3), Proposal: b, RoundChanges: f.asLeader(rcs)}
	}
	c := f.c
	c.valSet.CalcProposer(common.Address{}, 3)
	proposer = c.valSet.GetProposer().Address()
	// a was prepared in round 0, b in round 2: b wins whatever the order of the messages
	for _, order := range [][]int{{0, 1, 2}, {2, 1, 0}, {1, 2, 0}} {
		var rcs [][]byte
		for _, k := range order {
			switch k {
			case 0:
				rcs = append(rcs, preparedIn(0, 0, f.a))
			case 1:
				rcs = append(rcs, f.roundChange(1, 3, &roundChangeMsg{}))
			case 2:
				rcs = append(rcs, preparedIn(2, 2, f.b))
			}
		}
		if err := c.checkJustification(pp(f.b, rcs...), proposer); err != nil {
			t.Fatalf("order %v: the block of the highest round: %v", order, err)
		}
		if err := c.checkJustification(pp(f.a, rcs...), proposer); err == nil {
			t.Fatalf("order %v: the block of the lower round was accepted", order)
		}
	}
}

// Rounds and heights which do not fit their types are not messages of the round they truncate to (2^64+1 is not 1), and
// a round far ahead of ours is refused: the sets of the rounds are bounded.
func TestRoundsOfTheNetworkAreBounded(t *testing.T) {
	f := newJustificationFixture(t, 4)
	c := f.c // height 1, round 1
	big64 := new(big.Int).Lsh(big.NewInt(1), 64)
	for name, v := range map[string]*istanbul.View{
		"2^64+1":          {Sequence: big.NewInt(1), Round: new(big.Int).Add(big64, big.NewInt(1))},
		"above uint32":    {Sequence: big.NewInt(1), Round: big.NewInt(1 << 32)},
		"negative":        {Sequence: big.NewInt(1), Round: big.NewInt(-1)},
		"negative height": {Sequence: big.NewInt(-1), Round: big.NewInt(1)},
		"height 2^64":     {Sequence: big64, Round: big.NewInt(1)},
		"nil round":       {Sequence: big.NewInt(1)},
		"nil":             nil,
	} {
		for _, code := range []uint64{msgPreprepare, msgPrepare, msgCommit, msgRoundChange} {
			if err := c.checkMessage(code, v); err == nil {
				t.Errorf("%s: code %d accepted", name, code)
			}
		}
	}
	// far ahead: a PRE-PREPARE (its justification costs a quorum of quorums of signatures) is refused, a PREPARE waits as
	// a future message, a ROUND-CHANGE counts (the validator which was away learns the round of the network from them)
	far := view(1, 1+maxRoundsAhead+1)
	if err := c.checkMessage(msgPreprepare, far); !errors.Is(err, errInvalidMessage) {
		t.Errorf("PRE-PREPARE far ahead: %v", err)
	}
	if err := c.checkMessage(msgPreprepare, view(1, 1+maxRoundsAhead)); err != nil {
		t.Errorf("PRE-PREPARE at the edge: %v", err)
	}
	if err := c.checkMessage(msgRoundChange, far); err != nil {
		t.Errorf("ROUND-CHANGE far ahead: %v", err)
	}
	if err := c.checkMessage(msgPrepare, far); !errors.Is(err, errFutureMessage) {
		t.Errorf("PREPARE far ahead: %v", err)
	}
	// the decoders refuse them too
	for _, v := range []*istanbul.View{{Sequence: big.NewInt(1), Round: new(big.Int).Add(big64, big.NewInt(2))}, {Sequence: big64, Round: big.NewInt(0)}} {
		raw, _ := rlp.EncodeToBytes(&roundChangeMsg{View: v})
		var rc roundChangeMsg
		if err := rlp.DecodeBytes(raw, &rc); err == nil {
			t.Errorf("a ROUND-CHANGE of view %v was decoded", v)
		}
		raw, _ = rlp.EncodeToBytes([]interface{}{v, makeBlock(1), [][]byte{}})
		var pp preprepareMsg
		if err := rlp.DecodeBytes(raw, &pp); err == nil {
			t.Errorf("a PRE-PREPARE of view %v was decoded", v)
		}
	}
}

// One validator sending ROUND-CHANGE messages of rounds 2^64+r (which truncate to r) cannot take the place of its real
// message nor poison the justification: the message is refused before it is stored.
func TestHugeRoundChangeIsNotStored(t *testing.T) {
	f := newJustificationFixture(t, 4)
	c := f.c
	big64 := new(big.Int).Lsh(big.NewInt(1), 64)
	_, src := c.valSet.GetByAddress(f.sys.backends[3].address)
	enc, _ := Encode(&roundChangeMsg{View: &istanbul.View{Sequence: big.NewInt(1), Round: new(big.Int).Add(big64, big.NewInt(2))}})
	// the sender is valid: the payload does not even decode
	m := &message{Code: msgRoundChange, Msg: enc, Address: f.sys.backends[3].address}
	if err := c.handleRoundChange(m, src); err == nil {
		t.Fatal("accepted")
	}
	if c.roundChanges.count(2) != 0 {
		t.Fatal("the message was stored under round 2")
	}
}

// F+1 validators past our round move us to the smallest of their rounds, and we ask for it.
func TestFPlusOneMovesToTheirRound(t *testing.T) {
	sys := newTestSystem(4, 60000)
	var rcs atomic.Int32
	sys.setDrop(func(from, to int, msg *message) bool {
		if msg.Code == msgRoundChange && from == 0 && to == 0 { // once for each broadcast
			rcs.Add(1)
		}
		return true // nothing is delivered: the test drives the core by hand
	})
	c := sys.backends[0].engine
	c.valSet = sys.backends[0].vset
	c.current = newRoundState(view(1, 0), c.valSet, nil)
	c.valSet.CalcProposer(common.Address{}, 0)
	send := func(from int, round int64) {
		raw := sys.signedBy(t, from, msgRoundChange, &roundChangeMsg{View: view(1, round)}, nil)
		m := new(message)
		if err := m.FromPayload(raw, c.validateFn); err != nil {
			t.Fatal(err)
		}
		_, src := c.valSet.GetByAddress(m.Address)
		if err := c.handleRoundChange(m, src); err != nil {
			t.Fatal(err)
		}
	}
	send(1, 5)
	if r := c.current.Round().Uint64(); r != 0 {
		t.Fatalf("one validator (F = 1) moved us to round %d", r)
	}
	send(2, 3)
	if r := c.current.Round().Uint64(); r != 3 {
		t.Fatalf("F+1 validators past us (rounds 5 and 3): we are in round %d, want 3", r)
	}
	if rcs.Load() != 1 {
		t.Fatalf("%d ROUND-CHANGE messages sent, want 1", rcs.Load())
	}
}

// The proposer of round 0 proposes a block which cannot be verified (its state is wrong, in the node): nobody prepares
// it, the round changes, and the block of the proposer of round 1 is committed. The chain does not stop.
func TestProposalWhichDoesNotVerifyCostsOneRound(t *testing.T) {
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
			t.Fatalf("validator %d committed %v in round %d, want the block of the proposer of round 1 (%v) in round 1", i, c.proposal.Hash(), c.round, want)
		}
	}
	// and the next height goes on as usual
	sys.request(2)
	sys.waitCommits(t, allIDs(4), 2, 30*time.Second)
}

// A validator which was away for a long time (the network lost its quorum and went through thousands of rounds) learns
// the round of the others from their ROUND-CHANGE messages, whatever it is, and a validator keeps only its highest
// messages: the memory is bounded by the number of validators, not by the rounds they name.
func TestFarRoundsAreFollowedAndBounded(t *testing.T) {
	sys := newTestSystem(4, 60000)
	sys.setDrop(func(from, to int, msg *message) bool { return true })
	c := sys.backends[0].engine
	c.valSet = sys.backends[0].vset
	c.valSet.CalcProposer(common.Address{}, 0)
	c.current = newRoundState(view(1, 1), c.valSet, nil)
	send := func(from int, round int64) {
		raw := sys.signedBy(t, from, msgRoundChange, &roundChangeMsg{View: view(1, round)}, nil)
		m := new(message)
		if err := m.FromPayload(raw, c.validateFn); err != nil {
			t.Fatal(err)
		}
		_, src := c.valSet.GetByAddress(m.Address)
		if err := c.handleRoundChange(m, src); err != nil {
			t.Fatal(err)
		}
	}
	send(1, 5000)
	send(2, 5001)
	if r := c.current.Round().Uint64(); r != 5000 {
		t.Fatalf("F+1 validators in rounds 5000 and 5001: we are in round %d, want 5000", r)
	}

	// a validator which names a hundred rounds has the highest eight
	for r := int64(6000); r < 6100; r++ {
		send(3, r)
	}
	kept := map[uint64]bool{}
	for round, set := range c.roundChanges.byRound {
		if _, ok := set[sys.backends[3].address]; ok {
			kept[round] = true
		}
	}
	if len(kept) != maxRoundChangesPerSender {
		t.Fatalf("%d messages of one validator are kept, want %d", len(kept), maxRoundChangesPerSender)
	}
	for r := uint64(6100 - maxRoundChangesPerSender); r < 6100; r++ {
		if !kept[r] {
			t.Fatalf("the highest rounds are kept, round %d is not", r)
		}
	}
}

// The backlog of a validator is one queue, and it is capped, whatever number of validator objects the heights make.
func TestBacklogIsByAddressAndCapped(t *testing.T) {
	f := newJustificationFixture(t, 4)
	c := f.c // height 1, round 1
	addr := f.sys.backends[2].address
	for i := 0; i < maxBacklogPerValidator+500; i++ {
		// the validator set is made again for each height: another object for the same validator
		_, src := c.valSet.Copy().GetByAddress(addr)
		enc, _ := Encode(&istanbul.Subject{View: view(int64(5+i%3), 0), Digest: common.Hash{byte(i)}})
		c.storeBacklog(&message{Code: msgPrepare, Msg: enc, Address: addr}, src)
	}
	if len(c.backlogs) != 1 {
		t.Fatalf("%d queues for one validator", len(c.backlogs))
	}
	if n := c.backlogs[addr].Size(); n != maxBacklogPerValidator {
		t.Fatalf("%d messages kept, the cap is %d", n, maxBacklogPerValidator)
	}
	// a queue which is empty goes away
	c.backlogs[addr] = newBacklogQueue()
	c.processBacklog()
	if len(c.backlogs) != 0 {
		t.Fatal("an empty queue stays")
	}
}

// A validator whose chain is at its height already (the block came by the sync) starts the next height: it does not ask
// for the next round of a height which is over.
func TestNoRoundChangeForAHeightWhichIsOver(t *testing.T) {
	sys := newTestSystem(4, 60000)
	var rcs atomic.Int32
	sys.setDrop(func(from, to int, msg *message) bool {
		if msg.Code == msgRoundChange && from == 0 && to == 0 {
			rcs.Add(1)
		}
		return true
	})
	b := sys.backends[0]
	c := b.engine
	c.valSet = b.vset
	c.valSet.CalcProposer(common.Address{}, 0)
	c.current = newRoundState(view(1, 0), c.valSet, nil)
	b.adopt(committedBlock{proposal: makeBlock(1), round: 0}) // the chain has block 1: height 1 is over
	c.sendNextRoundChange()
	if rcs.Load() != 0 {
		t.Fatal("a ROUND-CHANGE for a height which is over")
	}
	if got := c.current.Sequence().Uint64(); got != 2 {
		t.Fatalf("the validator is at height %d, want 2", got)
	}
	if c.current.Round().Sign() != 0 || (c.sentRoundChange != nil && c.sentRoundChange.Sign() != 0) {
		t.Fatal("the new height does not start at round 0 without a message")
	}
}

// IsProposer and IsCurrentProposal are called by the p2p goroutines while the core goroutine changes rounds: run with
// -race.
func TestProposerFlagsAreSafeToRead(t *testing.T) {
	sys := newTestSystem(4, 300)
	sys.start(t)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				for _, b := range sys.backends {
					b.engine.IsProposer()
					b.engine.IsCurrentProposal(common.Hash{1})
				}
			}
		}
	}()
	sys.request(1)
	sys.waitCommits(t, allIDs(4), 1, 20*time.Second)
	sys.request(2)
	sys.waitCommits(t, allIDs(4), 2, 20*time.Second)
	close(stop)
	<-done
	proposers := 0
	for _, b := range sys.backends {
		if b.engine.IsProposer() {
			proposers++
		}
	}
	if proposers != 1 {
		t.Fatalf("%d validators think they propose the round", proposers)
	}
}

// The queue of the future messages of a validator is ordered by height, round and the order of the codes, for any height
// (a float32 priority ties above about 17 thousand blocks, and a PREPARE came out before the PRE-PREPARE of its round).
func TestBacklogOrder(t *testing.T) {
	q := newBacklogQueue()
	type key struct {
		seq, round uint64
		code       uint64
	}
	want := []key{
		{20_000_000, 2, msgPreprepare}, {20_000_000, 2, msgCommit}, {20_000_000, 2, msgPrepare},
		{20_000_000, 3, msgPreprepare}, {20_000_000, 3, msgPrepare},
		{20_000_001, 0, msgPreprepare}, {20_000_001, 0, msgPrepare},
		{4_000_000_000, 7, msgPreprepare}, {4_000_000_000, 7, msgCommit},
	}
	// pushed in the reverse order, and shuffled
	order := []int{8, 3, 5, 0, 7, 1, 4, 6, 2}
	for _, i := range order {
		k := want[i]
		q.Push(&backlogItem{msg: &message{Code: k.code}, seq: k.seq, round: k.round, rank: msgPriority[k.code], size: 1})
	}
	for i, k := range want {
		got := q.Pop()
		if got.seq != k.seq || got.round != k.round || got.msg.Code != k.code {
			t.Fatalf("pop %d: height %d round %d code %d, want %+v", i, got.seq, got.round, got.msg.Code, k)
		}
	}
	if !q.Empty() || q.Bytes() != 0 {
		t.Fatalf("the queue is not empty: %d items, %d bytes", q.Size(), q.Bytes())
	}
}

// A validator which sends messages with big payloads fills its budget of bytes, not the memory of the node.
func TestBacklogByteBudget(t *testing.T) {
	f := newJustificationFixture(t, 4)
	c := f.c
	addr := f.sys.backends[2].address
	_, src := c.valSet.GetByAddress(addr)
	// PRE-PREPARE messages of a block with 1 MiB of extra data
	for i := 0; i < 40; i++ {
		h := makeBlock(5).Header()
		h.GasLimit = uint64(i)
		tx := types.NewTx(&types.LegacyTx{Data: make([]byte, 1<<20)}) // the extra data of a header is capped, a transaction is not
		block := types.NewBlockWithHeader(h).WithBody(types.Body{Transactions: []*types.Transaction{tx}})
		enc, _ := Encode(&preprepareMsg{View: view(5, 0), Proposal: block})
		c.storeBacklog(&message{Code: msgPreprepare, Msg: enc, Address: addr}, src)
	}
	if got := c.backlogs[addr].Bytes(); got > maxBacklogBytes {
		t.Fatalf("%d bytes kept, the budget is %d", got, maxBacklogBytes)
	}
	if n := c.backlogs[addr].Size(); n < 10 || n > 17 {
		t.Fatalf("%d messages of 1 MiB kept", n)
	}
}

// The seal of a block whose header has no QBFT extra data is an error, not the hash of nothing which every validator
// would sign.
func TestSealOfAHeaderWithoutExtra(t *testing.T) {
	b := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(1), Extra: []byte{1, 2, 3}})
	if data, err := sealData(b, big.NewInt(0)); err == nil {
		t.Fatalf("a seal of %x for a header without extra data", data)
	}
	if _, err := sealData(makeBlock(1), big.NewInt(0)); err != nil {
		t.Fatalf("a good header: %v", err)
	}
}

// A future message at the head of the queue does not hold back one which is processable: a ROUND-CHANGE of a later round is,
// a PREPARE of an earlier one which waits for the proposal is not.
func TestBacklogDoesNotStopAtAFutureMessage(t *testing.T) {
	f := newJustificationFixture(t, 4)
	c := f.c // height 1, round 1
	sub := f.sys.backends[0].events.Subscribe(backlogEvent{})
	defer sub.Unsubscribe()
	addr := f.sys.backends[2].address
	_, src := c.valSet.GetByAddress(addr)
	prepare, _ := Encode(&istanbul.Subject{View: view(1, 3), Digest: common.Hash{1}})
	rc, _ := Encode(&roundChangeMsg{View: view(1, 5)})
	c.storeBacklog(&message{Code: msgPrepare, Msg: prepare, Address: addr}, src)
	c.storeBacklog(&message{Code: msgRoundChange, Msg: rc, Address: addr}, src)
	c.processBacklog()
	select {
	case ev := <-sub.Chan():
		if e, ok := ev.Data.(backlogEvent); !ok || e.msg.Code != msgRoundChange {
			t.Fatalf("the event is %+v", ev.Data)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the ROUND-CHANGE behind a future PREPARE was not processed")
	}
	if n := c.backlogs[addr].Size(); n != 1 {
		t.Fatalf("%d messages left in the queue, want the PREPARE", n)
	}
}
