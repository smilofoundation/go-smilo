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
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"sync"

	"go.etcd.io/raft/v3"
	"go.etcd.io/raft/v3/raftpb"
)

// The write-ahead log of the Raft node: what the library asks the application to keep before a message leaves (the
// hard state and the entries, and a snapshot when it comes). The state machine is the chain, so the snapshots have no
// data: a snapshot is the index, the term and the configuration which the log was cut at.
//
// The file is a sequence of records: crc32c (4 bytes, of the type and the payload), the length of the payload (4
// bytes), the type (1 byte), the payload. A record which is cut at the end of the file (a crash in the middle of a
// write) is dropped and the file is cut there; a record with a wrong checksum with more data behind it is corruption,
// and the log is refused.
const (
	recHardState = 1 // raftpb.HardState
	recEntries   = 2 // the entries from the first index on: they replace the ones from that index
	recSnapshot  = 3 // raftpb.Snapshot (no data)

	recHeader     = 9
	maxRecordSize = 1 << 30
	walFileName   = "raft.wal"

	// rewriteAfterBytes is how many bytes the file grows before the compaction of the log is also made on disk.
	rewriteAfterBytes = 64 << 20
)

// rewriteAfter is rewriteAfterBytes, a variable for the tests.
var rewriteAfter int64 = rewriteAfterBytes

var (
	castagnoli = crc32.MakeTable(crc32.Castagnoli)

	// errCorruptWAL is returned for a record with a wrong checksum which is not the last one.
	errCorruptWAL = errors.New("raft: the write-ahead log is corrupt")
)

// wal is the log on disk. An empty dir keeps nothing on disk (for a node without a data directory, and the tests).
type wal struct {
	mu      sync.Mutex
	dir     string
	f       *os.File
	written int64 // bytes appended since the file was written
}

// walState is what a log holds when it is opened.
type walState struct {
	hard     raftpb.HardState
	snapshot raftpb.Snapshot
	entries  []raftpb.Entry // after the snapshot, in order
	fresh    bool           // there was no file: a new node
}

