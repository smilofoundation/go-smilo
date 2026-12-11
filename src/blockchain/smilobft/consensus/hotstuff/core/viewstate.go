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
	"math/big"
	"sort"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
)

func rlpEncode(v interface{}) ([]byte, error) { return rlp.EncodeToBytes(v) }

// viewState is the state of one view of one height: the proposal this validator voted for in it.
type viewState struct {
	round    *big.Int
	sequence *big.Int
	proposal istanbul.Proposal
	// pendingRequest is the block which the miner built for this height. It lives through the views of the height.
	pendingRequest *istanbul.Request

	mu *sync.RWMutex
}

func newViewState(view *istanbul.View, pendingRequest *istanbul.Request) *viewState {
	return &viewState{
		round:          new(big.Int).Set(view.Round),
		sequence:       new(big.Int).Set(view.Sequence),
		pendingRequest: pendingRequest,
		mu:             new(sync.RWMutex),
	}
}

func (s *viewState) setProposal(p istanbul.Proposal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.proposal = p
}

func (s *viewState) Proposal() istanbul.Proposal {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.proposal
}

// Round is the view (the name of the field of istanbul.View, which the messages use).
func (s *viewState) Round() *big.Int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.round
}

func (s *viewState) Sequence() *big.Int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.sequence
}

// maxPerSender is how many messages of one height are kept for a validator in a senderViews: the highest views. An honest
// validator has one for each view it entered, and only the last ones matter; a Byzantine one cannot fill the memory of the
// others, whatever views it names.
const maxPerSender = 8

// senderViews holds messages of one height by view and sender (NEW-VIEW and TIMEOUT).
type senderViews struct {
	byView map[uint64]map[common.Address]interface{}
}

func newSenderViews() *senderViews {
	return &senderViews{byView: make(map[uint64]map[common.Address]interface{})}
}

// add keeps the first message of a sender for a view.
func (s *senderViews) add(view uint64, sender common.Address, e interface{}) {
	m := s.byView[view]
	if m == nil {
		m = make(map[common.Address]interface{})
		s.byView[view] = m
	}
	if _, ok := m[sender]; ok {
		return
	}
	m[sender] = e
	views := make([]uint64, 0, maxPerSender+1)
	for v, set := range s.byView {
		if _, ok := set[sender]; ok {
			views = append(views, v)
		}
	}
	if len(views) > maxPerSender {
		sort.Slice(views, func(i, j int) bool { return views[i] < views[j] })
		for _, v := range views[:len(views)-maxPerSender] {
			delete(s.byView[v], sender)
			if len(s.byView[v]) == 0 {
				delete(s.byView, v)
			}
		}
	}
}

func (s *senderViews) count(view uint64) int { return len(s.byView[view]) }

// higherSenders is the number of distinct validators with a message for a view above the given one.
func (s *senderViews) higherSenders(view uint64) int {
	senders := make(map[common.Address]struct{})
	for v, m := range s.byView {
		if v > view {
			for a := range m {
				senders[a] = struct{}{}
			}
		}
	}
	return len(senders)
}

// minHigherView is the smallest view above the given one which has a message, or the given view when there is none.
func (s *senderViews) minHigherView(view uint64) uint64 {
	min, found := view, false
	for v, m := range s.byView {
		if v > view && len(m) > 0 && (!found || v < min) {
			min, found = v, true
		}
	}
	return min
}

// maxViewWithQuorum is the highest view which has at least q messages, and whether there is one.
func (s *senderViews) maxViewWithQuorum(q int) (uint64, bool) {
	var max uint64
	found := false
	for v, m := range s.byView {
		if len(m) >= q && (!found || v > max) {
			max, found = v, true
		}
	}
	return max, found
}

// entries lists the messages of a view ordered by sender.
func (s *senderViews) entries(view uint64) []interface{} {
	m := s.byView[view]
	addrs := make([]common.Address, 0, len(m))
	for a := range m {
		addrs = append(addrs, a)
	}
	sort.Slice(addrs, func(i, j int) bool { return bytes.Compare(addrs[i][:], addrs[j][:]) < 0 })
	out := make([]interface{}, len(addrs))
	for i, a := range addrs {
		out[i] = m[a]
	}
	return out
}

// dropBelow forgets the views under the given one.
func (s *senderViews) dropBelow(view uint64) {
	for v := range s.byView {
		if v < view {
			delete(s.byView, v)
		}
	}
}
