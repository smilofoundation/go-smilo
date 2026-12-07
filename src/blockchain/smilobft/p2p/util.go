// Copyright 2019 The go-ethereum Authors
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

package p2p

import (
	"container/heap"
	"sync"

	"github.com/ethereum/go-ethereum/common/mclock"
)

// expHeap tracks strings and their expiry time.
type expHeap []expItem

// expItem is an entry in addrHistory.
type expItem struct {
	item string
	exp  mclock.AbsTime
}

// nextExpiry returns the next expiry time.
func (h *expHeap) nextExpiry() mclock.AbsTime {
	return (*h)[0].exp
}

// add adds an item and sets its expiry time.
func (h *expHeap) add(item string, exp mclock.AbsTime) {
	heap.Push(h, expItem{item, exp})
}

// contains checks whether an item is present.
func (h expHeap) contains(item string) bool {
	for _, v := range h {
		if v.item == item {
			return true
		}
	}
	return false
}

// expire removes items with expiry time before 'now'.
func (h *expHeap) expire(now mclock.AbsTime, onExp func(string)) {
	for h.Len() > 0 && h.nextExpiry() < now {
		item := heap.Pop(h)
		if onExp != nil {
			onExp(item.(expItem).item)
		}
	}
}

// heap.Interface boilerplate
func (h expHeap) Len() int            { return len(h) }
func (h expHeap) Less(i, j int) bool  { return h[i].exp < h[j].exp }
func (h expHeap) Swap(i, j int)       { h[i], h[j] = h[j], h[i] }
func (h *expHeap) Push(x interface{}) { *h = append(*h, x.(expItem)) }
func (h *expHeap) Pop() interface{} {
	old := *h
	n := len(old)
	x := old[n-1]
	old[n-1] = expItem{}
	*h = old[0 : n-1]
	return x
}

// suspendedPeers are the peers which sent an invalid message: they are refused until a given block (Autonity 0.14.0
// has it with a generic expiry heap, which the language level of go-smilo does not have).
type suspendedPeers struct {
	mu      sync.Mutex
	until   map[string]uint64
	current uint64
}

// add suspends the peer until the block, which is not accepted any more once the chain is past it.
func (s *suspendedPeers) add(id string, block uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.until == nil {
		s.until = make(map[string]uint64)
	}
	s.until[id] = block
}

// contains tells whether the peer is suspended.
func (s *suspendedPeers) contains(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.until[id]
	return ok
}

// expire forgets the peers whose block is behind the head of the chain.
func (s *suspendedPeers) expire() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, block := range s.until {
		if block < s.current {
			delete(s.until, id)
		}
	}
}

func (s *suspendedPeers) setCurrentBlock(num uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.current = num
}

func (s *suspendedPeers) currentBlock() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.current
}

// suspendedForTime are the peers which are refused until a time: a peer whose chain sync failed (Autonity 1.1.1).
type suspendedForTime struct {
	mu    sync.Mutex
	until map[string]mclock.AbsTime
}

// add suspends the peer until the time.
func (s *suspendedForTime) add(id string, until mclock.AbsTime) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.until == nil {
		s.until = make(map[string]mclock.AbsTime)
	}
	s.until[id] = until
}

// contains tells whether the peer is suspended.
func (s *suspendedForTime) contains(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.until[id]
	return ok
}

// expire forgets the peers whose time is over.
func (s *suspendedForTime) expire(now mclock.AbsTime) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, until := range s.until {
		if until < now {
			delete(s.until, id)
		}
	}
}
