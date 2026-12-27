package types

import (
	"bytes"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
)

// oldMonadExtra is MonadExtra before the vote fields: a chain without votes must encode as it did.
type oldMonadExtra struct {
	BlockView uint64
	QC        *MonadQC `rlp:"nil"`
	Seal      []byte
}

func monadVoteHeader(t *testing.T, e *MonadExtra) *Header {
	t.Helper()
	h := &Header{}
	if err := SetMonadExtra(h, e); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestMonadExtraWithoutVotesEncodesAsBefore(t *testing.T) {
	qc := &MonadQC{View: 3, BlockHash: common.Hash{1}, Sigs: [][]byte{{1, 2}, {3}}}
	bls := &MonadQC{View: 3, BlockHash: common.Hash{1}, Agg: bytes.Repeat([]byte{7}, 96), Signers: []byte{0x0f}}
	for _, e := range []*MonadExtra{
		{BlockView: 1, Seal: []byte{9}},
		{BlockView: 7, QC: qc, Seal: bytes.Repeat([]byte{1}, 65)},
		{BlockView: 7, QC: bls, Seal: bytes.Repeat([]byte{1}, 65)},
		{BlockView: 9, QC: &MonadQC{View: 8, BlockHash: common.Hash{2}}, Seal: []byte{5}},
	} {
		got, err := rlp.EncodeToBytes(e)
		if err != nil {
			t.Fatal(err)
		}
		want, err := rlp.EncodeToBytes(&oldMonadExtra{e.BlockView, e.QC, e.Seal})
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("a header without votes encodes differently:\n%x\n%x", got, want)
		}
		// and the old bytes decode into the new struct
		var back MonadExtra
		if err := rlp.DecodeBytes(want, &back); err != nil {
			t.Fatalf("the old encoding does not decode: %v", err)
		}
		if back.HasVoteFields() {
			t.Fatalf("vote fields from nowhere: %+v", back)
		}
	}
}

func TestMonadExtraVoteFieldsRoundTrip(t *testing.T) {
	a, b := common.Address{1}, common.Address{2}
	qc := &MonadQC{View: 4, BlockHash: common.Hash{1}, Sigs: [][]byte{{1}}}
	cases := map[string]*MonadExtra{
		"vote":                {BlockView: 5, QC: qc, Seal: []byte{1}, Vote: &ValidatorVote{RecipientAddress: a, VoteType: QBFTAuthVote}},
		"vote with a key":     {BlockView: 5, QC: qc, Seal: []byte{1}, Vote: &ValidatorVote{RecipientAddress: a, VoteType: QBFTAuthVote}, Key: bytes.Repeat([]byte{4}, 48), Proof: bytes.Repeat([]byte{5}, 96)},
		"drop":                {BlockView: 5, QC: qc, Seal: []byte{1}, Vote: &ValidatorVote{RecipientAddress: b, VoteType: QBFTDropVote}},
		"checkpoint":          {BlockView: 5, QC: qc, Seal: []byte{1}, Checkpoint: &JolteonCheckpoint{Validators: []common.Address{a, b}}},
		"checkpoint, keyed":   {BlockView: 5, QC: qc, Seal: []byte{1}, Checkpoint: &JolteonCheckpoint{Validators: []common.Address{a, b}, Keys: [][]byte{{1}, {2}}, Committed: 9}},
		"checkpoint, pending": {BlockView: 5, QC: qc, Seal: []byte{1}, Checkpoint: &JolteonCheckpoint{Validators: []common.Address{a, b}, Effective: []common.Address{a}, PendAt: 16, Committed: 15}},
	}
	for name, e := range cases {
		h := monadVoteHeader(t, e)
		got, err := CanonicalMonadExtra(h)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if (got.Vote == nil) != (e.Vote == nil) || (e.Vote != nil && *got.Vote != *e.Vote) {
			t.Fatalf("%s: the vote did not survive: %+v", name, got.Vote)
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
		// the view of the votes has what jvals reads, its round is the view of the QC the header carries, and nothing of the certificates
		v := got.VotesView()
		if v.Round != qc.View || v.Round == got.BlockView || v.Vote != got.Vote || !bytes.Equal(v.Key, got.Key) || !bytes.Equal(v.Proof, got.Proof) || v.Checkpoint != got.Checkpoint || v.QC != nil || v.TC != nil {
			t.Fatalf("%s: the view differs: %+v", name, v)
		}
	}
	if (&MonadExtra{BlockView: 1, Seal: []byte{1}}).HasVoteFields() {
		t.Fatal("a plain extra has vote fields")
	}
	if r := (&MonadExtra{BlockView: 1}).VotesView().Round; r != 0 {
		t.Fatalf("an extra without a QC has round %d", r)
	}
}

// A trailing item which decodes to nothing must not make a second header for one signature. With the vote fields optional the decoder
// takes it now (it is an empty Vote), so the canonical check is the only thing which refuses it.
func TestCanonicalMonadExtraRefusesTrailingEmpty(t *testing.T) {
	qc := &MonadQC{View: 4, BlockHash: common.Hash{1}, Sigs: [][]byte{{1}}}
	plain := monadVoteHeader(t, &MonadExtra{BlockView: 5, QC: qc, Seal: []byte{1, 2}})
	if _, err := CanonicalMonadExtra(plain); err != nil {
		t.Fatal(err)
	}
	payload := plain.Extra[BFTExtraVanity:]
	refused := 0
	for name, tail := range map[string][]byte{"empty string": {0x80}, "empty list": {0xc0}} {
		content, _, err := rlp.SplitList(payload)
		if err != nil {
			t.Fatal(err)
		}
		inner := append(append([]byte{}, content...), tail...)
		h := &Header{Extra: append(append([]byte{}, plain.Extra[:BFTExtraVanity]...), listOf(inner)...)}
		if _, err := ExtractMonadExtra(h); err != nil {
			t.Logf("%s: not even decoded (%v): fine", name, err)
			continue
		}
		if _, err := CanonicalMonadExtra(h); err == nil {
			t.Fatalf("%s: a second encoding of the same extra was accepted", name)
		}
		a, _ := MonadSealHash(plain)
		b, _ := MonadSealHash(h)
		if a != b {
			t.Fatalf("%s: the seal hash differs, so this test does not show the problem", name)
		}
		refused++
	}
	if refused == 0 {
		t.Fatal("the decoder refuses a trailing empty item by itself: the canonical check is not what this test shows")
	}
}

// The seal covers the vote fields: another vote is another seal hash.
func TestMonadSealHashCoversTheVote(t *testing.T) {
	a := common.Address{1}
	qc := &MonadQC{View: 4, BlockHash: common.Hash{1}, Sigs: [][]byte{{1}}}
	base := &MonadExtra{BlockView: 5, QC: qc, Seal: []byte{1}}
	with := &MonadExtra{BlockView: 5, QC: qc, Seal: []byte{1}, Vote: &ValidatorVote{RecipientAddress: a, VoteType: QBFTAuthVote}}
	checkpoint := &MonadExtra{BlockView: 5, QC: qc, Seal: []byte{1}, Checkpoint: &JolteonCheckpoint{Validators: []common.Address{a}}}
	seen := map[common.Hash]string{}
	for name, e := range map[string]*MonadExtra{"plain": base, "vote": with, "checkpoint": checkpoint} {
		s, err := MonadSealHash(monadVoteHeader(t, e))
		if err != nil {
			t.Fatal(err)
		}
		if other, dup := seen[s]; dup {
			t.Fatalf("%s and %s have one seal hash", name, other)
		}
		seen[s] = name
	}
}
