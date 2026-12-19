package core

import (
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
)

// line is the mesh of a chain of validators: each is the peer of its neighbours only.
func line(a, b int) bool { return a-b == 1 || b-a == 1 }

// star is the mesh in which validator 0 is the peer of everybody and nobody else is.
func star(a, b int) bool { return a == 0 || b == 0 }

// ring is the mesh in which each validator is the peer of two.
func ring(n int) func(a, b int) bool {
	return func(a, b int) bool { d := (a - b + n) % n; return d == 1 || d == n-1 }
}

// The validators decide in view zero when they are not all peers of each other: what is for the leader is passed on, and
// so are its messages.
func TestPartialMesh(t *testing.T) {
	for name, c := range map[string]struct {
		n     int
		links func(a, b int) bool
	}{
		"a line of 4": {4, line}, "a star of 4": {4, star}, "a ring of 4": {4, ring(4)},
		"a line of 7": {7, line}, "a ring of 7": {7, ring(7)},
	} {
		t.Run(name, func(t *testing.T) {
			sys := newTestSystem(c.n, 4000)
			sys.links = c.links
			sys.start(t)
			const heights = 3
			for h := int64(1); h <= heights; h++ {
				sys.request(h)
				sys.waitCommits(t, allIDs(c.n), int(h), 20*time.Second)
			}
			for i, b := range sys.backends {
				for _, committed := range b.commits() {
					if committed.round != 0 {
						t.Fatalf("validator %d: block %v in view %d", i, committed.proposal.Number(), committed.round)
					}
				}
			}
		})
	}
}

// What is passed on: once for a sender, a kind of message, a view and a phase; only for this height and the views near
// this one; a PROPOSE and a QC only of the leader of the view; nothing which is for this validator.
func TestForwardBounds(t *testing.T) {
	f := newFixture(t, 4, 0)
	f.c.address = f.sys.backends[0].address
	f.c.forwarded = make(map[forwardKey]struct{})
	var sent atomic.Int32
	f.sys.links = func(a, b int) bool { return true }
	f.sys.setDrop(func(from, to int, msg *message) bool {
		if from == 0 {
			sent.Add(1)
		}
		return true
	})

	// two views of the height: one which validator 0 leads and one which it does not (round robin: of four views one is its)
	mine, theirs := int64(-1), int64(-1)
	for v := int64(0); v < 4; v++ {
		if f.c.leaderOf(uint64(v)) == f.c.address {
			mine = v
		} else if theirs < 0 {
			theirs = v
		}
	}
	if mine < 0 || theirs < 0 {
		t.Fatalf("views %d and %d", mine, theirs)
	}
	leader := f.c.leaderOf(uint64(theirs))
	sender := f.sys.backends[1].address
	msg := func(code uint64, from common.Address, body interface{}) *message {
		payload, err := Encode(body)
		if err != nil {
			t.Fatal(err)
		}
		return &message{Code: code, Msg: payload, Address: from}
	}
	vote := func(seq, v int64, phase uint64) *message {
		return msg(msgVote, sender, &voteMsg{Phase: phase, View: view(seq, v), Digest: common.Hash{1}})
	}
	timeout := func(v int64) *message { return msg(msgTimeout, sender, &timeoutMsg{View: view(1, v)}) }

	n := 0
	forwards := func(what string, m *message, handled, want bool) {
		t.Helper()
		n++
		sent.Store(0)
		// a payload of its own each time: the backend does not send one twice
		f.c.forward(m, []byte{byte(n)}, handled)
		if got := sent.Load() > 0; got != want {
			t.Fatalf("%s: passed on %v", what, got)
		}
	}
	forwards("a vote for another leader", vote(1, theirs, phasePrepare), false, true)
	forwards("the same vote again", vote(1, theirs, phasePrepare), false, false)
	forwards("a vote of another phase", vote(1, theirs, phaseCommit), false, true)
	forwards("a vote for this validator", vote(1, mine, phasePrepare), false, false)
	forwards("a vote of another height", vote(2, theirs, phasePreCommit), false, false)
	forwards("a view far ahead", timeout(forwardViews+1), false, false)
	forwards("the last view in reach", timeout(forwardViews), false, true)
	forwards("a message which relay has gossiped", timeout(1), true, false)
	forwards("a message of this validator", msg(msgTimeout, f.c.address, &timeoutMsg{View: view(1, 2)}), false, false)
	forwards("a message which cannot be read", &message{Code: msgTimeout, Msg: []byte{1}, Address: sender}, false, false)
	forwards("no message", nil, false, false)
	forwards("a NEW-VIEW for another leader", msg(msgNewView, sender, &newViewMsg{View: view(1, theirs)}), true, true)

	qcOf := &qc{Phase: phasePrepare, View: view(1, theirs), Digest: common.Hash{1}, Sigs: [][]byte{{1}}}
	other := sender
	if other == leader {
		other = f.sys.backends[2].address
	}
	forwards("a QC of a validator which does not lead the view", msg(msgQC, other, &qcMsg{QC: qcOf}), false, false)
	forwards("a QC of the leader", msg(msgQC, leader, &qcMsg{QC: qcOf}), false, true)
}
