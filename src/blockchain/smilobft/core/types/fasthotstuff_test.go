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

type fasthotstuffSet struct {
	keys  []*ecdsa.PrivateKey
	addrs []common.Address
}

func newFastHotStuffSet(t *testing.T, n int) *fasthotstuffSet {
	s := &fasthotstuffSet{}
	for i := 0; i < n; i++ {
		k, err := crypto.GenerateKey()
		if err != nil {
			t.Fatal(err)
		}
		s.keys = append(s.keys, k)
		s.addrs = append(s.addrs, crypto.PubkeyToAddress(k.PublicKey))
	}
	return s
}

func (s *fasthotstuffSet) qc(t *testing.T, round uint64, hash common.Hash, signers ...int) *FastHotStuffQC {
	qc := &FastHotStuffQC{Round: round, Hash: hash}
	for _, i := range signers {
		sig, err := crypto.Sign(FastHotStuffVoteHash(round, hash).Bytes(), s.keys[i])
		if err != nil {
			t.Fatal(err)
		}
		qc.Sigs = append(qc.Sigs, sig)
	}
	return qc
}

func (s *fasthotstuffSet) tc(t *testing.T, genesis common.Hash, round uint64, high *FastHotStuffQC, entries map[int]uint64) *FastHotStuffTC {
	tc := &FastHotStuffTC{Round: round, HighQC: high}
	for i := 0; i < len(s.keys); i++ {
		r, ok := entries[i]
		if !ok {
			continue
		}
		sig, err := crypto.Sign(FastHotStuffTimeoutHash(genesis, round, r).Bytes(), s.keys[i])
		if err != nil {
			t.Fatal(err)
		}
		tc.Entries = append(tc.Entries, FastHotStuffTimeout{HighQCRound: r, Sig: sig})
	}
	return tc
}

func TestFastHotStuffQuorum(t *testing.T) {
	for n, want := range map[int]int{1: 1, 2: 2, 3: 2, 4: 3, 5: 4, 6: 4, 7: 5, 10: 7} {
		if got := FastHotStuffQuorum(n); got != want {
			t.Errorf("quorum of %d: %d, want %d", n, got, want)
		}
	}
}

