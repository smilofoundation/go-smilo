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
	"bytes"
	"crypto/ecdsa"
	"errors"
	"math/big"
	"reflect"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
)

type jolteonSet struct {
	keys  []*ecdsa.PrivateKey
	addrs []common.Address
}

func newJolteonSet(t *testing.T, n int) *jolteonSet {
	s := &jolteonSet{}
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

func (s *jolteonSet) qc(t *testing.T, round uint64, hash common.Hash, signers ...int) *JolteonQC {
	qc := &JolteonQC{Round: round, Hash: hash}
	for _, i := range signers {
		sig, err := crypto.Sign(JolteonVoteHash(round, hash).Bytes(), s.keys[i])
		if err != nil {
			t.Fatal(err)
		}
		qc.Sigs = append(qc.Sigs, sig)
	}
	return qc
}

func (s *jolteonSet) tc(t *testing.T, genesis common.Hash, round uint64, high *JolteonQC, entries map[int]uint64) *JolteonTC {
	tc := &JolteonTC{Round: round, HighQC: high}
	for i := 0; i < len(s.keys); i++ {
		r, ok := entries[i]
		if !ok {
			continue
		}
		sig, err := crypto.Sign(JolteonTimeoutHash(genesis, round, r).Bytes(), s.keys[i])
		if err != nil {
			t.Fatal(err)
		}
		tc.Entries = append(tc.Entries, JolteonTimeout{HighQCRound: r, Sig: sig})
	}
	return tc
}

func TestJolteonQuorum(t *testing.T) {
	for n, want := range map[int]int{1: 1, 2: 2, 3: 2, 4: 3, 5: 4, 6: 4, 7: 5, 10: 7} {
		if got := JolteonQuorum(n); got != want {
			t.Errorf("quorum of %d: %d, want %d", n, got, want)
		}
	}
}

// A QC holds when a quorum of distinct validators signed the vote for its round and block.
func TestJolteonQC(t *testing.T) {
	s := newJolteonSet(t, 4)
	h := common.Hash{7}
	ok := s.qc(t, 5, h, 0, 1, 2)
	if err := ok.Verify(s.addrs); err != nil {
		t.Fatal(err)
	}
	stranger, _ := crypto.GenerateKey()
	sig, _ := crypto.Sign(JolteonVoteHash(5, h).Bytes(), stranger)
	other, _ := crypto.GenerateKey()
	_ = other
	cases := map[string]*JolteonQC{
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
		if err := qc.Verify(s.addrs); !errors.Is(err, ErrInvalidQC) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// the other form of a signature is not accepted
	n := crypto.S256().Params().N
	flip := &JolteonQC{Round: 5, Hash: h, Sigs: [][]byte{ok.Sigs[0], ok.Sigs[1], append([]byte{}, ok.Sigs[2]...)}}
	sv := new(big.Int).SetBytes(flip.Sigs[2][32:64])
	copy(flip.Sigs[2][32:64], new(big.Int).Sub(n, sv).FillBytes(make([]byte, 32)))
	flip.Sigs[2][64] ^= 1
	if err := flip.Verify(s.addrs); !errors.Is(err, ErrInvalidQC) {
		t.Errorf("the other form of a signature: %v", err)
	}
	if !(&JolteonQC{Hash: common.Hash{1}}).IsGenesis(common.Hash{1}) || (&JolteonQC{Hash: common.Hash{2}}).IsGenesis(common.Hash{1}) ||
		(&JolteonQC{Round: 1, Hash: common.Hash{1}}).IsGenesis(common.Hash{1}) {
		t.Error("the genesis QC is round 0, no signatures, the hash of the genesis")
	}
}

// A TC holds when a quorum of distinct validators signed a timeout of its round, each with a QC round below it, and the QC it holds
// is the highest of those.
func TestJolteonTC(t *testing.T) {
	s := newJolteonSet(t, 4)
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
	genesisTC := s.tc(t, g, 2, &JolteonQC{Hash: g}, map[int]uint64{0: 0, 1: 0, 2: 0})
	if err := genesisTC.Verify(s.addrs, g); err != nil {
		t.Fatalf("a TC with the genesis QC: %v", err)
	}
	stranger, _ := crypto.GenerateKey()
	sig, _ := crypto.Sign(JolteonTimeoutHash(g, 5, 4).Bytes(), stranger)
	cases := map[string]*JolteonTC{
		"two timeouts":              s.tc(t, g, 5, qc4, map[int]uint64{0: 4, 1: 3}),
		"the QC is not the highest": s.tc(t, g, 5, s.qc(t, 3, h, 0, 1, 2), map[int]uint64{0: 4, 1: 3, 2: 4}),
		"no QC":                     {Round: 5, Entries: good.Entries},
		"a QC round at the round":   s.tc(t, g, 4, qc4, map[int]uint64{0: 4, 1: 3, 2: 3}),
		"another round":             {Round: 6, Entries: good.Entries, HighQC: qc4},
		"another chain":             s.tc(t, common.Hash{1}, 5, qc4, map[int]uint64{0: 4, 1: 3, 2: 4}),
		"a stranger":                {Round: 5, HighQC: qc4, Entries: []JolteonTimeout{good.Entries[0], good.Entries[1], {HighQCRound: 4, Sig: sig}}},
		"the same twice":            {Round: 5, HighQC: qc4, Entries: []JolteonTimeout{good.Entries[0], good.Entries[0], good.Entries[2]}},
		"a QC which does not hold":  s.tc(t, g, 5, s.qc(t, 4, h, 0), map[int]uint64{0: 4, 1: 3, 2: 4}),
		"round 0":                   {Round: 0, Entries: good.Entries, HighQC: qc4},
		"the genesis QC at 3":       s.tc(t, g, 5, &JolteonQC{Hash: g}, map[int]uint64{0: 3, 1: 3, 2: 3}),
	}
	for name, tc := range cases {
		if err := tc.Verify(s.addrs, g); !errors.Is(err, ErrInvalidTC) && !errors.Is(err, ErrInvalidQC) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := (*JolteonTC)(nil).Verify(s.addrs, g); err == nil {
		t.Error("a nil TC holds")
	}
}

// The seal covers the whole header, and has one form.
func TestJolteonSealHash(t *testing.T) {
	s := newJolteonSet(t, 1)
	h := &Header{Number: big.NewInt(3), Difficulty: big.NewInt(1), Extra: make([]byte, BFTExtraVanity)}
	if err := SetJolteonExtra(h, &JolteonExtra{Round: 4, QC: &JolteonQC{Round: 3, Hash: common.Hash{1}}}); err != nil {
		t.Fatal(err)
	}
	hash, err := JolteonSealHash(h)
	if err != nil {
		t.Fatal(err)
	}
	e, _ := ExtractJolteonExtra(h)
	e.Seal, _ = crypto.Sign(hash.Bytes(), s.keys[0])
	_ = SetJolteonExtra(h, e)
	if got, _ := JolteonSealHash(h); got != hash {
		t.Fatal("the seal hash depends on the seal")
	}
	if signer, err := JolteonSigner(h); err != nil || signer != s.addrs[0] {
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
		if signer, _ := JolteonSigner(c); signer == s.addrs[0] {
			t.Errorf("a header with another %s has the signer", name)
		}
	}
	if h.Hash() == (&Header{}).Hash() {
		t.Fatal("hash")
	}
	if _, err := JolteonSigner(&Header{Number: big.NewInt(1)}); err == nil {
		t.Error("a header with no extra has a signer")
	}
}

// The BLS form is optional trailing fields: a certificate without them encodes as before (the golden vectors hold), the
// form with them round-trips, and an empty slice is not the same as none (it encodes one byte more), which is why the
// form with signatures requires them to be nil.
func TestJolteonBLSFieldsEncoding(t *testing.T) {
	plain := &JolteonQC{Round: 3, Hash: common.HexToHash("0x01"), Sigs: [][]byte{{1, 2, 3}}}
	enc, err := rlp.EncodeToBytes(plain)
	if err != nil {
		t.Fatal(err)
	}
	old, err := rlp.EncodeToBytes(&struct {
		Round uint64
		Hash  common.Hash
		Sigs  [][]byte
	}{3, common.HexToHash("0x01"), [][]byte{{1, 2, 3}}})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(enc, old) {
		t.Fatal("a QC without the BLS fields does not encode as the QC of the release before")
	}
	var back JolteonQC
	if err := rlp.DecodeBytes(old, &back); err != nil || back.Agg != nil || back.Signers != nil {
		t.Fatalf("the old encoding does not decode to nil fields: %v", err)
	}
	// the form with an aggregate
	agg := &JolteonQC{Round: 3, Hash: common.HexToHash("0x01"), Agg: bytes.Repeat([]byte{7}, 96), Signers: []byte{0x0b}}
	enc, err = rlp.EncodeToBytes(agg)
	if err != nil {
		t.Fatal(err)
	}
	var again JolteonQC
	if err := rlp.DecodeBytes(enc, &again); err != nil || !reflect.DeepEqual(agg.Agg, again.Agg) || !reflect.DeepEqual(agg.Signers, again.Signers) || !again.HasBLS() {
		t.Fatalf("the form with an aggregate does not round-trip: %v", err)
	}
	if again.Verify([]common.Address{{1}, {2}, {3}, {4}}) == nil {
		t.Fatal("the check of signatures accepts an aggregate")
	}
	// an empty slice is a second encoding of the form with signatures: it decodes non-nil, and the check refuses it
	empty := &JolteonQC{Round: 3, Hash: common.HexToHash("0x01"), Sigs: [][]byte{{1, 2, 3}}, Agg: []byte{}, Signers: []byte{}}
	enc2, err := rlp.EncodeToBytes(empty)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(enc2, old) {
		t.Fatal("an empty slice encodes as none")
	}
	var dec JolteonQC
	if err := rlp.DecodeBytes(enc2, &dec); err != nil {
		t.Fatal(err)
	}
	if dec.Agg == nil || dec.Signers == nil {
		t.Fatal("an empty slice decodes to nil: the second encoding would be accepted")
	}
	if dec.Verify([]common.Address{{1}, {2}, {3}, {4}}) == nil {
		t.Fatal("the check of signatures accepts the second encoding of a QC")
	}
	// a TC
	tc := &JolteonTC{Round: 9, HighQC: agg, Groups: []JolteonTimeoutGroup{{HighQCRound: 3, Agg: []byte{1}, Signers: []byte{3}}, {HighQCRound: 5, Agg: []byte{2}, Signers: []byte{4}}}}
	if tc.MaxHighQCRound() != 5 {
		t.Fatalf("the highest QC round of the groups is %d, not 5", tc.MaxHighQCRound())
	}
	enc, err = rlp.EncodeToBytes(tc)
	if err != nil {
		t.Fatal(err)
	}
	var tcBack JolteonTC
	if err := rlp.DecodeBytes(enc, &tcBack); err != nil || !reflect.DeepEqual(tc.Groups, tcBack.Groups) {
		t.Fatalf("a TC with groups does not round-trip: %v", err)
	}
	if tcBack.Verify([]common.Address{{1}, {2}, {3}, {4}}, common.Hash{}) == nil {
		t.Fatal("the check of signatures accepts groups")
	}
	// the genesis QC is not one with junk
	g := &JolteonQC{Hash: common.HexToHash("0x02"), Agg: []byte{1}}
	if g.IsGenesis(common.HexToHash("0x02")) {
		t.Fatal("a genesis QC with an aggregate is the genesis QC")
	}
}
