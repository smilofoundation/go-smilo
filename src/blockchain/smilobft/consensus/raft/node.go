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
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"
)

// compactWindow is how many applied entries the log keeps behind the applied index. The chain is the state
// machine, and it writes its state to disk only now and then (a crash can bring its head back by many blocks):
// the entries of the last blocks have to stay for a restart, and for a follower which is a little late. A variable
// for the tests.
var compactWindow uint64 = 1024

const (
	// maxMessageSize is the size of the entries of one message of the library. A block above it is sent alone.
	maxMessageSize = 4 << 20
	// maxInflight is the number of messages with entries which are sent to a follower before its answer.
	maxInflight = 16
	// peerQueue is the number of messages which wait to be sent to one member.
	peerQueue = 256
)

// stateMachine is what the log is applied to.
type stateMachine interface {
	// apply deals with the data of one entry of the log, in the order of the log. It returns when the entry is dealt
	// with, or an error when it cannot be (the node is stopping: stop is closed).
	apply(index uint64, data []byte, stop <-chan struct{}) error
}

// sender puts a message on the wire to a member. It may block (the wire is slow): the node calls it from a goroutine of the member.
type sender interface {
	send(to uint64, payload []byte) error
}

// clusterConfig is the setting of one node of the cluster.
type clusterConfig struct {
	id             uint64
	members        []common.Address // the id of members[i] is i+1
	tick           time.Duration
	electionTicks  int
	heartbeatTicks int
}

// raftLogger puts the messages of the library in the log of the node at debug level (the library is chatty).
type raftLogger struct{ l log.Logger }

func (r raftLogger) Debug(v ...interface{})              { r.l.Trace(fmt.Sprint(v...)) }
func (r raftLogger) Debugf(f string, v ...interface{})   { r.l.Trace(fmt.Sprintf(f, v...)) }
func (r raftLogger) Error(v ...interface{})              { r.l.Error(fmt.Sprint(v...)) }
func (r raftLogger) Errorf(f string, v ...interface{})   { r.l.Error(fmt.Sprintf(f, v...)) }
func (r raftLogger) Info(v ...interface{})               { r.l.Debug(fmt.Sprint(v...)) }
func (r raftLogger) Infof(f string, v ...interface{})    { r.l.Debug(fmt.Sprintf(f, v...)) }
func (r raftLogger) Warning(v ...interface{})            { r.l.Warn(fmt.Sprint(v...)) }
func (r raftLogger) Warningf(f string, v ...interface{}) { r.l.Warn(fmt.Sprintf(f, v...)) }
func (r raftLogger) Fatal(v ...interface{})              { r.l.Crit(fmt.Sprint(v...)) }
func (r raftLogger) Fatalf(f string, v ...interface{})   { r.l.Crit(fmt.Sprintf(f, v...)) }
func (r raftLogger) Panic(v ...interface{})              { panic(fmt.Sprint(v...)) }
func (r raftLogger) Panicf(f string, v ...interface{})   { panic(fmt.Sprintf(f, v...)) }

// applyBatch is what the run loop hands to the apply goroutine.
type applyBatch struct {
	snapshot *raftpb.Snapshot
	entries  []raftpb.Entry
}

// node is one member of the cluster: the library's node, the log on disk, the transport and the goroutine which applies the log.
type node struct {
	cfg  clusterConfig
	log  log.Logger
	sm   stateMachine
	wal  *wal
	snd  *transport
	mem  *raft.MemoryStorage
	n    raft.Node
	stop chan struct{}
	wg   sync.WaitGroup

	// the state which the API and the engine read
	lead  atomic.Uint64
	term  atomic.Uint64
	state atomic.Uint32 // raft.StateType
	// the hard state last saved (for the rewrite of the file), owned by the run loop
	hard raftpb.HardState

	// the queue between the run loop and the apply goroutine (unbounded: the run loop must not wait for a block insert)
	qmu   sync.Mutex
	qcond *sync.Cond
	queue []applyBatch

	confState   raftpb.ConfState // owned by the apply goroutine
	applied     atomic.Uint64
	lastCompact uint64
	needRewrite atomic.Bool
	storeMu     sync.Mutex   // the log on disk and in memory change together: the run loop (a Ready), the compaction, the rewrite
	failure     atomic.Value // error: the node stopped by itself
	stopOnce    sync.Once
}

// errNodeStopped is returned when the node is not running.
var errNodeStopped = errors.New("raft: the node is stopped")

