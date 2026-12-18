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
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.etcd.io/raft/v3/raftpb"
)

func ents(from, to, term uint64) []raftpb.Entry {
	var out []raftpb.Entry
	for i := from; i <= to; i++ {
		out = append(out, raftpb.Entry{Index: i, Term: term, Data: []byte{byte(i)}})
	}
	return out
}

func snapAt(i, term uint64) raftpb.Snapshot {
	return raftpb.Snapshot{Metadata: raftpb.SnapshotMetadata{Index: i, Term: term, ConfState: raftpb.ConfState{Voters: []uint64{1, 2, 3}}}}
}

func reopen(t *testing.T, dir string) (*wal, *walState) {
	t.Helper()
	w, st, err := openWAL(dir)
	require.NoError(t, err)
	return w, st
}

func TestWALRoundTrip(t *testing.T) {
	dir := t.TempDir()
	w, st := reopen(t, dir)
	require.True(t, st.fresh)
	require.NoError(t, w.save(raftpb.HardState{Term: 2, Vote: 1, Commit: 3}, ents(1, 3, 1), raftpb.Snapshot{}, true))
	require.NoError(t, w.save(raftpb.HardState{}, ents(4, 5, 2), raftpb.Snapshot{}, true))
	require.NoError(t, w.close())

	w, st = reopen(t, dir)
	defer w.close()
	assert.False(t, st.fresh)
	assert.Equal(t, raftpb.HardState{Term: 2, Vote: 1, Commit: 3}, st.hard)
	assert.Equal(t, ents(1, 3, 1), st.entries[:3])
	assert.Equal(t, ents(4, 5, 2), st.entries[3:])
}

// A new entry at an index which the log has replaces the entries from that index on (a follower whose log was overwritten by a leader).
func TestWALOverwrite(t *testing.T) {
	dir := t.TempDir()
	w, _ := reopen(t, dir)
	require.NoError(t, w.save(raftpb.HardState{}, ents(1, 5, 1), raftpb.Snapshot{}, true))
	require.NoError(t, w.save(raftpb.HardState{}, ents(3, 4, 2), raftpb.Snapshot{}, true))
	require.NoError(t, w.close())
	w, st := reopen(t, dir)
	defer w.close()
	require.Len(t, st.entries, 4)
	assert.Equal(t, uint64(2), st.entries[1].Index)
	assert.Equal(t, uint64(2), st.entries[2].Term)
	assert.Equal(t, uint64(4), st.entries[3].Index)
}

func TestWALSnapshotDropsTheEntriesBehindIt(t *testing.T) {
	dir := t.TempDir()
	w, _ := reopen(t, dir)
	require.NoError(t, w.save(raftpb.HardState{}, ents(1, 10, 1), raftpb.Snapshot{}, true))
	require.NoError(t, w.saveSnapshot(snapAt(6, 1)))
	require.NoError(t, w.close())
	w, st := reopen(t, dir)
	defer w.close()
	assert.Equal(t, uint64(6), st.snapshot.Metadata.Index)
	require.Len(t, st.entries, 4)
	assert.Equal(t, uint64(7), st.entries[0].Index)
}

// Whatever the byte a crash cut the file at, the log opens, and holds the records which were complete.
func TestWALTornTail(t *testing.T) {
	dir := t.TempDir()
	w, _ := reopen(t, dir)
	require.NoError(t, w.save(raftpb.HardState{Term: 1}, ents(1, 2, 1), raftpb.Snapshot{}, true))
	size1 := fileSize(t, dir)
	require.NoError(t, w.save(raftpb.HardState{Term: 2}, ents(3, 4, 2), raftpb.Snapshot{}, true))
	size2 := fileSize(t, dir)
	require.NoError(t, w.close())
	full, err := os.ReadFile(filepath.Join(dir, walFileName))
	require.NoError(t, err)

	for cut := 0; cut <= size2; cut++ {
		d := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(d, walFileName), full[:cut], 0o600))
		w, st, err := openWAL(d)
		require.NoError(t, err, "cut at %d", cut)
		good, _ := replay(full[:cut], &walState{})
		assert.Equal(t, good, fileSize(t, d), "the file is cut where the last good record ends, cut at %d", cut)
		switch {
		case cut < size1:
			// not even the first group of records: what is whole of it only
			assert.LessOrEqual(t, len(st.entries), 2, "cut at %d", cut)
		case cut < size2:
			// the second save is two records, the entries and the hard state: the entries may be whole without the state
			assert.Contains(t, []int{2, 4}, len(st.entries), "cut at %d", cut)
			assert.GreaterOrEqual(t, len(st.entries), 2, "cut at %d", cut)
		default:
			assert.Len(t, st.entries, 4, "cut at %d", cut)
		}
		// the file is cut where the last good record ends, and a new record follows it
		next := uint64(len(st.entries) + 1)
		require.NoError(t, w.save(raftpb.HardState{}, ents(next, next, 3), raftpb.Snapshot{}, true))
		require.NoError(t, w.close())
		_, st2, err := openWAL(d)
		require.NoError(t, err, "cut at %d", cut)
		assert.Equal(t, next, st2.entries[len(st2.entries)-1].Index, "cut at %d", cut)
	}
}

