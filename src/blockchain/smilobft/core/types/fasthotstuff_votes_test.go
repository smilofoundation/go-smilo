package types

import (
	"bytes"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
)

// oldFastHotStuffExtra is FastHotStuffExtra before the vote fields: a chain without votes must encode as it did.
type oldFastHotStuffExtra struct {
	Round uint64
	QC    *FastHotStuffQC `rlp:"nil"`
	TC    *FastHotStuffTC `rlp:"nil"`
	Seal  []byte
}

func fastVoteHeader(t *testing.T, e *FastHotStuffExtra) *Header {
	t.Helper()
	h := &Header{}
	if err := SetFastHotStuffExtra(h, e); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestFastHotStuffExtraWithoutVotesEncodesAsBefore(t *testing.T) {
	qc := &FastHotStuffQC{Round: 3, Hash: common.Hash{1}, Sigs: [][]byte{{1, 2}, {3}}}
	bls := &FastHotStuffQC{Round: 3, Hash: common.Hash{1}, Agg: bytes.Repeat([]byte{7}, 96), Signers: []byte{0x0f}}
	for _, e := range []*FastHotStuffExtra{
		{Round: 1, Seal: []byte{9}},
		{Round: 7, QC: qc, Seal: bytes.Repeat([]byte{1}, 65)},
		{Round: 7, QC: bls, Seal: bytes.Repeat([]byte{1}, 65)},
		{Round: 7, QC: qc, TC: &FastHotStuffTC{Round: 6, HighQC: qc}, Seal: []byte{5}},
		// an AggQC with its timeouts (the form with signatures), and one with groups of an aggregate (the BLS form): nested certificates
		{Round: 7, QC: qc, TC: &FastHotStuffTC{Round: 6, HighQC: qc, Entries: []FastHotStuffTimeout{{HighQCRound: 3, Sig: []byte{1, 2}}, {HighQCRound: 2, Sig: []byte{3}}}}, Seal: []byte{5}},
		{Round: 7, QC: &FastHotStuffQC{Round: 3, Hash: common.Hash{1}, Agg: []byte{1, 2}, Signers: []byte{7}}, TC: &FastHotStuffTC{Round: 6,
			HighQC: &FastHotStuffQC{Round: 3, Hash: common.Hash{1}, Agg: []byte{1}, Signers: []byte{3}}, Groups: []FastHotStuffTimeoutGroup{{HighQCRound: 3, Agg: []byte{1}, Signers: []byte{3}}, {HighQCRound: 2, Agg: []byte{2}, Signers: []byte{4}}}}, Seal: []byte{5}},
	} {
		got, err := rlp.EncodeToBytes(e)
		if err != nil {
			t.Fatal(err)
		}
		want, err := rlp.EncodeToBytes(&oldFastHotStuffExtra{e.Round, e.QC, e.TC, e.Seal})
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("a header without votes encodes differently:\n%x\n%x", got, want)
		}
	}
}

func TestFastHotStuffExtraVoteFieldsRoundTrip(t *testing.T) {
	a, b := common.Address{1}, common.Address{2}
	cases := map[string]*FastHotStuffExtra{
		"vote":                {Round: 2, Seal: []byte{1}, Vote: &ValidatorVote{RecipientAddress: a, VoteType: QBFTAuthVote}},
		"vote with a key":     {Round: 2, Seal: []byte{1}, Vote: &ValidatorVote{RecipientAddress: a, VoteType: QBFTAuthVote}, Key: bytes.Repeat([]byte{4}, 48), Proof: bytes.Repeat([]byte{5}, 96)},
		"drop":                {Round: 2, Seal: []byte{1}, Vote: &ValidatorVote{RecipientAddress: b, VoteType: QBFTDropVote}},
		"checkpoint":          {Round: 2, Seal: []byte{1}, Checkpoint: &JolteonCheckpoint{Validators: []common.Address{a, b}}},
		"checkpoint, keyed":   {Round: 2, Seal: []byte{1}, Checkpoint: &JolteonCheckpoint{Validators: []common.Address{a, b}, Keys: [][]byte{{1}, {2}}, Committed: 9}},
		"checkpoint, pending": {Round: 2, Seal: []byte{1}, Checkpoint: &JolteonCheckpoint{Validators: []common.Address{a, b}, Effective: []common.Address{a}, PendAt: 16, Committed: 15}},
	}
	for name, e := range cases {
		h := fastVoteHeader(t, e)
		got, err := CanonicalFastHotStuffExtra(h)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if (got.Vote == nil) != (e.Vote == nil) {
			t.Fatalf("%s: the vote did not survive: %+v", name, got.Vote)
		}
		if e.Vote != nil && *got.Vote != *e.Vote {
			t.Fatalf("%s: vote %+v", name, got.Vote)
		}
		if !bytes.Equal(got.Key, e.Key) || !bytes.Equal(got.Proof, e.Proof) || (got.Checkpoint == nil) != (e.Checkpoint == nil) {
			t.Fatalf("%s: fields changed: %+v", name, got)
		}
		if e.Checkpoint != nil {
			g, w := got.Checkpoint, e.Checkpoint
			if len(g.Validators) != len(w.Validators) || len(g.Keys) != len(w.Keys) || len(g.Effective) != len(w.Effective) || g.PendAt != w.PendAt || g.Committed != w.Committed {
				t.Fatalf("%s: the checkpoint changed: %+v", name, g)
			}
		}
		if !got.HasVoteFields() {
			t.Fatalf("%s: HasVoteFields is false", name)
		}
		// the view of the votes has what jvals reads, and nothing of the certificates
		v := got.VotesView()
		if v.Round != got.Round || v.Vote != got.Vote || !bytes.Equal(v.Key, got.Key) || !bytes.Equal(v.Proof, got.Proof) || v.Checkpoint != got.Checkpoint || v.QC != nil || v.TC != nil {
			t.Fatalf("%s: the view differs: %+v", name, v)
		}
	}
	if (&FastHotStuffExtra{Round: 1, Seal: []byte{1}}).HasVoteFields() {
		t.Fatal("a plain extra has vote fields")
	}
}

