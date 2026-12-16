package staking

import (
	"encoding/binary"

	"github.com/ethereum/go-ethereum/common"
)

// Participation: which keys of a term were silent. The measure is the activity proof of the header: the block n carries the aggregate
// of the precommits for the block n-delta (hashed, so every node has the same one; the commit seals of the block are NOT in the hash
// and differ from node to node). A key of the committee whose bit is not set in the proof of a block is absent for that block.
//
// The state is small: one word of the block last measured and the count of the epoch (written each block), and one word of three
// counts for each key (written for the keys which are absent, and for every seat at the end of the epoch):
//
//	missed   blocks in which the key was absent, in the epochs already folded
//	seated   blocks which were measured in the epochs in which the key was in the committee, folded
//	pending  blocks in which the key was absent in the epoch in progress
//
// At the end of an epoch the pending misses and the measured blocks of the epoch are added to each seat of the committee, and the
// number of active keys of the term is kept up to date (it is the divisor of the reward, which is the same for each active key).
// Limits, which the docs state: the proposer chooses which precommits it puts in the proof, so it can make a key absent in the blocks
// it proposes; a key is therefore judged by a ratio with a majority (silent iff absent in more than half of the blocks measured while
// it was seated) and only with a minimum sample.

const (
	kPart     = 30 // seal address -> one word: missed, seated, pending (three uint64)
	kMeasure  = 31 // one word: the last block measured, the blocks measured in the epoch in progress
	kEligible = 32 // term -> the number of keys of the term which are active, counted at the end of each epoch
)

// MeasureOn reports whether the chain measures the participation of the keys (it needs terms and a reward or a penalty to apply it to).
func (p *Params) MeasureOn() bool {
	return p.TermLength > 0 && (p.RewardShareBps > 0 || p.SilentBps > 0)
}

func (p *Params) minSample() uint64 {
	if p.MinSample == 0 {
		return 1
	}
	return p.MinSample
}

// Verdict is the judgement of a key from its counts: judged is false without enough blocks measured; silent is a miss of more than half.
func (p *Params) Verdict(missed, seated uint64) (judged, silent bool) {
	if seated < p.minSample() {
		return false, false
	}
	return true, missed*2 > seated
}

// Active is a judged key which was not silent.
func (p *Params) Active(missed, seated uint64) bool {
	judged, silent := p.Verdict(missed, seated)
	return judged && !silent
}

// measuredAt says whether a key of the committee is measured in the block at height. Stage A measures every member (a key is only in the
// committee of its own term). A stage B chain has no committee drawn from the keys of a later term yet (docs/zbft-stage-b.md, part c): the
// committee of the term 0 stays, so its keys are members long after their term. They are measured in their own term only: after it their
// counts are what the settlement of the term reads, and they must not change while it runs (a key judged at the start of the list would
// be judged on fewer blocks than one at the end), nor come back after the settlement deleted them.
func (p *Params) measuredAt(db StateDB, seal common.Address, height uint64) bool {
	if !p.StageB {
		return true
	}
	k, ok := SealOwner(db, seal)
	return ok && k.Term == p.TermOf(height)
}

type part struct{ missed, seated, pending uint64 }

func readPart(db StateDB, seal common.Address) part {
	h := db.GetState(Address, slot(kPart, addrHash(seal), 0))
	return part{binary.BigEndian.Uint64(h[8:16]), binary.BigEndian.Uint64(h[16:24]), binary.BigEndian.Uint64(h[24:32])}
}

func writePart(db StateDB, seal common.Address, v part) {
	var h common.Hash
	binary.BigEndian.PutUint64(h[8:16], v.missed)
	binary.BigEndian.PutUint64(h[16:24], v.seated)
	binary.BigEndian.PutUint64(h[24:32], v.pending)
	db.SetState(Address, slot(kPart, addrHash(seal), 0), h)
}

// Participation is the counts of a key: missed and seated in the folded epochs, and the misses of the epoch in progress.
func Participation(db StateDB, seal common.Address) (missed, seated, pending uint64) {
	v := readPart(db, seal)
	return v.missed, v.seated, v.pending
}

func readMeasure(db StateDB) (last, count uint64) {
	h := db.GetState(Address, slot(kMeasure, common.Hash{}, 0))
	return binary.BigEndian.Uint64(h[16:24]), binary.BigEndian.Uint64(h[24:32])
}

func writeMeasure(db StateDB, last, count uint64) {
	var h common.Hash
	binary.BigEndian.PutUint64(h[16:24], last)
	binary.BigEndian.PutUint64(h[24:32], count)
	db.SetState(Address, slot(kMeasure, common.Hash{}, 0), h)
}

// Measured is the number of blocks measured in the epoch in progress.
func Measured(db StateDB) uint64 { _, c := readMeasure(db); return c }

// Eligible is the number of keys of the term which were active at the end of its last folded epoch.
func Eligible(db StateDB, term uint64) uint64 {
	return u64(db.GetState(Address, slot(kEligible, hashOfU64(term), 0)))
}

// Measure counts the block at height: the committee is seals in the order of the committee of the epoch, and signed(i) says whether the
// proof has the precommit of the member i. It is for a block which carries a proof (the caller does not call it for one which has none),
// at most once for a block.
func Measure(db StateDB, p *Params, height uint64, seals []common.Address, signed func(i int) bool) {
	if !p.MeasureOn() {
		return
	}
	last, count := readMeasure(db)
	if height <= last {
		return
	}
	writeMeasure(db, height, count+1)
	for i, seal := range seals {
		if signed(i) || !p.measuredAt(db, seal, height) {
			continue
		}
		v := readPart(db, seal)
		v.pending++
		writePart(db, seal, v)
	}
}

// DiscardMeasurement drops what the epoch in progress measured: the count of its blocks and the pending misses of the keys (the
// committee before a recovery fork, whose epoch is not folded). The block last measured stays, so a block is still measured once.
func DiscardMeasurement(db StateDB, p *Params, seals []common.Address) {
	if !p.MeasureOn() {
		return
	}
	if last, count := readMeasure(db); count != 0 {
		writeMeasure(db, last, 0)
	}
	for _, seal := range seals {
		if v := readPart(db, seal); v.pending != 0 {
			v.pending = 0
			writePart(db, seal, v)
		}
	}
}

// FoldEpoch ends the epoch whose last block is height: for each seat of its committee the misses of the epoch and the blocks measured
// are added to its counts, and the active keys of the term are counted again. An epoch in which nothing was measured changes nothing.
func FoldEpoch(db StateDB, p *Params, height uint64, seals []common.Address) {
	if !p.MeasureOn() {
		return
	}
	last, count := readMeasure(db)
	if count == 0 {
		return
	}
	term := p.TermOf(height)
	eligible := Eligible(db, term)
	for _, seal := range seals {
		if !p.measuredAt(db, seal, height) {
			continue
		}
		v := readPart(db, seal)
		was := p.Active(v.missed, v.seated)
		v.missed += v.pending
		v.seated += count
		v.pending = 0
		writePart(db, seal, v)
		if now := p.Active(v.missed, v.seated); now != was {
			if now {
				eligible++
			} else if eligible > 0 {
				eligible--
			}
		}
	}
	db.SetState(Address, slot(kEligible, hashOfU64(term), 0), hashOfU64(eligible))
	writeMeasure(db, last, 0)
}
