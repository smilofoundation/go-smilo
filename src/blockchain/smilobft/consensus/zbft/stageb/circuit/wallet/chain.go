package wallet

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"

	circuit "go-smilo-stageb-circuit"
)

// Record is what the settlement kept of a key when it made the leaf of its verdict list (zbft_getVerdictRecords).
type Record struct {
	KeyHash string `json:"keyHash"`
	Reward  string `json:"reward"` // decimal
	Rate    uint64 `json:"rate"`
}

// Chain is the public data of a stage B chain at a block which a proof needs: the numbers of zbft_getStageB, every leaf of the note tree
// and the records of the closed verdict lists. A wallet reads all of it, so the node which answers does not learn which note or which
// term it is about.
type Chain struct {
	Domain      string     `json:"domain"`
	SeatSize    string     `json:"seatSize"`
	SeatFloor   string     `json:"seatFloor"`
	RelayFee    string     `json:"relayFee"`
	Term        uint64     `json:"term"`    // the term of the next block: the birth term of a deposit and the term of a bond
	RegTerm     uint64     `json:"regTerm"` // the term a registration is for now
	JudgedCount uint64     `json:"judgedCount"`
	VerdictAcc  string     `json:"verdictAcc"`
	Notes       []string   `json:"notes"`            // every leaf of the note tree in order: the genesis notes, then the leaves of the logs
	Lists       [][]Record `json:"lists"`            // the records of the lists of the terms 0 to JudgedCount-1
	Sealed      bool       `json:"sealed,omitempty"` // the node knows the root of these notes as one a proof may name
}

type chainView struct {
	domain          fr.Element
	seatSize, floor *big.Int
	fee             *big.Int
	tree            *Tree
	lists           []*Tree
	acc             *Tree
}

// view parses the chain, rebuilds the trees and checks that what the node said is what the data give: the accumulator root which the
// lists make is the one the chain reports, so a straddle of two blocks or a page which is missing shows here and not as a bad proof.
func (c *Chain) view() (*chainView, error) {
	v := &chainView{}
	var err error
	if v.domain, err = ParseElem(c.Domain); err != nil {
		return nil, fmt.Errorf("domain: %w", err)
	}
	if v.seatSize, err = parseBal(c.SeatSize); err != nil {
		return nil, err
	}
	if v.floor, err = parseBal(c.SeatFloor); err != nil {
		return nil, err
	}
	if v.fee, err = parseBal(c.RelayFee); err != nil {
		return nil, err
	}
	if v.fee.BitLen() > 64 {
		return nil, errors.New("wallet: the fee is below 2^64")
	}
	v.tree = NewTree(NoteDepth)
	for i, s := range c.Notes {
		e, err := ParseElem(s)
		if err != nil {
			return nil, fmt.Errorf("note %d: %w", i, err)
		}
		if err := v.tree.Append(e); err != nil {
			return nil, err
		}
	}
	if uint64(len(c.Lists)) != c.JudgedCount {
		return nil, fmt.Errorf("wallet: %d lists for %d judged terms", len(c.Lists), c.JudgedCount)
	}
	v.acc = NewTree(AccDepth)
	for t, list := range c.Lists {
		lt := NewTree(VerdictDepth)
		for i, r := range list {
			leaf, err := r.leaf()
			if err != nil {
				return nil, fmt.Errorf("term %d record %d: %w", t, i, err)
			}
			if err := lt.Append(leaf); err != nil {
				return nil, err
			}
		}
		v.lists = append(v.lists, lt)
		if err := v.acc.Append(lt.Root()); err != nil {
			return nil, err
		}
	}
	want, err := ParseElem(c.VerdictAcc)
	if err != nil {
		return nil, fmt.Errorf("verdictAcc: %w", err)
	}
	if got := v.acc.Root(); !got.Equal(&want) {
		return nil, fmt.Errorf("wallet: the lists make the accumulator %s, the chain says %s (read at two blocks, or a page is missing)", Hex(got), c.VerdictAcc)
	}
	return v, nil
}

func (r *Record) leaf() (fr.Element, error) {
	kh, err := ParseElem(r.KeyHash)
	if err != nil {
		return kh, err
	}
	reward, err := parseBal(r.Reward)
	if err != nil {
		return kh, err
	}
	if r.Rate > 10000 {
		return kh, fmt.Errorf("wallet: a rate is at most 10000 basis points, not %d", r.Rate)
	}
	return circuit.Hash(elemOf(circuit.DomVerdict), kh, elemOfBig(reward), elemOf(r.Rate)), nil
}

