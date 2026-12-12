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

package types

import (
	"crypto/ecdsa"
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

type monadSet struct {
	keys  []*ecdsa.PrivateKey
	chain MonadChain
}

func newMonadSet(t *testing.T, n int) *monadSet {
	s := &monadSet{chain: MonadChain{Genesis: common.Hash{9}}}
	for i := 0; i < n; i++ {
		k, err := crypto.GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		s.keys = append(s.keys, k)
		s.chain.Validators = append(s.chain.Validators, crypto.PubkeyToAddress(k.PublicKey))
	}
	return s
}

func (s *monadSet) qc(t *testing.T, view uint64, hash common.Hash, signers ...int) *MonadQC {
	qc := &MonadQC{View: view, BlockHash: hash}
	for _, i := range signers {
		sig, _ := crypto.Sign(MonadVoteHash(view, hash).Bytes(), s.keys[i])
		qc.Sigs = append(qc.Sigs, sig)
	}
	return qc
}

// header of the block of the view with the QC of its parent, sealed by the leader of the view.
func (s *monadSet) header(t *testing.T, number int64, view uint64, qc *MonadQC) *Header {
	h := &Header{Number: big.NewInt(number), ParentHash: qc.BlockHash, MixDigest: MonadDigest, Difficulty: big.NewInt(1), Extra: make([]byte, BFTExtraVanity)}
	e := &MonadExtra{BlockView: view, QC: qc}
	if err := SetMonadExtra(h, e); err != nil {
		t.Fatal(err)
	}
	hash, _ := MonadSealHash(h)
	e.Seal, _ = crypto.Sign(hash.Bytes(), s.keys[int(view%uint64(len(s.keys)))])
	_ = SetMonadExtra(h, e)
	return h
}

func (s *monadSet) tip(t *testing.T, number int64, view uint64, qc *MonadQC, tc *MonadTC, nec *MonadNEC) *MonadTip {
	h := s.header(t, number, view, qc)
	tip := &MonadTip{Header: h, View: view, TC: tc, NEC: nec}
	tip.Sig, _ = crypto.Sign(tip.ProposalID().Bytes(), s.keys[int(view%uint64(len(s.keys)))])
	return tip
}

func (s *monadSet) entries(view uint64, per map[int][2]uint64) []MonadTimeout {
	var out []MonadTimeout
	for i := 0; i < len(s.keys); i++ {
		v, ok := per[i]
		if !ok {
			continue
		}
		sig, _ := crypto.Sign(MonadTimeoutHash(s.chain.Genesis, view, v[0], v[1]).Bytes(), s.keys[i])
		out = append(out, MonadTimeout{TipView: v[0], QCView: v[1], Sig: sig})
	}
	return out
}

func (s *monadSet) nec(view, qcView uint64, signers ...int) *MonadNEC {
	n := &MonadNEC{View: view, HighTipQCView: qcView}
	for _, i := range signers {
		sig, _ := crypto.Sign(MonadNEHash(s.chain.Genesis, view, qcView).Bytes(), s.keys[i])
		n.Sigs = append(n.Sigs, sig)
	}
	return n
}

func TestMonadQC(t *testing.T) {
	s := newMonadSet(t, 4)
	h := common.Hash{7}
	ok := s.qc(t, 5, h, 0, 1, 2)
	if err := ok.Verify(s.chain.Validators); err != nil {
		t.Fatal(err)
	}
	if ok.ProposalID() != MonadProposalID(h, 5) || MonadProposalID(h, 5) == MonadProposalID(h, 6) {
		t.Fatal("the proposal id is the block and the view")
	}
	stranger, _ := crypto.GenerateKey()
	sig, _ := crypto.Sign(MonadVoteHash(5, h).Bytes(), stranger)
	cases := map[string]*MonadQC{
		"two signatures": s.qc(t, 5, h, 0, 1), "twice": {View: 5, BlockHash: h, Sigs: [][]byte{ok.Sigs[0], ok.Sigs[0], ok.Sigs[1]}},
		"a stranger": {View: 5, BlockHash: h, Sigs: [][]byte{ok.Sigs[0], ok.Sigs[1], sig}}, "another view": {View: 6, BlockHash: h, Sigs: ok.Sigs},
		"another block": {View: 5, BlockHash: common.Hash{8}, Sigs: ok.Sigs}, "view 0": {View: 0, BlockHash: h, Sigs: ok.Sigs}, "none": nil,
	}
	for name, qc := range cases {
		if err := qc.Verify(s.chain.Validators); !errors.Is(err, ErrInvalidMonadQC) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if !(&MonadQC{BlockHash: common.Hash{1}}).IsGenesis(common.Hash{1}) || (&MonadQC{View: 1, BlockHash: common.Hash{1}}).IsGenesis(common.Hash{1}) {
		t.Error("the genesis QC is view 0, no signatures, the hash of the genesis")
	}
	if err := s.chain.VerifyQC(&MonadQC{BlockHash: s.chain.Genesis}); err != nil {
		t.Errorf("the genesis QC: %v", err)
	}
	if err := s.chain.VerifyQC(&MonadQC{BlockHash: common.Hash{1}}); err == nil {
		t.Error("a QC of view 0 which is not the genesis one")
	}
}

func TestMonadNEC(t *testing.T) {
	s := newMonadSet(t, 4)
	good := s.nec(5, 2, 0, 1, 2)
	if err := good.Verify(s.chain.Validators, s.chain.Genesis); err != nil {
		t.Fatal(err)
	}
	cases := map[string]*MonadNEC{
		"two": s.nec(5, 2, 0, 1), "the QC view is the view before": s.nec(5, 4, 0, 1, 2), "above": s.nec(5, 9, 0, 1, 2), "view 1": s.nec(1, 0, 0, 1, 2),
		"another view": {View: 6, HighTipQCView: 2, Sigs: good.Sigs}, "another QC view": {View: 5, HighTipQCView: 3, Sigs: good.Sigs}, "none": nil,
	}
	for name, n := range cases {
		if err := n.Verify(s.chain.Validators, s.chain.Genesis); !errors.Is(err, ErrInvalidMonadNEC) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := good.Verify(s.chain.Validators, common.Hash{1}); err == nil {
		t.Error("an NEC of another chain")
	}
}

// ValidFreshTip: the tip of the happy path, with a TC which has a high QC, with an NEC; and the ones which are not.
func TestMonadFreshTip(t *testing.T) {
	s := newMonadSet(t, 4)
	g := s.chain.Genesis
	genesisQC := &MonadQC{BlockHash: g}
	qc1 := s.qc(t, 1, common.Hash{1}, 0, 1, 2)
	// view 1 on the genesis QC: the happy path
	if err := s.chain.VerifyFreshTip(s.tip(t, 1, 1, genesisQC, nil, nil)); err != nil {
		t.Fatal(err)
	}
	// view 3 after a failed view 2 with a QC of view 1: a TC with the high QC
	tc2 := &MonadTC{View: 2, Entries: s.entries(2, map[int][2]uint64{0: {0, 1}, 1: {0, 1}, 2: {0, 1}}), HighQC: qc1}
	if err := tc2.Verify(s.chain); err != nil {
		t.Fatal(err)
	}
	if err := s.chain.VerifyFreshTip(s.tip(t, 2, 3, qc1, tc2, nil)); err != nil {
		t.Fatal(err)
	}
	// with an NEC: the TC is not needed, and the QC view is the one of the NEC
	nec := s.nec(3, 1, 0, 1, 2)
	if err := s.chain.VerifyFreshTip(s.tip(t, 2, 3, qc1, nil, nec)); err != nil {
		t.Fatal(err)
	}
	cases := map[string]*MonadTip{
		"happy path with a TC":          s.tip(t, 2, 2, qc1, tc2, nil),
		"the QC is not the TC's":        s.tip(t, 2, 3, s.qc(t, 1, common.Hash{2}, 0, 1, 2), tc2, nil),
		"no TC and no NEC":              s.tip(t, 2, 3, qc1, nil, nil),
		"the NEC of another view":       s.tip(t, 2, 4, qc1, nil, nec),
		"the NEC names another QC view": s.tip(t, 2, 3, genesisQC, nil, nec),
		"a view below the QC":           s.tip(t, 2, 1, qc1, nil, nil),
		"nil":                           nil,
	}
	for name, tip := range cases {
		if err := s.chain.VerifyFreshTip(tip); !errors.Is(err, ErrInvalidMonadTip) && !errors.Is(err, ErrInvalidMonadNEC) && !errors.Is(err, ErrInvalidMonadTC) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// the signature of the proposal is the leader's of the view
	bad := s.tip(t, 1, 1, genesisQC, nil, nil)
	bad.Sig, _ = crypto.Sign(bad.ProposalID().Bytes(), s.keys[3])
	if err := s.chain.VerifyFreshTip(bad); err == nil {
		t.Error("a tip signed by another validator")
	}
	// a tip with both an NEC and a TC: tips do not nest, the NEC stands for the TC
	if err := s.chain.VerifyFreshTip(s.tip(t, 2, 3, qc1, tc2, nec)); err == nil {
		t.Error("a tip with an NEC and a TC")
	}
	// a tip with a TC which has a high tip is not fresh: tips do not nest
	hi := &MonadTC{View: 2, Entries: s.entries(2, map[int][2]uint64{0: {1, 0}, 1: {1, 0}, 2: {1, 0}}), HighTip: s.tip(t, 1, 1, genesisQC, nil, nil)}
	if err := hi.Verify(s.chain); err != nil {
		t.Fatalf("a TC with a high tip: %v", err)
	}
	if err := s.chain.VerifyFreshTip(s.tip(t, 2, 3, genesisQC, hi, nil)); err == nil {
		t.Error("a tip which holds a TC with a high tip")
	}
}

// ValidTC: the high tip, the high QC, and what each rule refuses.
func TestMonadTC(t *testing.T) {
	s := newMonadSet(t, 4)
	g := s.chain.Genesis
	genesisQC := &MonadQC{BlockHash: g}
	qc2 := s.qc(t, 2, common.Hash{2}, 0, 1, 2)
	tip3 := s.tip(t, 3, 3, qc2, nil, nil) // view 3 on the QC of view 2
	// high QC: all timeouts name QCs
	hq := &MonadTC{View: 4, Entries: s.entries(4, map[int][2]uint64{0: {0, 2}, 1: {0, 2}, 2: {0, 1}}), HighQC: qc2}
	if err := hq.Verify(s.chain); err != nil {
		t.Fatalf("high QC: %v", err)
	}
	// high tip: the tip of view 3 is above all QCs
	ht := &MonadTC{View: 4, Entries: s.entries(4, map[int][2]uint64{0: {3, 2}, 1: {0, 2}, 2: {3, 2}}), HighTip: tip3}
	if err := ht.Verify(s.chain); err != nil {
		t.Fatalf("high tip: %v", err)
	}
	// the genesis QC as the high QC
	gq := &MonadTC{View: 2, Entries: s.entries(2, map[int][2]uint64{0: {0, 0}, 1: {0, 0}, 2: {0, 0}}), HighQC: genesisQC}
	if err := gq.Verify(s.chain); err != nil {
		t.Fatalf("genesis QC: %v", err)
	}
	cases := map[string]*MonadTC{
		"two timeouts":                            {View: 4, Entries: s.entries(4, map[int][2]uint64{0: {0, 2}, 1: {0, 2}}), HighQC: qc2},
		"both a tip and a QC":                     {View: 4, Entries: ht.Entries, HighTip: tip3, HighQC: qc2},
		"neither":                                 {View: 4, Entries: ht.Entries},
		"the high QC is not the highest":          {View: 4, Entries: s.entries(4, map[int][2]uint64{0: {0, 2}, 1: {0, 2}, 2: {0, 2}}), HighQC: s.qc(t, 1, common.Hash{1}, 0, 1, 2)},
		"a tip above the high QC":                 {View: 4, Entries: s.entries(4, map[int][2]uint64{0: {3, 2}, 1: {0, 2}, 2: {0, 2}}), HighQC: qc2},
		"the high tip is not the highest":         {View: 4, Entries: s.entries(4, map[int][2]uint64{0: {3, 2}, 1: {3, 2}, 2: {0, 2}}), HighTip: s.tip(t, 3, 2, genesisQC, nil, nil)},
		"a tip below the QCs":                     {View: 4, Entries: s.entries(4, map[int][2]uint64{0: {3, 2}, 1: {0, 3}, 2: {3, 2}}), HighTip: tip3},
		"a tip of the same view with a higher QC": {View: 4, Entries: s.entries(4, map[int][2]uint64{0: {3, 1}, 1: {3, 2}, 2: {3, 2}}), HighTip: s.tip(t, 3, 3, s.qc(t, 1, common.Hash{1}, 0, 1, 2), &MonadTC{View: 2, Entries: s.entries(2, map[int][2]uint64{0: {0, 1}, 1: {0, 1}, 2: {0, 1}}), HighQC: s.qc(t, 1, common.Hash{1}, 0, 1, 2)}, nil)},
		"an entry with a QC above its tip":        {View: 4, Entries: s.entries(4, map[int][2]uint64{0: {3, 2}, 1: {1, 2}, 2: {3, 2}}), HighTip: tip3},
		"a QC view not below the tip view":        {View: 4, Entries: s.entries(4, map[int][2]uint64{0: {3, 3}, 1: {3, 3}, 2: {3, 3}}), HighTip: tip3},
		"another chain":                           {View: 4, Entries: newMonadSetEntriesOtherChain(s, 4), HighQC: qc2},
		"the same validator twice":                {View: 4, Entries: []MonadTimeout{hq.Entries[0], hq.Entries[0], hq.Entries[1]}, HighQC: qc2},
		"view 0":                                  {View: 0, Entries: hq.Entries, HighQC: qc2},
		"a QC at the view of the TC":              {View: 2, Entries: s.entries(2, map[int][2]uint64{0: {0, 2}, 1: {0, 2}, 2: {0, 2}}), HighQC: qc2},
	}
	for name, tc := range cases {
		if err := tc.Verify(s.chain); err == nil {
			t.Errorf("%s: holds", name)
		}
	}
	if err := (*MonadTC)(nil).Verify(s.chain); err == nil {
		t.Error("nil holds")
	}
}

func newMonadSetEntriesOtherChain(s *monadSet, view uint64) []MonadTimeout {
	other := *s
	other.chain.Genesis = common.Hash{1}
	return other.entries(view, map[int][2]uint64{0: {0, 2}, 1: {0, 2}, 2: {0, 2}})
}

func TestMonadSealAndHeaderQC(t *testing.T) {
	s := newMonadSet(t, 4)
	qc := s.qc(t, 1, common.Hash{1}, 0, 1, 2)
	h := s.header(t, 2, 3, qc)
	if signer, err := MonadSigner(h); err != nil || signer != s.chain.Validators[3] {
		t.Fatalf("signer %v %v", signer, err)
	}
	c := CopyHeader(h)
	c.Time++
	if signer, _ := MonadSigner(c); signer == s.chain.Validators[3] {
		t.Fatal("a header changed after it was sealed has the signer")
	}
	if err := s.chain.VerifyHeaderQC(h); err != nil {
		t.Fatalf("the QC is for the parent hash of the header: %v", err)
	}
	h2 := CopyHeader(h)
	h2.ParentHash = common.Hash{5}
	if err := s.chain.VerifyHeaderQC(h2); err == nil {
		t.Fatal("a QC which is not the parent's")
	}
	if _, err := MonadSigner(&Header{Number: big.NewInt(1)}); err == nil {
		t.Fatal("no extra, a signer")
	}
}
