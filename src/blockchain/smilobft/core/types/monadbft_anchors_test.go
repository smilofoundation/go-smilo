package types

import (
	"errors"
	"fmt"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// fakeWindows hands out the chains by the block it is asked for and records what it was asked, so a test shows which block and which QC
// view each certificate is judged by.
type fakeWindows struct {
	of    map[common.Hash]MonadChain
	after map[common.Hash]MonadChain
	asked []string
}

func (f *fakeWindows) Of(h common.Hash) (MonadChain, bool) {
	f.asked = append(f.asked, fmt.Sprintf("of %x", h[:2]))
	c, ok := f.of[h]
	return c, ok
}

func (f *fakeWindows) After(h common.Hash, qcView uint64) (MonadChain, bool) {
	f.asked = append(f.asked, fmt.Sprintf("after %x %d", h[:2], qcView))
	c, ok := f.after[h]
	return c, ok
}

func (f *fakeWindows) reset() { f.asked = nil }

// A window of five validators: four in effect, and a pending list with the fifth in the place of the fourth.
func windowChains(s *monadSet) (flat, joint MonadChain) {
	v := s.chain.Validators
	flat = MonadChain{Validators: v[:4], Genesis: s.chain.Genesis}
	joint = MonadChain{Validators: v[:4], Genesis: s.chain.Genesis, Lists: [][]common.Address{v[:4], {v[0], v[1], v[2], v[4]}}}
	return
}

func hasAsk(f *fakeWindows, ask string) bool {
	for _, a := range f.asked {
		if a == ask {
			return true
		}
	}
	return false
}

// A QC is judged by the window of its block: the same signers hold or not by the block.
func TestMonadChainJudgesAQCByTheWindowOfItsBlock(t *testing.T) {
	s := newMonadSet(t, 5)
	flat, joint := windowChains(s)
	a, b := common.Hash{0xa1}, common.Hash{0xb2}
	w := &fakeWindows{of: map[common.Hash]MonadChain{a: flat, b: joint}}
	c := MonadChain{Validators: flat.Validators, Genesis: s.chain.Genesis, Windows: w}
	qcA := s.qc(t, 5, a, 0, 1, 3) // a quorum of the first list only
	qcB := s.qc(t, 5, b, 0, 1, 3)
	if err := c.VerifyQC(qcA); err != nil {
		t.Fatalf("the block with one list: %v", err)
	}
	if err := c.VerifyQC(qcB); err == nil {
		t.Fatal("a quorum of one list holds for a block whose window has two")
	}
	if !hasAsk(w, "of a1a1") && !hasAsk(w, fmt.Sprintf("of %x", a[:2])) {
		t.Fatalf("asked %v", w.asked)
	}
	if err := c.VerifyQC(s.qc(t, 5, b, 0, 1, 2)); err != nil {
		t.Fatalf("a quorum of both lists: %v", err)
	}
	// the genesis QC needs no window; a block nobody knows is not a verdict on the QC
	if err := c.VerifyQC(&MonadQC{BlockHash: s.chain.Genesis}); err != nil {
		t.Fatalf("genesis QC: %v", err)
	}
	err := c.VerifyQC(s.qc(t, 5, common.Hash{0xcc}, 0, 1, 2))
	if !errors.Is(err, ErrMonadBlockUnknown) {
		t.Fatalf("a block which is not known: %v", err)
	}
}

// A TC is judged by the window after the block the next proposal extends: the high QC's block, or the parent of the block of the high tip,
// with the QC view that block carries; the high QC itself is judged by the window of its own block.
func TestMonadChainJudgesATCByTheWindowAfterItsAnchor(t *testing.T) {
	s := newMonadSet(t, 5)
	flat, joint := windowChains(s)
	x, p := common.Hash{0x0a}, common.Hash{0x0b} // the block of the high QC, the parent of the block of the high tip
	w := &fakeWindows{of: map[common.Hash]MonadChain{x: flat, p: flat}, after: map[common.Hash]MonadChain{x: joint, p: joint}}
	c := MonadChain{Validators: flat.Validators, Genesis: s.chain.Genesis, Windows: w}
	view := uint64(6)

	// a high QC of view 4 for block x; timeouts of validators 0, 1, 3: a quorum of the first list only
	hq := s.qc(t, 4, x, 0, 1, 2)
	tc := &MonadTC{View: view, Entries: s.entries(view, map[int][2]uint64{0: {0, 4}, 1: {0, 4}, 3: {0, 3}}), HighQC: hq}
	w.reset()
	if err := tc.Verify(c); err == nil {
		t.Fatal("three timeouts which are not a quorum of the pending list hold")
	}
	if !hasAsk(w, fmt.Sprintf("after %x 4", x[:2])) {
		t.Fatalf("not judged by the window after the block of the high QC, with its view: %v", w.asked)
	}
	tc.Entries = s.entries(view, map[int][2]uint64{0: {0, 4}, 1: {0, 4}, 2: {0, 3}})
	if err := tc.Verify(c); err != nil {
		t.Fatalf("a quorum of both lists: %v", err)
	}

	// a high tip of view 5 whose block extends p with a QC of view 3: the window after p, view 3
	pqc := s.qc(t, 3, p, 0, 1, 2)
	tip := s.tip(t, 4, 5, pqc, &MonadTC{View: 4, Entries: s.entries(4, map[int][2]uint64{0: {0, 3}, 1: {0, 3}, 2: {0, 2}}), HighQC: pqc}, nil)
	tip.Sig, _ = crypto.Sign(tip.ProposalID().Bytes(), s.keys[1]) // the leader of view 5 among four validators is the second
	ht := &MonadTC{View: view, Entries: s.entries(view, map[int][2]uint64{0: {5, 3}, 1: {5, 3}, 3: {0, 3}}), HighTip: tip}
	w.reset()
	if err := ht.Verify(c); err == nil {
		t.Fatal("a high tip: three timeouts which are not a quorum of the pending list hold")
	}
	if !hasAsk(w, fmt.Sprintf("after %x 3", p[:2])) {
		t.Fatalf("a high tip is not judged by the window after the parent of its block: %v", w.asked)
	}
	ht.Entries = s.entries(view, map[int][2]uint64{0: {5, 3}, 1: {5, 3}, 2: {0, 3}})
	if err := ht.Verify(c); err != nil {
		t.Fatalf("a high tip with a quorum of both lists: %v", err)
	}

	// the anchor is not known: not a verdict on the TC
	unknown := &MonadTC{View: view, Entries: tc.Entries, HighQC: s.qc(t, 4, common.Hash{0xee}, 0, 1, 2)}
	if err := unknown.Verify(c); !errors.Is(err, ErrMonadBlockUnknown) {
		t.Fatalf("a high QC of an unknown block: %v", err)
	}
}

// An NEC is judged by the window after the block its block extends, with the QC view of the high tip; a tip's leader is the one of that
// window, so a tip signed by the leader of another list is refused.
func TestMonadChainJudgesAnNECAndALeaderByTheWindowAfter(t *testing.T) {
	s := newMonadSet(t, 5)
	flat, joint := windowChains(s)
	p := common.Hash{0x0b}
	// the window after p has a different list in effect: the fifth validator in the place of the first
	v := s.chain.Validators
	other := MonadChain{Validators: []common.Address{v[4], v[1], v[2], v[3]}, Genesis: s.chain.Genesis}
	w := &fakeWindows{of: map[common.Hash]MonadChain{p: flat}, after: map[common.Hash]MonadChain{p: joint}}
	c := MonadChain{Validators: flat.Validators, Genesis: s.chain.Genesis, Windows: w}

	nec := s.nec(6, 3, 0, 1, 3)
	w.reset()
	if err := c.VerifyNECAfter(nec, p); err == nil {
		t.Fatal("an NEC of a quorum of one list holds in a window of two")
	}
	if !hasAsk(w, fmt.Sprintf("after %x 3", p[:2])) {
		t.Fatalf("asked %v", w.asked)
	}
	if err := c.VerifyNECAfter(s.nec(6, 3, 0, 1, 2), p); err != nil {
		t.Fatalf("a quorum of both lists: %v", err)
	}
	if err := c.VerifyNECAfter(s.nec(6, 3, 0, 1, 2), common.Hash{0xdd}); !errors.Is(err, ErrMonadBlockUnknown) {
		t.Fatalf("an unknown block: %v", err)
	}

	// the leader of the view of a tip is the one of the window after its parent
	pqc := s.qc(t, 3, p, 0, 1, 2)
	good := s.tip(t, 4, 4, pqc, nil, nil) // view 4 on the QC of view 3: the happy path; the helper seals with keys[4%5]: validator 4
	if err := c.VerifyFreshTip(good); err == nil {
		t.Fatal("validator 4 is not a leader of view 4 in the window after p (the list has validators 0 to 3)")
	}
	w.after[p] = other
	w.of[p] = flat
	if err := c.VerifyFreshTip(good); err != nil {
		t.Fatalf("the leader of the window after p, whose list has validator 4 in the place of validator 0: %v", err)
	}
	if err := c.VerifyFreshTip(s.tip(t, 4, 4, s.qc(t, 3, p, 0, 1, 2), nil, nil)); err != nil {
		t.Fatal(err)
	}
}

// Without a resolver the chain is what it was: a flat set (the tests of the engine, and of every chain without votes).
func TestMonadChainWithoutWindowsIsFlat(t *testing.T) {
	s := newMonadSet(t, 4)
	h := common.Hash{7}
	if err := s.chain.VerifyQC(s.qc(t, 3, h, 0, 1, 2)); err != nil {
		t.Fatal(err)
	}
	if err := s.chain.VerifyQC(s.qc(t, 3, h, 0, 1)); err == nil {
		t.Fatal("two signatures hold")
	}
	if got, want := s.chain.Union(), s.chain.Validators; len(got) != len(want) {
		t.Fatalf("union %v", got)
	}
	l, err := s.chain.LeaderAfter(7, h, 3)
	if err != nil || l != s.chain.Leader(7) {
		t.Fatalf("leader %v %v", l, err)
	}
	// a window of lists in a flat chain: a quorum in every list
	v := newMonadSet(t, 5)
	joint := MonadChain{Validators: v.chain.Validators[:4], Genesis: v.chain.Genesis, Lists: [][]common.Address{v.chain.Validators[:4], {v.chain.Validators[0], v.chain.Validators[1], v.chain.Validators[2], v.chain.Validators[4]}}}
	if err := joint.VerifyQC(v.qc(t, 3, h, 0, 1, 3)); err == nil {
		t.Fatal("a quorum of one list of two holds")
	}
	if err := joint.VerifyQC(v.qc(t, 3, h, 0, 1, 2)); err != nil {
		t.Fatal(err)
	}
	if len(joint.Union()) != 5 {
		t.Fatalf("union %v", joint.Union())
	}
}
