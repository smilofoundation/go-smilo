package types

import (
	"bytes"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
)

// oldJolteonExtra is JolteonExtra before the vote fields: a chain without votes must encode as it did.
type oldJolteonExtra struct {
	Round uint64
	QC    *JolteonQC `rlp:"nil"`
	TC    *JolteonTC `rlp:"nil"`
	Seal  []byte
}

func voteHeader(t *testing.T, e *JolteonExtra) *Header {
	t.Helper()
	h := &Header{}
	if err := SetJolteonExtra(h, e); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestJolteonExtraWithoutVotesEncodesAsBefore(t *testing.T) {
	qc := &JolteonQC{Round: 3, Hash: common.Hash{1}, Sigs: [][]byte{{1, 2}, {3}}}
	for _, e := range []*JolteonExtra{
		{Round: 1, Seal: []byte{9}},
		{Round: 7, QC: qc, Seal: bytes.Repeat([]byte{1}, 65)},
		{Round: 7, QC: qc, TC: &JolteonTC{Round: 6, HighQC: qc}, Seal: []byte{5}},
	} {
		got, err := rlp.EncodeToBytes(e)
		if err != nil {
			t.Fatal(err)
		}
		want, err := rlp.EncodeToBytes(&oldJolteonExtra{e.Round, e.QC, e.TC, e.Seal})
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("a header without votes encodes differently:\n%x\n%x", got, want)
		}
	}
}

func TestJolteonExtraVoteFieldsRoundTrip(t *testing.T) {
	a, b := common.Address{1}, common.Address{2}
	cases := map[string]*JolteonExtra{
		"vote":                {Round: 2, Seal: []byte{1}, Vote: &ValidatorVote{RecipientAddress: a, VoteType: QBFTAuthVote}},
		"vote with a key":     {Round: 2, Seal: []byte{1}, Vote: &ValidatorVote{RecipientAddress: a, VoteType: QBFTAuthVote}, Key: bytes.Repeat([]byte{4}, 48), Proof: bytes.Repeat([]byte{5}, 96)},
		"drop":                {Round: 2, Seal: []byte{1}, Vote: &ValidatorVote{RecipientAddress: b, VoteType: QBFTDropVote}},
		"checkpoint":          {Round: 2, Seal: []byte{1}, Checkpoint: &JolteonCheckpoint{Validators: []common.Address{a, b}}},
		"checkpoint, keyed":   {Round: 2, Seal: []byte{1}, Checkpoint: &JolteonCheckpoint{Validators: []common.Address{a, b}, Keys: [][]byte{{1}, {2}}, Committed: 9}},
		"checkpoint, pending": {Round: 2, Seal: []byte{1}, Checkpoint: &JolteonCheckpoint{Validators: []common.Address{a, b}, Effective: []common.Address{a}, PendAt: 16, Committed: 15}},
	}
	for name, e := range cases {
		h := voteHeader(t, e)
		got, err := CanonicalJolteonExtra(h)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if (got.Vote == nil) != (e.Vote == nil) {
			t.Fatalf("%s: the vote did not survive (a checkpoint has none): %+v", name, got.Vote)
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
	}
	if (&JolteonExtra{Round: 1, Seal: []byte{1}}).HasVoteFields() {
		t.Fatal("a plain extra has vote fields")
	}
}

// A trailing byte which decodes to nothing must not make a second header for one signature.
func TestCanonicalJolteonExtraRefusesTrailingEmpty(t *testing.T) {
	plain := voteHeader(t, &JolteonExtra{Round: 5, Seal: []byte{1, 2}})
	if _, err := CanonicalJolteonExtra(plain); err != nil {
		t.Fatal(err)
	}
	payload := plain.Extra[BFTExtraVanity:]
	for name, tail := range map[string][]byte{"empty string": {0x80}, "empty list": {0xc0}} {
		// append the tail to the payload and fix the list header
		var inner []byte
		content, _, err := rlp.SplitList(payload)
		if err != nil {
			t.Fatal(err)
		}
		inner = append(append([]byte{}, content...), tail...)
		h := &Header{Extra: append(append([]byte{}, plain.Extra[:BFTExtraVanity]...), listOf(inner)...)}
		if _, err := ExtractJolteonExtra(h); err != nil {
			t.Logf("%s: not even decoded (%v): fine", name, err)
			continue
		}
		if _, err := CanonicalJolteonExtra(h); err == nil {
			t.Fatalf("%s: a second encoding of the same extra was accepted", name)
		}
		a, _ := JolteonSealHash(plain)
		b, _ := JolteonSealHash(h)
		if a != b {
			t.Fatalf("%s: the seal hash differs, so this test does not show the problem", name)
		}
	}
}

// listOf is the RLP list of the already encoded items.
func listOf(items []byte) []byte {
	n := len(items)
	if n < 56 {
		return append([]byte{0xc0 + byte(n)}, items...)
	}
	var l []byte
	for x := n; x > 0; x >>= 8 {
		l = append([]byte{byte(x)}, l...)
	}
	return append(append([]byte{0xf7 + byte(len(l))}, l...), items...)
}
