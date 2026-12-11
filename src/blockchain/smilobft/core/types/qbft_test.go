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
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
)

func qbftHeader(t *testing.T, extra *QBFTExtra) *Header {
	t.Helper()
	h := &Header{Number: big.NewInt(7), Difficulty: big.NewInt(1), MixDigest: QBFTDigest, Coinbase: common.Address{1}, Time: 99}
	if err := SetQBFTExtra(h, extra); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestQBFTExtraRoundTrip(t *testing.T) {
	vote := &ValidatorVote{RecipientAddress: common.Address{5}, VoteType: QBFTAuthVote}
	for name, in := range map[string]*QBFTExtra{
		"empty":      {Validators: []common.Address{}, CommittedSeal: [][]byte{}},
		"validators": {Validators: []common.Address{{1}, {2}, {3}}, CommittedSeal: [][]byte{}},
		"vote":       {Validators: []common.Address{{1}}, Vote: vote, CommittedSeal: [][]byte{}},
		"sealed":     {Validators: []common.Address{{1}}, Round: 4, CommittedSeal: [][]byte{bytes.Repeat([]byte{7}, 65), bytes.Repeat([]byte{8}, 65)}},
	} {
		t.Run(name, func(t *testing.T) {
			h := qbftHeader(t, in)
			if len(h.Extra) < BFTExtraVanity {
				t.Fatal("no vanity")
			}
			out, err := ExtractQBFTExtra(h)
			if err != nil {
				t.Fatal(err)
			}
			if len(out.Validators) != len(in.Validators) || out.Round != in.Round || len(out.CommittedSeal) != len(in.CommittedSeal) {
				t.Fatalf("got %+v, want %+v", out, in)
			}
			if (out.Vote == nil) != (in.Vote == nil) || (in.Vote != nil && *out.Vote != *in.Vote) {
				t.Fatalf("vote %+v, want %+v", out.Vote, in.Vote)
			}
		})
	}
}

func TestQBFTExtraRefusesWhatIsNotAnExtra(t *testing.T) {
	if _, err := ExtractQBFTExtra(&Header{Extra: []byte{1, 2, 3}}); !errors.Is(err, ErrInvalidQBFTExtra) {
		t.Fatalf("short extra: %v", err)
	}
	if _, err := ExtractQBFTExtra(&Header{Extra: append(make([]byte, BFTExtraVanity), 0xff, 0xff)}); err == nil {
		t.Fatal("garbage behind the vanity")
	}
	// the extra data of the other BFT engines is another list
	h := &Header{}
	payload, _ := rlp.EncodeToBytes(&BFTExtra{Validators: []common.Address{{1}}, Seal: []byte{1}, CommittedSeal: [][]byte{}})
	h.Extra = append(make([]byte, BFTExtraVanity), payload...)
	if _, err := ExtractQBFTExtra(h); err == nil {
		t.Fatal("the extra data of istanbul was read as QBFT")
	}
}

// The hash of a QBFT block does not move with the committed seals or the round, the hash of the seals does move with
// the round, and the hash of the header changes with any other field.
func TestQBFTHashes(t *testing.T) {
	base := &QBFTExtra{Validators: []common.Address{{1}, {2}}, CommittedSeal: [][]byte{}}
	h := qbftHeader(t, base)
	want := h.Hash()
	if want == (common.Hash{}) {
		t.Fatal("zero hash")
	}
	if QBFTFilteredHeader(h).Hash() == (common.Hash{}) {
		t.Fatal("zero hash of the filtered header")
	}

	sealed := qbftHeader(t, &QBFTExtra{Validators: base.Validators, Round: 9, CommittedSeal: [][]byte{bytes.Repeat([]byte{1}, 65)}})
	if got := sealed.Hash(); got != want {
		t.Fatalf("seals and round changed the hash of the block: %v != %v", got, want)
	}
	// ... they are not the hash of the plain header
	if rlpHash(sealed) == want {
		t.Fatal("the hash of a QBFT header is the plain hash")
	}

	seen := map[common.Hash]uint32{}
	for round := uint32(0); round < 5; round++ {
		s := sealed.QBFTHashWithRoundNumber(round)
		if prev, dup := seen[s]; dup {
			t.Fatalf("rounds %d and %d have the same seal hash", prev, round)
		}
		seen[s] = round
	}
	// the seal hash of round 0 is the hash of the block: the block of a round which is committed straight away
	if sealed.QBFTHashWithRoundNumber(0) != want {
		t.Fatal("the seal hash of round 0 differs from the hash of the block")
	}

	for name, mutate := range map[string]func(*Header){
		"coinbase":   func(h *Header) { h.Coinbase = common.Address{2} },
		"number":     func(h *Header) { h.Number = big.NewInt(8) },
		"time":       func(h *Header) { h.Time++ },
		"validators": func(h *Header) { setQBFT(t, h, func(e *QBFTExtra) { e.Validators = e.Validators[:1] }) },
		"vote":       func(h *Header) { setQBFT(t, h, func(e *QBFTExtra) { e.Vote = &ValidatorVote{VoteType: QBFTDropVote} }) },
	} {
		other := CopyHeader(h)
		mutate(other)
		if other.Hash() == want {
			t.Errorf("the hash does not depend on the %s", name)
		}
	}

	// a header whose extra data is not a QBFT extra still has a hash (the plain one)
	broken := &Header{Number: big.NewInt(1), MixDigest: QBFTDigest, Extra: []byte{1}}
	if broken.Hash() != rlpHash(broken) {
		t.Fatal("the hash of a header without extra data")
	}
	if broken.QBFTHashWithRoundNumber(1) != (common.Hash{}) {
		t.Fatal("a seal hash for a header without extra data")
	}
}

func setQBFT(t *testing.T, h *Header, f func(*QBFTExtra)) {
	e, err := ExtractQBFTExtra(h)
	if err != nil {
		t.Fatal(err)
	}
	f(e)
	if err := SetQBFTExtra(h, e); err != nil {
		t.Fatal(err)
	}
}

// The headers of the other engines keep their hash: the QBFT digest is the only one which takes the QBFT branch.
func TestQBFTDigestIsTheOnlyQBFTBranch(t *testing.T) {
	h := &Header{Number: big.NewInt(1), Difficulty: big.NewInt(1), Extra: make([]byte, 40)}
	if h.Hash() != rlpHash(h) {
		t.Fatal("a plain header was hashed as a QBFT one")
	}
	for _, d := range []common.Hash{BFTDigest, TendermintDigest, SportDigest} {
		if d == QBFTDigest {
			t.Fatalf("the digest %v is the QBFT digest", d)
		}
	}
}

func TestQBFTSealAddresses(t *testing.T) {
	h := qbftHeader(t, &QBFTExtra{Validators: []common.Address{{1}}, CommittedSeal: [][]byte{{1, 2, 3}}})
	if _, err := QBFTAddressesOfSeals(h); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("a short seal: %v", err)
	}
	if _, err := QBFTAddressesOfSeals(&Header{Extra: []byte{1}}); err == nil {
		t.Fatal("no extra")
	}
}