func fileSize(t *testing.T, dir string) int {
	t.Helper()
	st, err := os.Stat(filepath.Join(dir, walFileName))
	require.NoError(t, err)
	return int(st.Size())
}

// A wrong checksum inside the file is not a torn tail: the log is refused.
func TestWALCorruptionInTheMiddle(t *testing.T) {
	dir := t.TempDir()
	w, _ := reopen(t, dir)
	require.NoError(t, w.save(raftpb.HardState{Term: 1}, ents(1, 2, 1), raftpb.Snapshot{}, true))
	require.NoError(t, w.save(raftpb.HardState{Term: 2}, ents(3, 4, 2), raftpb.Snapshot{}, true))
	require.NoError(t, w.close())
	path := filepath.Join(dir, walFileName)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	data[recHeader+2] ^= 0xff // inside the payload of the first record
	require.NoError(t, os.WriteFile(path, data, 0o600))
	_, _, err = openWAL(dir)
	assert.True(t, errors.Is(err, errCorruptWAL), "%v", err)

	// the same flip in the last record is a tail which was not finished
	require.NoError(t, os.WriteFile(path, append(data[:0:0], data...), 0o600))
	data[recHeader+2] ^= 0xff
	data[len(data)-2] ^= 0xff
	require.NoError(t, os.WriteFile(path, data, 0o600))
	w, st, err := openWAL(dir)
	require.NoError(t, err)
	defer w.close()
	assert.Len(t, st.entries, 4)
	assert.Equal(t, uint64(1), st.hard.Term, "the last record, the hard state of the second save, is the one which was not finished")
}

func TestWALRewrite(t *testing.T) {
	dir := t.TempDir()
	w, _ := reopen(t, dir)
	require.NoError(t, w.save(raftpb.HardState{Term: 1}, ents(1, 100, 1), raftpb.Snapshot{}, true))
	before := fileSize(t, dir)
	require.NoError(t, w.rewrite(raftpb.HardState{Term: 3, Commit: 100}, snapAt(90, 1), ents(91, 100, 1)))
	assert.Less(t, fileSize(t, dir), before)
	// appends after the rewrite go to the new file
	require.NoError(t, w.save(raftpb.HardState{}, ents(101, 102, 3), raftpb.Snapshot{}, true))
	require.NoError(t, w.close())
	w, st := reopen(t, dir)
	defer w.close()
	assert.Equal(t, uint64(90), st.snapshot.Metadata.Index)
	assert.Equal(t, uint64(3), st.hard.Term)
	require.Len(t, st.entries, 12)
	assert.Equal(t, uint64(91), st.entries[0].Index)
	assert.Equal(t, uint64(102), st.entries[11].Index)
	_, err := os.Stat(filepath.Join(dir, walFileName+".tmp"))
	assert.True(t, os.IsNotExist(err))
}

// An empty directory name keeps the log in memory: every call works and nothing is written.
func TestWALInMemory(t *testing.T) {
	w, st, err := openWAL("")
	require.NoError(t, err)
	assert.True(t, st.fresh)
	assert.NoError(t, w.save(raftpb.HardState{Term: 1}, ents(1, 2, 1), raftpb.Snapshot{}, true))
	assert.NoError(t, w.saveSnapshot(snapAt(1, 1)))
	assert.NoError(t, w.rewrite(raftpb.HardState{}, raftpb.Snapshot{}, nil))
	assert.NoError(t, w.close())
}

