package jvals

// Leader reputation (docs/jolteon.md): the leaders of the rounds follow a schedule in which each validator has as many places as its
// weight, spread (smooth weighted round robin: no validator has its places together, though not with an exactly even gap for any
// weights), and the weight depends on whether the validator authored a
// block in a recent window of the chain. A validator which authors nothing for a window (it is down) has the small weight and leads
// rarely; one which comes back leads now and then, authors a block and weighs more at the next checkpoint. With equal weights the schedule
// is the plain rotation. It is not a random draw: a draw would put the rounds of a validator which is down in clusters, and the timer of
// a round doubles for each round in a row without a certificate. The leader is a function of the headers of the chain and of the round
// alone, so every node which has the headers computes the same one.
//
// The window is read at an anchor, the ancestor of the block at the last multiple of the interval, and not at the block itself: nodes
// which hold a QC one block apart read the same window except around a multiple.

import (
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	lru "github.com/hashicorp/golang-lru"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// Reputation is the configuration of the leader reputation. The zero value is not enabled (the leader is the rotation).
type Reputation struct {
	Window         uint64 // the blocks which are read, ending at the anchor
	ActiveWeight   uint64 // 0: the default
	InactiveWeight uint64 // 0: the default
}

// ReputationOf is the reputation of a genesis config: nil when the chain has none.
func ReputationOf(c *params.LeaderReputation) *Reputation {
	if c == nil || c.Window == 0 {
		return nil
	}
	return &Reputation{Window: c.Window, ActiveWeight: c.ActiveWeight, InactiveWeight: c.InactiveWeight}
}

// Enabled says whether the chain has a leader reputation.
func (r *Reputation) Enabled() bool { return r != nil && r.Window != 0 }

func (r *Reputation) active() uint64 {
	if r.ActiveWeight == 0 {
		return params.DefaultActiveWeight
	}
	return r.ActiveWeight
}

func (r *Reputation) inactive() uint64 {
	if r.InactiveWeight == 0 {
		return params.DefaultInactiveWeight
	}
	return r.InactiveWeight
}

// Interval is the distance of the anchors: a quarter of the window, at least one block.
func (r *Reputation) Interval() uint64 {
	if i := r.Window / 4; i > 0 {
		return i
	}
	return 1
}

// AnchorNumber is the number of the anchor of the children of the block with this number.
func (r *Reputation) AnchorNumber(parent uint64) uint64 {
	i := r.Interval()
	return parent / i * i
}

// Weights is the weight of each validator of a list, and the schedule of the leaders which they make.
type Weights struct {
	Weights  []uint64 // in the order of the list
	Total    uint64
	Schedule []uint16 // Total places, each the index of a validator in the list
}

// NewWeights gives the weights of the list: active for the validators which are in authors, inactive for the others, and the schedule.
func (r *Reputation) NewWeights(list []common.Address, authors map[common.Address]struct{}) *Weights {
	w := &Weights{Weights: make([]uint64, len(list))}
	for i, v := range list {
		if _, ok := authors[v]; ok {
			w.Weights[i] = r.active()
		} else {
			w.Weights[i] = r.inactive()
		}
		w.Total += w.Weights[i]
	}
	w.Schedule = schedule(w.Weights, w.Total)
	return w
}

// schedule is the smooth weighted round robin of the weights over one cycle of total places: at each place every validator gains its
// weight, the one with the most is the leader of the place and loses the total (ties go to the lowest index). A validator of weight w has
// w places in the cycle, spread over it (the gaps are not exactly even for any weights; a validator whose weight is 1 among others which
// are equal has one place and so never leads two rounds in a row), and with equal weights the schedule is 0, 1, 2, ... n-1 over and
// over (the rotation).
func schedule(weights []uint64, total uint64) []uint16 {
	if len(weights) == 0 || total == 0 || len(weights) > 1<<16 {
		return nil
	}
	out := make([]uint16, total)
	cur := make([]int64, len(weights))
	for k := range out {
		best := 0
		for i, wt := range weights {
			cur[i] += int64(wt)
			if cur[i] > cur[best] {
				best = i
			}
		}
		cur[best] -= int64(total)
		out[k] = uint16(best)
	}
	return out
}

// Pick is the index in the list of the leader of a slot (the round; for chained HotStuff, which leads two rounds in a row, the round
// divided by two): the place of the slot in the cycle of the schedule.
func (w *Weights) Pick(slot uint64) int {
	if len(w.Schedule) == 0 {
		return -1
	}
	return int(w.Schedule[slot%uint64(len(w.Schedule))])
}

// HeaderOf reads a header by hash and number: the chain, or the chain and a batch of headers which are not in the chain yet.
type HeaderOf func(hash common.Hash, number uint64) *types.Header

// Authors are the distinct authors (coinbase) of the Window blocks which end at the block with this header, going back by the parent
// hashes, fewer if the genesis comes first (the genesis block has no author in this sense and is not counted). ok is false when a header
// is not available: the caller does not have what it needs to decide (the weights are not known, which is no verdict on a block).
func (r *Reputation) Authors(anchor *types.Header, get HeaderOf) (authors map[common.Address]struct{}, ok bool) {
	authors = map[common.Address]struct{}{}
	h := anchor
	for i := uint64(0); i < r.Window && h != nil && h.Number.Sign() > 0; i++ {
		authors[h.Coinbase] = struct{}{}
		if h.Number.Uint64() == 1 {
			break
		}
		next := get(h.ParentHash, h.Number.Uint64()-1)
		if next == nil {
			return nil, false
		}
		h = next
	}
	return authors, true
}

// AnchorOf walks back from the header of the block to the ancestor with the anchor number. ok is false when a header is not available.
func (r *Reputation) AnchorOf(parent *types.Header, get HeaderOf) (*types.Header, bool) {
	want := r.AnchorNumber(parent.Number.Uint64())
	h := parent
	for h.Number.Uint64() > want {
		next := get(h.ParentHash, h.Number.Uint64()-1)
		if next == nil {
			return nil, false
		}
		h = next
	}
	return h, true
}

// Of is the weights of the list for the children of the block with this header, and false when a header is missing.
func (r *Reputation) Of(parent *types.Header, list []common.Address, get HeaderOf) (*Weights, bool) {
	anchor, ok := r.AnchorOf(parent, get)
	if !ok {
		return nil, false
	}
	authors, ok := r.Authors(anchor, get)
	if !ok {
		return nil, false
	}
	return r.NewWeights(list, authors), true
}

// RepReader gives the weights from a chain, with what it found kept: the anchor of a parent (one lookup from the anchor of the parent's
// own parent), the authors of the window of an anchor, the weights of a list at an anchor. All of them are functions of the chain by
// hash, so a reorganisation needs no flush.
type RepReader struct {
	rep     Reputation
	anchors *lru.Cache // hash of a block -> the header of the anchor of its children
	authors *lru.Cache // hash of an anchor -> the authors of its window
	weights *lru.Cache // anchor hash + list id -> *Weights
	mu      sync.Mutex // one walk at a time: a cold walk is read once, not by every goroutine
}

// NewRepReader makes the reader of a chain.
func NewRepReader(rep Reputation) *RepReader {
	a, _ := lru.New(1024)
	b, _ := lru.New(256)
	c, _ := lru.New(256)
	return &RepReader{rep: rep, anchors: a, authors: b, weights: c}
}

// Rep is the configuration.
func (x *RepReader) Rep() Reputation { return x.rep }

// WeightsAfter is the weights of the validators of the list (its id says which list it is) for the children of the block with this
// header, false when a header of the chain which the weights need is not available.
func (x *RepReader) WeightsAfter(parent *types.Header, listID common.Hash, list []common.Address, get HeaderOf) (*Weights, bool) {
	x.mu.Lock()
	defer x.mu.Unlock()
	anchor, ok := x.anchorOf(parent, get)
	if !ok {
		return nil, false
	}
	key := common.Hash(crypto.Keccak256Hash(anchor.Hash().Bytes(), listID.Bytes()))
	if v, ok := x.weights.Get(key); ok {
		return v.(*Weights), true
	}
	var authors map[common.Address]struct{}
	if v, ok := x.authors.Get(anchor.Hash()); ok {
		authors = v.(map[common.Address]struct{})
	} else if authors, ok = x.rep.Authors(anchor, get); !ok {
		return nil, false
	} else {
		x.authors.Add(anchor.Hash(), authors)
	}
	w := x.rep.NewWeights(list, authors)
	x.weights.Add(key, w)
	return w, true
}

// anchorOf is the anchor of the children of the block: the block itself on a multiple of the interval, else the anchor of its parent.
func (x *RepReader) anchorOf(parent *types.Header, get HeaderOf) (*types.Header, bool) {
	i := x.rep.Interval()
	h := parent
	for h.Number.Uint64()%i != 0 {
		if v, ok := x.anchors.Get(h.ParentHash); ok {
			a := v.(*types.Header)
			x.anchors.Add(parent.Hash(), a)
			return a, true
		}
		next := get(h.ParentHash, h.Number.Uint64()-1)
		if next == nil {
			return nil, false
		}
		h = next
	}
	x.anchors.Add(parent.Hash(), h)
	return h, true
}

// Leader is the leader of the slot among the list, for the children of the block with this header.
func (x *RepReader) Leader(parent *types.Header, listID common.Hash, list []common.Address, slot uint64, get HeaderOf) (common.Address, bool) {
	w, ok := x.WeightsAfter(parent, listID, list, get)
	if !ok {
		return common.Address{}, false
	}
	i := w.Pick(slot)
	if i < 0 {
		return common.Address{}, false
	}
	return list[i], true
}
