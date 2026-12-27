package types

import (
	"testing"

	"github.com/ethereum/go-ethereum/rlp"
)

// An extra with more items than the engine has without votes is the extra of a chain with votes, whatever the items are: a chain
// without them refuses it. The items "empty vote, empty key" decode and encode again to the same bytes (an empty key which is not nil is
// not a zero value to the encoder), so the check of the canonical encoding does not refuse them; HasVoteFields has to say they are vote
// fields, or a leader could seal several encodings of "no vote" on a chain which has none, and nodes of the release before would refuse
// them.
func TestTrailingItemsAreVoteFields(t *testing.T) {
	type engine struct {
		name      string
		header    func() *Header
		canonical func(*Header) (interface{ HasVoteFields() bool }, error)
	}
	build := func(set func(*Header) error) func() *Header {
		return func() *Header {
			h := &Header{}
			if err := set(h); err != nil {
				t.Fatal(err)
			}
			return h
		}
	}
	for _, e := range []engine{
		{"monadbft", build(func(h *Header) error { return SetMonadExtra(h, &MonadExtra{BlockView: 5, Seal: []byte{1, 2}}) }),
			func(h *Header) (interface{ HasVoteFields() bool }, error) { return CanonicalMonadExtra(h) }},
		{"jolteon", build(func(h *Header) error { return SetJolteonExtra(h, &JolteonExtra{Round: 5, Seal: []byte{1, 2}}) }),
			func(h *Header) (interface{ HasVoteFields() bool }, error) { return CanonicalJolteonExtra(h) }},
		{"fasthotstuff", build(func(h *Header) error { return SetFastHotStuffExtra(h, &FastHotStuffExtra{Round: 5, Seal: []byte{1, 2}}) }),
			func(h *Header) (interface{ HasVoteFields() bool }, error) { return CanonicalFastHotStuffExtra(h) }},
	} {
		plain := e.header()
		if x, err := e.canonical(plain); err != nil || x.HasVoteFields() {
			t.Fatalf("%s: the extra without votes: %v", e.name, err)
		}
		content, _, err := rlp.SplitList(plain.Extra[BFTExtraVanity:])
		if err != nil {
			t.Fatal(err)
		}
		accepted := 0
		for name, tail := range map[string][]byte{
			"empty vote":                         {0xc0},
			"empty vote, empty key":              {0xc0, 0x80},
			"empty vote, key, proof":             {0xc0, 0x80, 0x80},
			"empty vote, key, proof, checkpoint": {0xc0, 0x80, 0x80, 0xc0},
			"empty string":                       {0x80},
		} {
			h := &Header{Extra: append(append([]byte{}, plain.Extra[:BFTExtraVanity]...), listOf(append(append([]byte{}, content...), tail...))...)}
			x, err := e.canonical(h)
			if err != nil {
				continue
			}
			accepted++
			if !x.HasVoteFields() {
				t.Fatalf("%s: %s is a canonical extra with items after the seal which says it has no vote fields", e.name, name)
			}
		}
		if accepted == 0 {
			t.Fatalf("%s: no tail was taken as canonical: this test shows nothing", e.name)
		}
	}
}