// startNode opens the log in dir (memory when empty) and starts the node.
func startNode(cfg clusterConfig, dir string, sm stateMachine, snd sender, logger log.Logger) (*node, error) {
	w, st, err := openWAL(dir)
	if err != nil {
		return nil, err
	}
	mem := raft.NewMemoryStorage()
	if !raft.IsEmptySnap(st.snapshot) {
		if err := mem.ApplySnapshot(st.snapshot); err != nil {
			w.close()
			return nil, err
		}
	}
	if !raft.IsEmptyHardState(st.hard) {
		if err := mem.SetHardState(st.hard); err != nil {
			w.close()
			return nil, err
		}
	}
	if len(st.entries) > 0 {
		if err := mem.Append(st.entries); err != nil {
			w.close()
			return nil, fmt.Errorf("raft: the log does not follow its snapshot: %w", err)
		}
	}
	n := &node{cfg: cfg, log: logger, sm: sm, wal: w, mem: mem, stop: make(chan struct{}), hard: st.hard}
	n.qcond = sync.NewCond(&n.qmu)
	n.snd = newTransport(n, snd, logger)

	rc := &raft.Config{
		ID:                        cfg.id,
		ElectionTick:              cfg.electionTicks,
		HeartbeatTick:             cfg.heartbeatTicks,
		Storage:                   mem,
		MaxSizePerMsg:             maxMessageSize,
		MaxInflightMsgs:           maxInflight,
		CheckQuorum:               true,
		PreVote:                   true,
		DisableProposalForwarding: true,
		Logger:                    raftLogger{logger},
	}
	if st.fresh {
		peers := make([]raft.Peer, len(cfg.members))
		for i, m := range cfg.members {
			peers[i] = raft.Peer{ID: uint64(i + 1), Context: m.Bytes()}
		}
		n.n = raft.StartNode(rc, peers)
	} else {
		n.n = raft.RestartNode(rc)
	}
	if !raft.IsEmptySnap(st.snapshot) {
		n.confState = st.snapshot.Metadata.ConfState
		n.lastCompact = st.snapshot.Metadata.Index
	}
	n.wg.Add(2)
	go n.run()
	go n.applyLoop()
	if len(cfg.members) == 1 {
		// a cluster of one has no one to hear from: it leads at once
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		_ = n.n.Campaign(ctx)
		cancel()
	}
	return n, nil
}

// fail stops the node after an error which it cannot go on after (the disk).
func (n *node) fail(err error) {
	n.log.Error("Raft: the node stops", "err", err)
	n.failure.Store(err)
	go n.close()
}

// err is the error which stopped the node, if one did.
func (n *node) err() error {
	if e, ok := n.failure.Load().(error); ok {
		return e
	}
	return nil
}

// close stops the node and waits for its goroutines.
func (n *node) close() {
	n.stopOnce.Do(func() {
		close(n.stop)
		n.qmu.Lock()
		n.qcond.Broadcast()
		n.qmu.Unlock()
		n.snd.close()
		n.wg.Wait()
		n.n.Stop()
		n.wal.close()
	})
}

// run is the loop of the library: the ticks and the Readys.
func (n *node) run() {
	defer n.wg.Done()
	ticker := time.NewTicker(n.cfg.tick)
	defer ticker.Stop()
	for {
		select {
		case <-n.stop:
			return
		case <-ticker.C:
			n.n.Tick()
		case rd := <-n.n.Ready():
			if rd.SoftState != nil {
				n.lead.Store(rd.SoftState.Lead)
				n.state.Store(uint32(rd.SoftState.RaftState))
			}
			// 1. on disk: the entries, the hard state, the snapshot (before a message of this Ready leaves)
			n.storeMu.Lock()
			if err := n.wal.save(rd.HardState, rd.Entries, rd.Snapshot, rd.MustSync); err != nil {
				n.storeMu.Unlock()
				n.fail(fmt.Errorf("the write-ahead log: %w", err))
				return
			}
			if !raft.IsEmptyHardState(rd.HardState) {
				n.hard = rd.HardState
				n.term.Store(rd.HardState.Term)
			}
			// 2. in memory
			if !raft.IsEmptySnap(rd.Snapshot) {
				if err := n.mem.ApplySnapshot(rd.Snapshot); err != nil {
					n.storeMu.Unlock()
					n.fail(fmt.Errorf("the snapshot: %w", err))
					return
				}
			}
			if len(rd.Entries) > 0 {
				if err := n.mem.Append(rd.Entries); err != nil {
					n.storeMu.Unlock()
					n.fail(fmt.Errorf("the entries: %w", err))
					return
				}
			}
			if !raft.IsEmptyHardState(rd.HardState) {
				if err := n.mem.SetHardState(rd.HardState); err != nil {
					n.storeMu.Unlock()
					n.fail(err)
					return
				}
			}
			n.storeMu.Unlock()
			// 3. to the others
			n.snd.sendAll(rd.Messages)
			// 4. to the state machine
			if len(rd.CommittedEntries) > 0 || !raft.IsEmptySnap(rd.Snapshot) {
				b := applyBatch{entries: rd.CommittedEntries}
				if !raft.IsEmptySnap(rd.Snapshot) {
					s := rd.Snapshot
					b.snapshot = &s
				}
				n.push(b)
			}
			if n.needRewrite.Swap(false) {
				if err := n.rewriteWAL(); err != nil {
					n.fail(fmt.Errorf("the rewrite of the write-ahead log: %w", err))
					return
				}
			}
			n.n.Advance()
		}
	}
}