func TestWALEmptyFileIsFresh(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, walFileName), nil, 0o600))
	w, st := reopen(t, dir)
	defer w.close()
	assert.True(t, st.fresh)
}

// One flipped bit in the length of a record in the middle must not cut the log there: the checksum covers it.
func TestWALLengthFlipInTheMiddle(t *testing.T) {
	dir := t.TempDir()
	w, _ := reopen(t, dir)
	for i := uint64(1); i <= 3; i++ {
		require.NoError(t, w.save(raftpb.HardState{Term: i}, ents(i, i, i), raftpb.Snapshot{}, true))
	}
	require.NoError(t, w.close())
	path := filepath.Join(dir, walFileName)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	for _, at := range []int{4, 5, 6, 7} { // the bytes of the length of the first record
		flipped := append(data[:0:0], data...)
		flipped[at] ^= 0x80
		require.NoError(t, os.WriteFile(path, flipped, 0o600))
		_, _, err := openWAL(dir)
		assert.True(t, errors.Is(err, errCorruptWAL), "byte %d: %v", at, err)
	}
	// but zeros at the end of the file (it was made longer than what was written) are a tail
	require.NoError(t, os.WriteFile(path, append(data[:len(data):len(data)], make([]byte, 40)...), 0o600))
	w, st, err := openWAL(dir)
	require.NoError(t, err)
	defer w.close()
	assert.Len(t, st.entries, 3)
	assert.Equal(t, len(data), fileSize(t, dir))
}

// An older snapshot after a newer one does not bring the log back, and a log which does not follow its snapshot is refused, not panicked on.
func TestWALSnapshotOrderAndHoles(t *testing.T) {
	dir := t.TempDir()
	w, _ := reopen(t, dir)
	require.NoError(t, w.save(raftpb.HardState{}, ents(1, 10, 1), raftpb.Snapshot{}, true))
	require.NoError(t, w.saveSnapshot(snapAt(8, 1)))
	require.NoError(t, w.saveSnapshot(snapAt(3, 1)))
	require.NoError(t, w.close())
	w, st := reopen(t, dir)
	assert.Equal(t, uint64(8), st.snapshot.Metadata.Index)
	require.Len(t, st.entries, 2)
	require.NoError(t, w.close())

	d := t.TempDir()
	w, _ = reopen(t, d)
	require.NoError(t, w.saveSnapshot(snapAt(100, 1)))
	require.NoError(t, w.save(raftpb.HardState{}, ents(105, 106, 1), raftpb.Snapshot{}, true)) // a hole after the snapshot
	require.NoError(t, w.close())
	_, _, err := openWAL(d)
	assert.True(t, errors.Is(err, errCorruptWAL), "%v", err)
}

// A log which is larger than one record may be: its entries go into several records, and a restart reads them all. (One
// record for the whole log was refused at the next start above maxRecordSize.)
func TestWALLogLargerThanARecord(t *testing.T) {
	defer func(limit, per int) { maxRecordSize, recordEntries = limit, per }(maxRecordSize, recordEntries)
	maxRecordSize, recordEntries = 4096, 1024

	var all []raftpb.Entry
	for i := uint64(1); i <= 20; i++ {
		// some are larger than a record of entries is meant to be, but not than a record may be
		size := 500
		if i%7 == 0 {
			size = 2000
		}
		all = append(all, raftpb.Entry{Index: i, Term: 1, Data: bytes.Repeat([]byte{byte(i)}, size)})
	}
	hs := raftpb.HardState{Term: 1, Vote: 1, Commit: 20}

	dir := t.TempDir()
	w, _ := reopen(t, dir)
	require.NoError(t, w.save(hs, all[:10], raftpb.Snapshot{}, true))
	require.NoError(t, w.close())
	w, st := reopen(t, dir)
	assert.Equal(t, all[:10], st.entries, "appended")

	require.NoError(t, w.rewrite(hs, snapAt(2, 1), all[2:]))
	require.NoError(t, w.close())
	w, st = reopen(t, dir)
	defer w.close()
	assert.Equal(t, all[2:], st.entries, "rewritten")
	assert.Equal(t, hs, st.hard)
	assert.Equal(t, uint64(2), st.snapshot.Metadata.Index)
}
