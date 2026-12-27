package types

import (
	"bytes"
	"fmt"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// A trailing item which decodes to something which encodes differently (an empty list for the vote) is a second encoding of one extra: the
// seal hash is made from the decoded fields, so it would be a second header hash for one signature. The plain RLP decoder takes such an
// item now that the vote fields are optional (before them it refused every item after the seal), so the extractor is what keeps the one
// encoding: it refuses an extra which does not encode back to itself, and so do the seal hash and the signer which are made from it.
func TestExtractMonadExtraRefusesWhatEncodesDifferently(t *testing.T) {
	qc := &MonadQC{View: 4, BlockHash: common.Hash{1}, Sigs: [][]byte{{1}}}
	plain := monadVoteHeader(t, &MonadExtra{BlockView: 5, QC: qc, Seal: []byte{1, 2}})
	if _, err := ExtractMonadExtra(plain); err != nil {
		t.Fatal(err)
	}
	content, _, err := rlp.SplitList(plain.Extra[BFTExtraVanity:])
	if err != nil {
		t.Fatal(err)
	}
	second := 0
	for name, tail := range map[string][]byte{
		"empty string":                       {0x80},
		"empty list":                         {0xc0},
		"empty vote, empty key":              {0xc0, 0x80},
		"empty vote, key, proof":             {0xc0, 0x80, 0x80},
		"empty vote, key, proof, checkpoint": {0xc0, 0x80, 0x80, 0xc0},
	} {
		payload := listOf(append(append([]byte{}, content...), tail...))
		h := &Header{Extra: append(append([]byte{}, plain.Extra[:BFTExtraVanity]...), payload...)}
		decoded := new(MonadExtra)
		if rlp.DecodeBytes(payload, decoded) != nil {
			continue // not even decoded: nothing to refuse
		}
		again, err := rlp.EncodeToBytes(decoded)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(again, payload) {
			if _, err := ExtractMonadExtra(h); err != nil {
				t.Fatalf("%s: the one encoding of an extra was refused: %v", name, err)
			}
			continue
		}
		second++
		if _, err := ExtractMonadExtra(h); err == nil {
			t.Fatalf("%s: a second encoding of an extra was accepted", name)
		}
		if _, err := CanonicalMonadExtra(h); err == nil {
			t.Fatalf("%s: a second encoding of an extra was accepted by the canonical extractor", name)
		}
		if _, err := MonadSealHash(h); err == nil {
			t.Fatalf("%s: a seal hash was made of a second encoding", name)
		}
	}
	if second == 0 {
		t.Fatal("the rlp decoder takes no second encoding: this test does not show what the extractor is for")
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

// Golden bytes of the vote fields of the extra data, made when the fields were added and before the engine used them: a vote, a vote with a key
// and its proof, a checkpoint. The layout (a nil vote is an empty list, an absent key and proof are empty strings, only when a later field is
// there) is what every node reads: a change of it is a change of the hash of a block.
func TestMonadExtraVoteFieldsGolden(t *testing.T) {
	qc := &MonadQC{View: 4, BlockHash: common.HexToHash("0xabcdef"), Sigs: [][]byte{{1, 2, 3}}}
	a := common.HexToAddress("0x1111111111111111111111111111111111111111")
	b := common.HexToAddress("0x2222222222222222222222222222222222222222")
	for name, c := range map[string]struct {
		extra *MonadExtra
		want  string
	}{
		"vote": {&MonadExtra{BlockView: 5, QC: qc, Seal: []byte{9, 9}, Vote: &ValidatorVote{RecipientAddress: a, VoteType: QBFTAuthVote}},
			"f84405e704a00000000000000000000000000000000000000000000000000000000000abcdefc483010203820909d794111111111111111111111111111111111111111181ff"},
		"vote with a key": {&MonadExtra{BlockView: 5, QC: qc, Seal: []byte{9, 9}, Vote: &ValidatorVote{RecipientAddress: a, VoteType: QBFTAuthVote}, Key: []byte{7, 7}, Proof: []byte{8}},
			"f84805e704a00000000000000000000000000000000000000000000000000000000000abcdefc483010203820909d794111111111111111111111111111111111111111181ff82070708"},
		"checkpoint": {&MonadExtra{BlockView: 5, QC: qc, Seal: []byte{9, 9}, Checkpoint: &JolteonCheckpoint{Validators: []common.Address{a, b}, Committed: 3}},
			"f86005e704a00000000000000000000000000000000000000000000000000000000000abcdefc483010203820909c08080f0ea941111111111111111111111111111111111111111942222222222222222222222222222222222222222c0c0c08003"},
	} {
		enc, err := rlp.EncodeToBytes(c.extra)
		require.NoError(t, err, name)
		assert.Equal(t, c.want, fmt.Sprintf("%x", enc), name)
		var back MonadExtra
		require.NoError(t, rlp.DecodeBytes(enc, &back), name)
		again, err := rlp.EncodeToBytes(&back)
		require.NoError(t, err, name)
		assert.Equal(t, enc, again, name)
	}
}
