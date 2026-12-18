package backend

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus"
	hsCore "go-smilo/src/blockchain/smilobft/consensus/hotstuff/core"
)

// The evidence is kept once, in the database, with a limit in all and one for each validator.
func TestEvidenceStore(t *testing.T) {
	c := newChain(t, 4)
	api := &API{chain: consensus.ToChainReader(c.chain), hotstuff: c.engine}
	get := func() []*hsCore.Evidence {
		t.Helper()
		all, err := api.GetEvidence()
		if err != nil {
			t.Fatal(err)
		}
		return all
	}
	if all := get(); all == nil || len(all) != 0 {
		t.Fatalf("an empty store: %v", all)
	}
	of := func(validator byte, view uint64) *hsCore.Evidence {
		return &hsCore.Evidence{Kind: hsCore.EvidenceVote, Number: 7, View: view, Phase: 1,
			Validators: []common.Address{{validator}}, Digests: [2]common.Hash{{1}, {2}}}
	}
	c.engine.Evidence(of(1, 0))
	c.engine.Evidence(of(1, 0))
	if all := get(); len(all) != 1 || all[0].Number != 7 || all[0].Digests[1] != (common.Hash{2}) {
		t.Fatalf("the same twice: %d", len(get()))
	}
	// one validator fills its share and no more: the evidence against another stays
	c.engine.Evidence(of(2, 0))
	for view := uint64(1); view <= maxEvidencePerValidator+3; view++ {
		c.engine.Evidence(of(1, view))
	}
	all := get()
	if len(all) != maxEvidencePerValidator+1 || all[0].Validators[0] != (common.Address{2}) || all[1].View != 4 || all[len(all)-1].View != maxEvidencePerValidator+3 {
		t.Fatalf("%d kept, the first of %x, then view %d", len(all), all[0].Validators[0], all[1].View)
	}
	for v := 3; v < 3+maxEvidence; v++ {
		c.engine.Evidence(&hsCore.Evidence{Kind: hsCore.EvidenceVote, Number: uint64(v), Phase: 1, Validators: []common.Address{{byte(v), byte(v >> 8)}}})
	}
	all = get()
	if len(all) != maxEvidence || all[len(all)-1].Number != 2+maxEvidence || all[0].Number != 3 {
		t.Fatalf("%d kept, from %d to %d", len(all), all[0].Number, all[len(all)-1].Number)
	}
	// a store which cannot be read starts again
	if err := c.engine.db.Put(evidenceKey, []byte("{")); err != nil {
		t.Fatal(err)
	}
	if _, err := api.GetEvidence(); err == nil {
		t.Fatal("garbage read as evidence")
	}
	c.engine.Evidence(of(1, 0))
	if all := get(); len(all) != 1 {
		t.Fatalf("%d after garbage", len(all))
	}
}