// openWAL reads the log of the directory (created if there is none) and leaves it open for appending.
func openWAL(dir string) (*wal, *walState, error) {
	w := &wal{dir: dir}
	st := &walState{fresh: true}
	if dir == "" {
		return w, st, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	path := filepath.Join(dir, walFileName)
	data, err := os.ReadFile(path)
	switch {
	case err == nil:
		st.fresh = len(data) == 0 // an empty file is a crash before the first write
	case errors.Is(err, os.ErrNotExist):
		data = nil
	default:
		return nil, nil, err
	}
	good, err := replay(data, st)
	if err != nil {
		return nil, nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, nil, err
	}
	if int64(good) != int64(len(data)) {
		// a torn record at the end: cut it, so that the next record follows the last good one
		if err := f.Truncate(int64(good)); err != nil {
			f.Close()
			return nil, nil, err
		}
	}
	if _, err := f.Seek(int64(good), io.SeekStart); err != nil {
		f.Close()
		return nil, nil, err
	}
	w.f = f
	if st.fresh {
		if err := syncDir(dir); err != nil {
			f.Close()
			return nil, nil, err
		}
	}
	return w, st, nil
}

// replay reads the records and returns the length of the good ones.
func replay(data []byte, st *walState) (int, error) {
	pos := 0
	for pos < len(data) {
		if len(data)-pos < recHeader {
			return pos, nil // torn header
		}
		sum := binary.BigEndian.Uint32(data[pos:])
		size := int(binary.BigEndian.Uint32(data[pos+4:]))
		if size > maxRecordSize || pos+recHeader+size > len(data) {
			return pos, nil // torn payload (or a length which is not one)
		}
		body := data[pos+8 : pos+recHeader+size]
		if crc32.Checksum(body, castagnoli) != sum {
			if pos+recHeader+size == len(data) {
				return pos, nil // the last record, torn inside
			}
			return 0, fmt.Errorf("%w: wrong checksum at byte %d", errCorruptWAL, pos)
		}
		if err := st.apply(body[0], body[1:]); err != nil {
			return 0, fmt.Errorf("%w: %v", errCorruptWAL, err)
		}
		pos += recHeader + size
	}
	return pos, nil
}

// apply adds one record to the state.
func (st *walState) apply(kind byte, payload []byte) error {
	switch kind {
	case recHardState:
		var hs raftpb.HardState
		if err := hs.Unmarshal(payload); err != nil {
			return err
		}
		st.hard = hs
	case recSnapshot:
		var snap raftpb.Snapshot
		if err := snap.Unmarshal(payload); err != nil {
			return err
		}
		st.snapshot = snap
		// the entries up to the snapshot are not needed any more
		i := 0
		for i < len(st.entries) && st.entries[i].Index <= snap.Metadata.Index {
			i++
		}
		st.entries = st.entries[i:]
	case recEntries:
		ents, err := decodeEntries(payload)
		if err != nil {
			return err
		}
		if len(ents) == 0 {
			return nil
		}
		first := ents[0].Index
		keep := 0
		for keep < len(st.entries) && st.entries[keep].Index < first {
			keep++
		}
		st.entries = append(st.entries[:keep:keep], ents...)
	default:
		return fmt.Errorf("unknown record type %d", kind)
	}
	return nil
}

func encodeEntries(ents []raftpb.Entry) ([]byte, error) {
	out := binary.AppendUvarint(nil, uint64(len(ents)))
	for i := range ents {
		b, err := ents[i].Marshal()
		if err != nil {
			return nil, err
		}
		out = binary.AppendUvarint(out, uint64(len(b)))
		out = append(out, b...)
	}
	return out, nil
}

func decodeEntries(p []byte) ([]raftpb.Entry, error) {
	n, k := binary.Uvarint(p)
	if k <= 0 || n > uint64(len(p)) {
		return nil, errors.New("bad entry count")
	}
	p = p[k:]
	ents := make([]raftpb.Entry, 0, n)
	for i := uint64(0); i < n; i++ {
		size, k := binary.Uvarint(p)
		if k <= 0 || size > uint64(len(p)-k) {
			return nil, errors.New("bad entry length")
		}
		var e raftpb.Entry
		if err := e.Unmarshal(p[k : k+int(size)]); err != nil {
			return nil, err
		}
		ents = append(ents, e)
		p = p[k+int(size):]
	}
	if len(p) != 0 {
		return nil, errors.New("bytes after the last entry")
	}
	return ents, nil
}

func record(kind byte, payload []byte) []byte {
	rec := make([]byte, recHeader+len(payload))
	binary.BigEndian.PutUint32(rec[4:], uint32(len(payload)))
	rec[8] = kind
	copy(rec[recHeader:], payload)
	binary.BigEndian.PutUint32(rec, crc32.Checksum(rec[8:], castagnoli))
	return rec
}

// save appends what a Ready holds, in the order the library needs it on disk: the entries, then the hard state, then
// the snapshot. With sync the data is on disk when it returns.
func (w *wal) save(hs raftpb.HardState, ents []raftpb.Entry, snap raftpb.Snapshot, sync bool) error {
	var buf []byte
	if len(ents) > 0 {
		p, err := encodeEntries(ents)
		if err != nil {
			return err
		}
		buf = append(buf, record(recEntries, p)...)
	}
	if !raft.IsEmptyHardState(hs) {
		p, err := hs.Marshal()
		if err != nil {
			return err
		}
		buf = append(buf, record(recHardState, p)...)
	}
	if !raft.IsEmptySnap(snap) {
		p, err := snap.Marshal()
		if err != nil {
			return err
		}
		buf = append(buf, record(recSnapshot, p)...)
	}
	return w.append(buf, sync)
}

func (w *wal) append(buf []byte, sync bool) error {
	if len(buf) == 0 || w.dir == "" {
		return nil
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return os.ErrClosed
	}
	if _, err := w.f.Write(buf); err != nil {
		return err
	}
	w.written += int64(len(buf))
	if sync {
		return w.f.Sync()
	}
	return nil
}

// saveSnapshot records that the log was cut at the snapshot.
func (w *wal) saveSnapshot(snap raftpb.Snapshot) error {
	p, err := snap.Marshal()
	if err != nil {
		return err
	}
	return w.append(record(recSnapshot, p), true)
}

// shouldRewrite is true when the file has grown by enough since it was written for the compaction to be worth it.
func (w *wal) shouldRewrite() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.dir != "" && w.written > rewriteAfter
}

// rewrite replaces the file by one which holds only the state given: written to a new file, synced, renamed over
// the old one, and the directory synced; the log is then appended to the new file.
func (w *wal) rewrite(hs raftpb.HardState, snap raftpb.Snapshot, ents []raftpb.Entry) error {
	if w.dir == "" {
		return nil
	}
	var buf []byte
	if !raft.IsEmptySnap(snap) {
		p, err := snap.Marshal()
		if err != nil {
			return err
		}
		buf = append(buf, record(recSnapshot, p)...)
	}
	if len(ents) > 0 {
		p, err := encodeEntries(ents)
		if err != nil {
			return err
		}
		buf = append(buf, record(recEntries, p)...)
	}
	if !raft.IsEmptyHardState(hs) {
		p, err := hs.Marshal()
		if err != nil {
			return err
		}
		buf = append(buf, record(recHardState, p)...)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	path := filepath.Join(w.dir, walFileName)
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(buf); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		f.Close()
		return err
	}
	if err := syncDir(w.dir); err != nil {
		f.Close()
		return err
	}
	// appends go to the new file from here on
	if w.f != nil {
		w.f.Close()
	}
	w.f = f
	w.written = 0
	return nil
}

func (w *wal) close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.f == nil {
		return nil
	}
	err := w.f.Close()
	w.f = nil
	return err
}

// syncDir makes a rename or a new file in the directory durable.
func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