// A trailing byte which decodes to nothing must not make a second header for one signature.
func TestCanonicalFastHotStuffExtraRefusesTrailingEmpty(t *testing.T) {
	plain := fastVoteHeader(t, &FastHotStuffExtra{Round: 5, Seal: []byte{1, 2}})
	if _, err := CanonicalFastHotStuffExtra(plain); err != nil {
		t.Fatal(err)
	}
	payload := plain.Extra[BFTExtraVanity:]
	for name, tail := range map[string][]byte{"empty string": {0x80}, "empty list": {0xc0}} {
		content, _, err := rlp.SplitList(payload)
		if err != nil {
			t.Fatal(err)
		}
		inner := append(append([]byte{}, content...), tail...)
		h := &Header{Extra: append(append([]byte{}, plain.Extra[:BFTExtraVanity]...), listOf(inner)...)}
		if _, err := ExtractFastHotStuffExtra(h); err != nil {
			t.Logf("%s: not even decoded (%v): fine", name, err)
			continue
		}
		if _, err := CanonicalFastHotStuffExtra(h); err == nil {
			t.Fatalf("%s: a second encoding of the same extra was accepted", name)
		}
		a, _ := FastHotStuffSealHash(plain)
		b, _ := FastHotStuffSealHash(h)
		if a != b {
			t.Fatalf("%s: the seal hash differs, so this test does not show the problem", name)
		}
	}
}

// The seal covers the vote fields: another vote is another seal hash.
func TestFastHotStuffSealHashCoversTheVote(t *testing.T) {
	a := common.Address{1}
	base := &FastHotStuffExtra{Round: 2, Seal: []byte{1}}
	with := &FastHotStuffExtra{Round: 2, Seal: []byte{1}, Vote: &ValidatorVote{RecipientAddress: a, VoteType: QBFTAuthVote}}
	h1, h2 := fastVoteHeader(t, base), fastVoteHeader(t, with)
	s1, _ := FastHotStuffSealHash(h1)
	s2, _ := FastHotStuffSealHash(h2)
	if s1 == s2 {
		t.Fatal("the seal hash does not cover the vote")
	}
}

// FuzzFastHotStuffExtra: what a peer sends as the extra data of a header never panics a node, the hashes and the signer of it are
// made without a panic, and what the canonical decoder takes is the one encoding of what it says (so no two byte strings give two
// hashes of one signed header).
func FuzzFastHotStuffExtra(f *testing.F) {
	qc := &FastHotStuffQC{Round: 3, Hash: common.Hash{1}, Sigs: [][]byte{{1, 2}, {3}}}
	for _, e := range []*FastHotStuffExtra{
		{Round: 1, Seal: []byte{9}},
		{Round: 7, QC: qc, Seal: bytes.Repeat([]byte{1}, 65)},
		{Round: 7, QC: qc, TC: &FastHotStuffTC{Round: 6, HighQC: qc}, Seal: []byte{5}},
		{Round: 7, QC: qc, Seal: []byte{5}, Vote: &ValidatorVote{RecipientAddress: common.Address{4}, VoteType: 1}, Key: []byte{1}, Proof: []byte{2}},
		{Round: 8, QC: qc, Seal: []byte{5}, Checkpoint: &JolteonCheckpoint{}},
	} {
		raw, err := rlp.EncodeToBytes(e)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(append(make([]byte, BFTExtraVanity), raw...))
		f.Add(append(append(make([]byte, BFTExtraVanity), raw...), 0x80))
		f.Add(append(append(make([]byte, BFTExtraVanity), raw...), 0xc0))
	}
	f.Fuzz(func(t *testing.T, extra []byte) {
		h := fuzzHeader(FastHotStuffDigest, extra)
		_ = h.Hash()
		_, _ = FastHotStuffSealHash(h)
		_, _ = FastHotStuffSigner(h)
		e, err := CanonicalFastHotStuffExtra(h)
		if err != nil {
			return
		}
		_ = e.HasVoteFields()
		_ = e.VotesView()
		again := fuzzHeader(FastHotStuffDigest, nil)
		if err := SetFastHotStuffExtra(again, e); err != nil {
			t.Fatalf("a decoded extra data does not encode: %v", err)
		}
		if !bytes.Equal(again.Extra[BFTExtraVanity:], h.Extra[BFTExtraVanity:]) { // the vanity is free
			t.Fatalf("the canonical extra data does not encode to itself")
		}
	})
}