// slotData is the witness of a key slot of a seat note: filled for a judged slot, zero for an empty or an unjudged one.
type slotData struct {
	judged  bool
	root    fr.Element
	reward  *big.Int
	rate    uint64
	accPath [AccDepth]*big.Int
	vrPath  [VerdictDepth]*big.Int
	vrIdx   [VerdictDepth]uint64
}

// slot finds the verdict of the key kh of the term t: judged when the key is not empty and its term is below the judged count.
func (v *chainView) slot(c *Chain, kh fr.Element, t uint64) (*slotData, error) {
	d := &slotData{reward: new(big.Int)}
	for i := range d.accPath {
		d.accPath[i] = new(big.Int)
	}
	for i := range d.vrPath {
		d.vrPath[i] = new(big.Int)
	}
	if kh.IsZero() || t >= c.JudgedCount {
		return d, nil
	}
	list := c.Lists[t]
	found := -1
	for i := range list {
		rk, err := ParseElem(list[i].KeyHash)
		if err != nil {
			return nil, err
		}
		if rk.Equal(&kh) {
			if found >= 0 {
				return nil, fmt.Errorf("wallet: the key %s is twice in the list of the term %d", Hex(kh), t)
			}
			found = i
		}
	}
	if found < 0 {
		return nil, fmt.Errorf("wallet: the term %d is judged and its list has no record for the key %s", t, Hex(kh))
	}
	reward, err := parseBal(list[found].Reward)
	if err != nil {
		return nil, err
	}
	d.judged, d.root, d.reward, d.rate = true, v.lists[t].Root(), reward, list[found].Rate
	sib, _, err := v.acc.PathAt(t, v.acc.Count())
	if err != nil {
		return nil, err
	}
	for i := range sib {
		d.accPath[i] = bigOf(sib[i])
	}
	vsib, vbits, err := v.lists[t].PathAt(uint64(found), v.lists[t].Count())
	if err != nil {
		return nil, err
	}
	for i := range vsib {
		d.vrPath[i], d.vrIdx[i] = bigOf(vsib[i]), vbits[i]
	}
	return d, nil
}

// applyVerdicts is what the circuit does to the balance of a seat note: the judged slots in order, each paying its reward and its penalty
// (the rate of the balance at that point, rounded down). It returns the balance and, for each slot, whether its key is unjudged.
func applyVerdicts(bal *big.Int, kh [2]fr.Element, t [2]uint64, slots [2]*slotData) (out *big.Int, unjudged [2]bool, err error) {
	cur := new(big.Int).Set(bal)
	for i := 0; i < 2; i++ {
		if kh[i].IsZero() {
			continue
		}
		if !slots[i].judged {
			unjudged[i] = true
			continue
		}
		q := new(big.Int).Mul(cur, new(big.Int).SetUint64(slots[i].rate))
		q.Div(q, big.NewInt(10000))
		cur.Add(cur, slots[i].reward).Sub(cur, q)
	}
	if !kh[0].IsZero() && !kh[1].IsZero() && t[0]+1 > t[1] {
		return nil, unjudged, errors.New("wallet: the terms of the two keys of the note are not in order")
	}
	return cur, unjudged, nil
}

// Check rebuilds the trees from the data and returns the root of the accumulator which the lists make (a maker of the data puts it in
// VerdictAcc; a reader of the chain compares it, as view does).
func (c *Chain) Check() (fr.Element, error) {
	acc := NewTree(AccDepth)
	for t, list := range c.Lists {
		lt := NewTree(VerdictDepth)
		for i, r := range list {
			leaf, err := r.leaf()
			if err != nil {
				return fr.Element{}, fmt.Errorf("term %d record %d: %w", t, i, err)
			}
			if err := lt.Append(leaf); err != nil {
				return fr.Element{}, err
			}
		}
		if err := acc.Append(lt.Root()); err != nil {
			return fr.Element{}, err
		}
	}
	return acc.Root(), nil
}

// NoteRoot is the root of the tree of the notes of the data.
func (c *Chain) NoteRoot() (fr.Element, error) {
	t := NewTree(NoteDepth)
	for i, s := range c.Notes {
		e, err := ParseElem(s)
		if err != nil {
			return fr.Element{}, fmt.Errorf("note %d: %w", i, err)
		}
		if err := t.Append(e); err != nil {
			return fr.Element{}, err
		}
	}
	return t.Root(), nil
}
