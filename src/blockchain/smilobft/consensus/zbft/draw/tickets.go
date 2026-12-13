package draw

import (
	"bytes"
	"container/heap"
	"sort"

	"github.com/ethereum/go-ethereum/crypto"
)

const ticketTag = "zbft/ticket/1"

// ticketOf is the ticket of a key under a seed: its own, which depends on the seed and the key and on nothing else.
func ticketOf(seed Seed, key []byte) [32]byte {
	var out [32]byte
	copy(out[:], crypto.Keccak256([]byte(ticketTag), seed[:], key))
	return out
}

// Select chooses m of the keys by tickets: each key has the ticket keccak(tag, seed, key) and the m keys with the smallest tickets are
// the committee (all of them if m is not below their number). Unlike a draw by position in a list, a key which enters or leaves the
// list changes at most one place of the committee, and nobody learns which keys are drawn before the seed: no re-roll by an exit, no
// choosing a key to land on a place. It returns the positions in `keys` of the chosen keys in the order of their tickets (ties, which
// cannot happen with keccak in practice, by the bytes of the key). The cost is a pass over the keys with a heap of m.
func Select(seed Seed, keys [][]byte, m int) ([]int, error) {
	if m < 0 {
		return nil, ErrSize
	}
	seen := make(map[string]struct{}, len(keys))
	for _, k := range keys {
		if len(k) == 0 {
			return nil, ErrEmptyKey
		}
		if _, dup := seen[string(k)]; dup {
			return nil, ErrDuplicateKey
		}
		seen[string(k)] = struct{}{}
	}
	if m > len(keys) {
		m = len(keys)
	}
	type entry struct {
		ticket [32]byte
		index  int
	}
	less := func(a, b entry) bool {
		if c := bytes.Compare(a.ticket[:], b.ticket[:]); c != 0 {
			return c < 0
		}
		return bytes.Compare(keys[a.index], keys[b.index]) < 0
	}
	// a max-heap of the m smallest so far
	h := &ticketHeap{less: func(a, b interface{}) bool { return less(b.(entry), a.(entry)) }}
	for i, k := range keys {
		e := entry{ticket: ticketOf(seed, k), index: i}
		switch {
		case m == 0:
		case h.Len() < m:
			heap.Push(h, e)
		case less(e, h.items[0].(entry)):
			h.items[0] = e
			heap.Fix(h, 0)
		}
	}
	chosen := make([]entry, 0, h.Len())
	for _, it := range h.items {
		chosen = append(chosen, it.(entry))
	}
	sort.Slice(chosen, func(i, j int) bool { return less(chosen[i], chosen[j]) })
	out := make([]int, len(chosen))
	for i, e := range chosen {
		out[i] = e.index
	}
	return out, nil
}

type ticketHeap struct {
	items []interface{}
	less  func(a, b interface{}) bool
}

func (h *ticketHeap) Len() int           { return len(h.items) }
func (h *ticketHeap) Less(i, j int) bool { return h.less(h.items[i], h.items[j]) }
func (h *ticketHeap) Swap(i, j int)      { h.items[i], h.items[j] = h.items[j], h.items[i] }
func (h *ticketHeap) Push(x interface{}) { h.items = append(h.items, x) }
func (h *ticketHeap) Pop() interface{} {
	n := len(h.items)
	x := h.items[n-1]
	h.items = h.items[:n-1]
	return x
}