// A QC holds when a quorum of distinct validators signed the vote for its round and block.
func TestFastHotStuffQC(t *testing.T) {
	s := newFastHotStuffSet(t, 4)
	h := common.Hash{7}
	ok := s.qc(t, 5, h, 0, 1, 2)
	if err := ok.Verify(s.addrs); err != nil {
		t.Fatal(err)
	}
	stranger, _ := crypto.GenerateKey()
	sig, _ := crypto.Sign(FastHotStuffVoteHash(5, h).Bytes(), stranger)
	other, _ := crypto.GenerateKey()
	_ = other
	cases := map[string]*FastHotStuffQC{
		"two signatures":    s.qc(t, 5, h, 0, 1),
		"the same twice":    {Round: 5, Hash: h, Sigs: [][]byte{ok.Sigs[0], ok.Sigs[0], ok.Sigs[1]}},
		"a stranger":        {Round: 5, Hash: h, Sigs: [][]byte{ok.Sigs[0], ok.Sigs[1], sig}},
		"another round":     {Round: 6, Hash: h, Sigs: ok.Sigs},
		"another block":     {Round: 5, Hash: common.Hash{8}, Sigs: ok.Sigs},
		"five signatures":   {Round: 5, Hash: h, Sigs: append(append([][]byte{}, ok.Sigs...), ok.Sigs[0], ok.Sigs[1])},
		"a short signature": {Round: 5, Hash: h, Sigs: [][]byte{ok.Sigs[0], ok.Sigs[1], ok.Sigs[2][:64]}},
		"round 0":           {Round: 0, Hash: h, Sigs: ok.Sigs},
		"none":              nil,
	}
	for name, qc := range cases {
		if err := qc.Verify(s.addrs); !errors.Is(err, ErrInvalidFastHotStuffQC) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// the other form of a signature is not accepted
	n := crypto.S256().Params().N
	flip := &FastHotStuffQC{Round: 5, Hash: h, Sigs: [][]byte{ok.Sigs[0], ok.Sigs[1], append([]byte{}, ok.Sigs[2]...)}}
	sv := new(big.Int).SetBytes(flip.Sigs[2][32:64])
	copy(flip.Sigs[2][32:64], new(big.Int).Sub(n, sv).FillBytes(make([]byte, 32)))
	flip.Sigs[2][64] ^= 1
	if err := flip.Verify(s.addrs); !errors.Is(err, ErrInvalidFastHotStuffQC) {
		t.Errorf("the other form of a signature: %v", err)
	}
	if !(&FastHotStuffQC{Hash: common.Hash{1}}).IsGenesis(common.Hash{1}) || (&FastHotStuffQC{Hash: common.Hash{2}}).IsGenesis(common.Hash{1}) ||
		(&FastHotStuffQC{Round: 1, Hash: common.Hash{1}}).IsGenesis(common.Hash{1}) {
		t.Error("the genesis QC is round 0, no signatures, the hash of the genesis")
	}
}

// A TC holds when a quorum of distinct validators signed a timeout of its round, each with a QC round below it, and the QC it holds
// is the highest of those.
func TestFastHotStuffTC(t *testing.T) {
	s := newFastHotStuffSet(t, 4)
	g := common.Hash{9}
	h := common.Hash{7}
	qc4 := s.qc(t, 4, h, 0, 1, 2)
	good := s.tc(t, g, 5, qc4, map[int]uint64{0: 4, 1: 3, 2: 4})
	if err := good.Verify(s.addrs, g); err != nil {
		t.Fatal(err)
	}
	if good.MaxHighQCRound() != 4 {
		t.Fatal("max")
	}
	genesisTC := s.tc(t, g, 2, &FastHotStuffQC{Hash: g}, map[int]uint64{0: 0, 1: 0, 2: 0})
	if err := genesisTC.Verify(s.addrs, g); err != nil {
		t.Fatalf("a TC with the genesis QC: %v", err)
	}
	stranger, _ := crypto.GenerateKey()
	sig, _ := crypto.Sign(FastHotStuffTimeoutHash(g, 5, 4).Bytes(), stranger)
	cases := map[string]*FastHotStuffTC{
		"two timeouts":              s.tc(t, g, 5, qc4, map[int]uint64{0: 4, 1: 3}),
		"the QC is not the highest": s.tc(t, g, 5, s.qc(t, 3, h, 0, 1, 2), map[int]uint64{0: 4, 1: 3, 2: 4}),
		"no QC":                     {Round: 5, Entries: good.Entries},
		"a QC round at the round":   s.tc(t, g, 4, qc4, map[int]uint64{0: 4, 1: 3, 2: 3}),
		"another round":             {Round: 6, Entries: good.Entries, HighQC: qc4},
		"another chain":             s.tc(t, common.Hash{1}, 5, qc4, map[int]uint64{0: 4, 1: 3, 2: 4}),
		"a stranger":                {Round: 5, HighQC: qc4, Entries: []FastHotStuffTimeout{good.Entries[0], good.Entries[1], {HighQCRound: 4, Sig: sig}}},
		"the same twice":            {Round: 5, HighQC: qc4, Entries: []FastHotStuffTimeout{good.Entries[0], good.Entries[0], good.Entries[2]}},
		"a QC which does not hold":  s.tc(t, g, 5, s.qc(t, 4, h, 0), map[int]uint64{0: 4, 1: 3, 2: 4}),
		"round 0":                   {Round: 0, Entries: good.Entries, HighQC: qc4},
		"the genesis QC at 3":       s.tc(t, g, 5, &FastHotStuffQC{Hash: g}, map[int]uint64{0: 3, 1: 3, 2: 3}),
	}
	for name, tc := range cases {
		if err := tc.Verify(s.addrs, g); !errors.Is(err, ErrInvalidFastHotStuffTC) && !errors.Is(err, ErrInvalidFastHotStuffQC) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := (*FastHotStuffTC)(nil).Verify(s.addrs, g); err == nil {
		t.Error("a nil TC holds")
	}
}

// The seal covers the whole header, and has one form.
func TestFastHotStuffSealHash(t *testing.T) {
	s := newFastHotStuffSet(t, 1)
	h := &Header{Number: big.NewInt(3), Difficulty: big.NewInt(1), Extra: make([]byte, BFTExtraVanity)}
	if err := SetFastHotStuffExtra(h, &FastHotStuffExtra{Round: 4, QC: &FastHotStuffQC{Round: 3, Hash: common.Hash{1}}}); err != nil {
		t.Fatal(err)
	}
	hash, err := FastHotStuffSealHash(h)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := ExtractFastHotStuffExtra(h)
	e.Seal, _ = crypto.Sign(hash.Bytes(), s.keys[0])
	_ = SetFastHotStuffExtra(h, e)
	if got, _ := FastHotStuffSealHash(h); got != hash {
		t.Fatal("the seal hash depends on the seal")
	}
	if signer, err := FastHotStuffSigner(h); err != nil || signer != s.addrs[0] {
		t.Fatalf("signer %v %v", signer, err)
	}
	for name, mutate := range map[string]func(*Header){
		"gas limit": func(h *Header) { h.GasLimit++ },
		"time":      func(h *Header) { h.Time++ },
		"coinbase":  func(h *Header) { h.Coinbase = common.Address{1} },
		"vanity":    func(h *Header) { h.Extra[0] = 1 },
	} {
		c := CopyHeader(h)
		mutate(c)
		if signer, _ := FastHotStuffSigner(c); signer == s.addrs[0] {
			t.Errorf("a header with another %s has the signer", name)
		}
	}
	if h.Hash() == (&Header{}).Hash() {
		t.Fatal("hash")
	}
	if _, err := FastHotStuffSigner(&Header{Number: big.NewInt(1)}); err == nil {
		t.Error("a header with no extra has a signer")
	}
}