// rewriteWAL writes the file again with what the memory holds (the log after the last compaction). Called from the run loop only,
// which is the only writer.
func (n *node) rewriteWAL() error {
	n.storeMu.Lock()
	defer n.storeMu.Unlock()
	snap, err := n.mem.Snapshot()
	if err != nil {
		return err
	}
	first, err := n.mem.FirstIndex()
	if err != nil {
		return err
	}
	last, err := n.mem.LastIndex()
	if err != nil {
		return err
	}
	var ents []raftpb.Entry
	if last >= first {
		if ents, err = n.mem.Entries(first, last+1, math.MaxUint64); err != nil {
			return err
		}
	}
	return n.wal.rewrite(n.hard, snap, ents)
}

func (n *node) push(b applyBatch) {
	n.qmu.Lock()
	n.queue = append(n.queue, b)
	n.qmu.Unlock()
	n.qcond.Signal()
}

func (n *node) pop() (applyBatch, bool) {
	n.qmu.Lock()
	defer n.qmu.Unlock()
	for len(n.queue) == 0 {
		select {
		case <-n.stop:
			return applyBatch{}, false
		default:
		}
		n.qcond.Wait()
	}
	b := n.queue[0]
	n.queue[0] = applyBatch{}
	n.queue = n.queue[1:]
	return b, true
}

// applyLoop applies the committed entries in the order of the log.
func (n *node) applyLoop() {
	defer n.wg.Done()
	for {
		b, ok := n.pop()
		if !ok {
			return
		}
		if b.snapshot != nil {
			if err := n.checkConfState(b.snapshot.Metadata.ConfState); err != nil {
				n.fail(err)
				return
			}
			n.confState = b.snapshot.Metadata.ConfState
			n.lastCompact = b.snapshot.Metadata.Index
			n.applied.Store(b.snapshot.Metadata.Index)
		}
		for _, e := range b.entries {
			if e.Index <= n.applied.Load() {
				continue
			}
			if err := n.applyEntry(e); err != nil {
				select {
				case <-n.stop:
				default:
					n.fail(fmt.Errorf("applying the entry %d: %w", e.Index, err))
				}
				return
			}
			n.applied.Store(e.Index)
			n.maybeCompact()
		}
	}
}

func (n *node) applyEntry(e raftpb.Entry) error {
	switch e.Type {
	case raftpb.EntryConfChange:
		var cc raftpb.ConfChange
		if err := cc.Unmarshal(e.Data); err != nil {
			return err
		}
		// the cluster is the one of the genesis: a change of it, or a member with another key, is not ours
		if cc.Type != raftpb.ConfChangeAddNode || cc.NodeID == 0 || cc.NodeID > uint64(len(n.cfg.members)) ||
			!bytes.Equal(cc.Context, n.cfg.members[cc.NodeID-1].Bytes()) {
			return fmt.Errorf("the configuration change %v is not the one of the genesis", cc)
		}
		n.confState = *n.n.ApplyConfChange(cc)
		return nil
	case raftpb.EntryNormal:
		if len(e.Data) == 0 {
			return nil // the empty entry of a new term
		}
		return n.sm.apply(e.Index, e.Data, n.stop)
	default:
		return fmt.Errorf("an entry of type %v", e.Type)
	}
}

// checkConfState refuses a snapshot of another cluster than the one of the genesis.
func (n *node) checkConfState(cs raftpb.ConfState) error {
	if len(cs.Voters) != len(n.cfg.members) || len(cs.Learners) != 0 || len(cs.VotersOutgoing) != 0 || len(cs.LearnersNext) != 0 {
		return fmt.Errorf("the snapshot has the cluster %v, not the one of the genesis", cs)
	}
	for _, id := range cs.Voters {
		if id == 0 || id > uint64(len(n.cfg.members)) {
			return fmt.Errorf("the snapshot has the member %d, not one of the genesis", id)
		}
	}
	return nil
}

