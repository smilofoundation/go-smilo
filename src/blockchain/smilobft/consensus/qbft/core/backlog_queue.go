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

import "container/heap"

// The messages of the future which a validator sent are kept in a queue of its own, ordered by height, then round, then the
// order of the message codes (rank): the PRE-PREPARE of a round before the messages which need it. The order is of integers:
// a float32 priority (what the queue was) ties at about 17 thousand blocks, and a PREPARE could then come out before the
// PRE-PREPARE of its round and stop the processing of the queue.

// maxBacklogBytes bounds what the queue of one validator holds (the size of the payloads): a PRE-PREPARE has a block.
const maxBacklogBytes = 16 << 20

type backlogItem struct {
	msg   *message
	seq   uint64
	round uint64
	rank  int
	size  int
}

type backlogHeap []*backlogItem

func (h backlogHeap) Len() int { return len(h) }
func (h backlogHeap) Less(i, j int) bool {
	a, b := h[i], h[j]
	if a.seq != b.seq {
		return a.seq < b.seq
	}
	if a.round != b.round {
		return a.round < b.round
	}
	return a.rank < b.rank
}
func (h backlogHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *backlogHeap) Push(x interface{}) { *h = append(*h, x.(*backlogItem)) }
func (h *backlogHeap) Pop() interface{} {
	old := *h
	n := len(old)
	it := old[n-1]
	old[n-1] = nil
	*h = old[:n-1]
	return it
}

type backlogQueue struct {
	items backlogHeap
	bytes int
}

func newBacklogQueue() *backlogQueue { return &backlogQueue{} }

func (q *backlogQueue) Push(it *backlogItem) {
	heap.Push(&q.items, it)
	q.bytes += it.size
}

// Pop takes the first item: the lowest height, round and rank.
func (q *backlogQueue) Pop() *backlogItem {
	it := heap.Pop(&q.items).(*backlogItem)
	q.bytes -= it.size
	return it
}

func (q *backlogQueue) Empty() bool { return len(q.items) == 0 }
func (q *backlogQueue) Size() int   { return len(q.items) }
func (q *backlogQueue) Bytes() int  { return q.bytes }
