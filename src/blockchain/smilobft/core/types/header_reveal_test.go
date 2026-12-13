package types

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

func revealHeader(digest bool) *Header {
	h := tendermintTestHeader()
	if digest {
		h.MixDigest = ZBFTDigest
	}
	return h
}

// A header with no reveal encodes as it did before the field existed (the golden test pins the bytes); with one, it round trips through
// the RLP, the JSON and the copy, and the reveal is part of the hash (the proposer's seal and the votes cover it).
func TestHeaderRevealRoundTrip(t *testing.T) {
	plain := revealHeader(true)
	withReveal := revealHeader(true)
	plain.ProposerSeal = bytes.Repeat([]byte{1}, 65)
	withReveal.ProposerSeal = plain.ProposerSeal
	sig := bytes.Repeat([]byte{7}, blst.BLSSignatureLength)
	withReveal.Reveal = &Reveal{Index: 5, Sig: sig}

	pe, err := rlp.EncodeToBytes(plain)
	if err != nil {
		t.Fatal(err)
	}
	we, err := rlp.EncodeToBytes(withReveal)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(pe, we) {
		t.Fatal("the reveal is not in the encoding")
	}
	if plain.Hash() == withReveal.Hash() {
		t.Fatal("the reveal is not in the hash")
	}
	if SigHash(plain) == SigHash(withReveal) {
		t.Fatal("the reveal is not in what the proposer signs")
	}
	var back Header
	if err := rlp.DecodeBytes(we, &back); err != nil {
		t.Fatal(err)
	}
	if back.Reveal == nil || back.Reveal.Index != 5 || !bytes.Equal(back.Reveal.Sig, sig) {
		t.Fatalf("the reveal did not come back: %+v", back.Reveal)
	}
	var none Header
	if err := rlp.DecodeBytes(pe, &none); err != nil {
		t.Fatal(err)
	}
	if none.Reveal != nil {
		t.Fatal("a header with no reveal decoded with one")
	}
	// the JSON of the RPC
	js, err := json.Marshal(withReveal)
	if err != nil {
		t.Fatal(err)
	}
	var fromJSON Header
	if err := json.Unmarshal(js, &fromJSON); err != nil {
		t.Fatal(err)
	}
	if fromJSON.Reveal == nil || fromJSON.Reveal.Index != 5 || !bytes.Equal(fromJSON.Reveal.Sig, sig) {
		t.Fatalf("the reveal did not come back from the JSON: %s", js)
	}
	js, _ = json.Marshal(plain)
	if bytes.Contains(js, []byte("reveal")) {
		t.Fatalf("a header with no reveal has the field in its JSON: %s", js)
	}
	// the copy does not share the reveal
	cp := CopyHeader(withReveal)
	cp.Reveal.Sig[0] = 9
	if withReveal.Reveal.Sig[0] != 7 {
		t.Fatal("CopyHeader shares the signature of the reveal")
	}
	if CopyHeader(plain).Reveal != nil {
		t.Fatal("the copy of a header with no reveal has one")
	}
}

// The signature of a reveal has the length of a BLS signature, or the header is not decoded.
func TestHeaderRevealLength(t *testing.T) {
	h := revealHeader(true)
	h.ProposerSeal = bytes.Repeat([]byte{1}, 65)
	h.Reveal = &Reveal{Index: 1, Sig: []byte{1, 2, 3}}
	raw, err := rlp.EncodeToBytes(h)
	if err != nil {
		t.Fatal(err)
	}
	var back Header
	if err := rlp.DecodeBytes(raw, &back); err == nil {
		t.Fatal("a reveal of 3 bytes was accepted")
	}
}

// A reveal belongs to a ZBFT header only: a header of another Tendermint form (Autonity's chains, whose nodes of an earlier release cannot
// decode the field) which has one is refused when it is decoded.
func TestHeaderRevealRefusedOnAnotherDigest(t *testing.T) {
	h := revealHeader(false) // the digest of the Tendermint chains
	h.ProposerSeal = bytes.Repeat([]byte{1}, 65)
	h.Reveal = &Reveal{Index: 1, Sig: bytes.Repeat([]byte{1}, blst.BLSSignatureLength)}
	raw, err := rlp.EncodeToBytes(h)
	if err != nil {
		t.Fatal(err)
	}
	var back Header
	if err := rlp.DecodeBytes(raw, &back); err == nil {
		t.Fatal("a Tendermint header with a reveal was decoded")
	}
	h.Reveal = nil
	raw, _ = rlp.EncodeToBytes(h)
	if err := rlp.DecodeBytes(raw, &back); err != nil {
		t.Fatalf("a Tendermint header with none: %v", err)
	}
}

// The Tendermint digest of Autonity chains has the same header: its goldens do not move with the field (see header_golden_test.go).
func TestHeaderRevealOnlyForTheTendermintForm(t *testing.T) {
	h := revealHeader(false)
	h.MixDigest = SportDigest
	h.Reveal = &Reveal{Index: 1, Sig: bytes.Repeat([]byte{1}, blst.BLSSignatureLength)}
	a, err := rlp.EncodeToBytes(h)
	if err != nil {
		t.Fatal(err)
	}
	h.Reveal = nil
	b, err := rlp.EncodeToBytes(h)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a, b) {
		t.Fatal("a header of another engine encodes the reveal")
	}
}