// maybeCompact cuts the log behind the window of the applied entries.
func (n *node) maybeCompact() {
	applied := n.applied.Load()
	if applied < n.lastCompact+2*compactWindow || applied <= compactWindow {
		return
	}
	at := applied - compactWindow
	n.storeMu.Lock()
	defer n.storeMu.Unlock()
	snap, err := n.mem.CreateSnapshot(at, &n.confState, nil)
	if err != nil {
		if !errors.Is(err, raft.ErrSnapOutOfDate) {
			n.log.Warn("Raft: no snapshot", "index", at, "err", err)
		}
		return
	}
	if err := n.wal.saveSnapshot(snap); err != nil {
		n.fail(fmt.Errorf("the snapshot record: %w", err))
		return
	}
	if err := n.mem.Compact(at); err != nil && !errors.Is(err, raft.ErrCompacted) {
		n.log.Warn("Raft: no compaction", "index", at, "err", err)
		return
	}
	n.lastCompact = at
	n.needRewrite.Store(true)
}

// isLeader tells whether this node leads the cluster now.
func (n *node) isLeader() bool {
	return raft.StateType(n.state.Load()) == raft.StateLeader && n.lead.Load() == n.cfg.id
}

// leader is the id of the leader, 0 if there is none known.
func (n *node) leader() uint64 { return n.lead.Load() }

// propose gives the data to the log. It is dropped when this node does not lead.
func (n *node) propose(ctx context.Context, data []byte) error {
	select {
	case <-n.stop:
		return errNodeStopped
	default:
	}
	return n.n.Propose(ctx, data)
}

// step hands a message from a member to the library.
func (n *node) step(ctx context.Context, m raftpb.Message) error {
	select {
	case <-n.stop:
		return errNodeStopped
	default:
	}
	return n.n.Step(ctx, m)
}

func (n *node) reportUnreachable(id uint64) { n.n.ReportUnreachable(id) }
func (n *node) reportSnapshot(id uint64, ok bool) {
	st := raft.SnapshotFinish
	if !ok {
		st = raft.SnapshotFailure
	}
	n.n.ReportSnapshot(id, st)
}

// transport sends the messages of the node, one queue and one goroutine for each member: the wire can block, and the node must not.
type transport struct {
	n     reporter
	snd   sender
	log   log.Logger
	mu    sync.Mutex
	peers map[uint64]chan raftpb.Message
	done  chan struct{}
	wg    sync.WaitGroup
}

// reporter is what the transport tells the library about a send: the node.
type reporter interface {
	reportUnreachable(id uint64)
	reportSnapshot(id uint64, ok bool)
}

func newTransport(n reporter, snd sender, l log.Logger) *transport {
	return &transport{n: n, snd: snd, log: l, peers: map[uint64]chan raftpb.Message{}, done: make(chan struct{})}
}

func (t *transport) close() {
	t.mu.Lock()
	select {
	case <-t.done:
	default:
		close(t.done)
	}
	t.mu.Unlock()
	t.wg.Wait()
}

func (t *transport) sendAll(msgs []raftpb.Message) {
	for _, m := range msgs {
		t.enqueue(m)
	}
}

func (t *transport) enqueue(m raftpb.Message) {
	t.mu.Lock()
	select {
	case <-t.done:
		t.mu.Unlock()
		return
	default:
	}
	q, ok := t.peers[m.To]
	if !ok {
		q = make(chan raftpb.Message, peerQueue)
		t.peers[m.To] = q
		t.wg.Add(1)
		go t.loop(m.To, q)
	}
	t.mu.Unlock()
	select {
	case q <- m:
	default:
		// the member cannot keep up: the message is lost, which the protocol allows
		t.report(m, false)
	}
}

func (t *transport) loop(to uint64, q chan raftpb.Message) {
	defer t.wg.Done()
	for {
		select {
		case <-t.done:
			return
		case m := <-q:
			data, err := m.Marshal()
			if err == nil {
				err = t.snd.send(to, data)
			}
			if err != nil {
				t.log.Trace("Raft: message not sent", "to", to, "type", m.Type, "err", err)
			}
			t.report(m, err == nil)
		}
	}
}

// report tells the library how a send went: a snapshot must always be reported, or the leader never goes on with the follower.
func (t *transport) report(m raftpb.Message, ok bool) {
	select {
	case <-t.done:
		return
	default:
	}
	if m.Type == raftpb.MsgSnap {
		t.n.reportSnapshot(m.To, ok)
	}
	if !ok {
		t.n.reportUnreachable(m.To)
	}
}
