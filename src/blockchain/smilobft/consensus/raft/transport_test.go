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

package raft

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/assert"
	"go.etcd.io/raft/v3/raftpb"
)

type recorder struct {
	mu          sync.Mutex
	unreachable []uint64
	snapshots   map[uint64][]bool
}

func (r *recorder) reportUnreachable(id uint64) {
	r.mu.Lock()
	r.unreachable = append(r.unreachable, id)
	r.mu.Unlock()
}
func (r *recorder) reportSnapshot(id uint64, ok bool) {
	r.mu.Lock()
	if r.snapshots == nil {
		r.snapshots = map[uint64][]bool{}
	}
	r.snapshots[id] = append(r.snapshots[id], ok)
	r.mu.Unlock()
}

type sink struct {
	mu   sync.Mutex
	fail map[uint64]bool
	got  map[uint64]int
	slow chan struct{}
}

func (s *sink) send(to uint64, payload []byte) error {
	if s.slow != nil {
		<-s.slow
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.got == nil {
		s.got = map[uint64]int{}
	}
	if s.fail[to] {
		return errors.New("no peer")
	}
	s.got[to]++
	return nil
}

// The library has to be told how a send went: a snapshot which failed or finished, and a member which cannot be reached.
func TestTransportReports(t *testing.T) {
	rec, snd := &recorder{}, &sink{fail: map[uint64]bool{3: true}}
	tr := newTransport(rec, snd, log.New())
	defer tr.close()
	tr.sendAll([]raftpb.Message{
		{Type: raftpb.MsgApp, To: 2}, {Type: raftpb.MsgSnap, To: 2, Snapshot: &raftpb.Snapshot{}},
		{Type: raftpb.MsgApp, To: 3}, {Type: raftpb.MsgSnap, To: 3, Snapshot: &raftpb.Snapshot{}},
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		rec.mu.Lock()
		done := len(rec.snapshots[2]) == 1 && len(rec.snapshots[3]) == 1 && len(rec.unreachable) == 2
		rec.mu.Unlock()
		if done || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	assert.Equal(t, []bool{true}, rec.snapshots[2], "a snapshot which was sent is reported as finished")
	assert.Equal(t, []bool{false}, rec.snapshots[3], "a snapshot which failed is reported as failed: the leader goes on with the member")
	assert.Equal(t, []uint64{3, 3}, rec.unreachable, "the member which cannot be reached is reported for each message")
}

// A member which cannot keep up does not block the node: the messages past the queue are dropped and the member is reported unreachable.
func TestTransportQueueIsBounded(t *testing.T) {
	rec, snd := &recorder{}, &sink{slow: make(chan struct{})}
	tr := newTransport(rec, snd, log.New())
	msgs := make([]raftpb.Message, peerQueue+50)
	for i := range msgs {
		msgs[i] = raftpb.Message{Type: raftpb.MsgApp, To: 2}
	}
	done := make(chan struct{})
	go func() { tr.sendAll(msgs); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the node waited for a member which does not answer")
	}
	rec.mu.Lock()
	dropped := len(rec.unreachable)
	rec.mu.Unlock()
	assert.GreaterOrEqual(t, dropped, 49, "the messages which did not fit were reported")
	close(snd.slow)
	tr.close()
}
