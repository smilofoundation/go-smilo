package core

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// A validator which sends the prepared block with other seals, another round or another body cannot make the proposer
// propose that: every validator would refuse the proposal, round after round.
func TestPoisonedRoundChange(t *testing.T) {
	f := newJustificationFixture(t, 4)
	handle := func(sender int, block *types.Block) error {
		rc := &roundChangeMsg{View: view(1, 1), Prepared: true, PreparedRound: big.NewInt(0), Proposal: block, Prepares: f.prepares([]int{0, 1, 2}, 0, f.a)}
		m, err := rc.message()
		if err != nil {
			t.Fatal(err)
		}
		// the hash which is signed is that of the block which was prepared, whatever comes with it
		if rc.Proposal.Hash() != f.a.Hash() {
			t.Fatal("not the prepared block")
		}
		m.Address = f.sys.backends[sender].address
		_, src := f.c.valSet.GetByAddress(m.Address)
		return f.c.handleRoundChange(m, src)
	}

	tx := types.NewTransaction(0, common.Address{2}, common.Big1, 21000, common.Big1, nil)
	other := types.NewBlockWithHeader(f.a.Header()).WithBody(types.Body{Transactions: types.Transactions{tx}})
	if err := handle(1, other); err != errInvalidJustification {
		t.Fatalf("a ROUND-CHANGE with another body: %v", err)
	}
	if best := f.c.roundChanges.highestPrepared(1); best != nil {
		t.Fatal("it was kept")
	}

	header := f.a.Header()
	extra, err := types.ExtractQBFTExtra(header)
	if err != nil {
		t.Fatal(err)
	}
	extra.Round, extra.CommittedSeal = 3, [][]byte{make([]byte, 65)}
	if err := types.SetQBFTExtra(header, extra); err != nil {
		t.Fatal(err)
	}
	junk := f.a.WithSeal(header)
	if junk.Hash() != f.a.Hash() {
		t.Fatal("the seals are part of the hash")
	}
	if err := handle(1, junk); err != nil {
		t.Fatal(err)
	}
	best := f.c.roundChanges.highestPrepared(1)
	if best == nil {
		t.Fatal("nothing kept")
	}
	kept, err := types.ExtractQBFTExtra(best.rc.Proposal.(*types.Block).Header())
	if err != nil {
		t.Fatal(err)
	}
	if best.rc.Proposal.Hash() != f.a.Hash() || kept.Round != 0 || len(kept.CommittedSeal) != 0 {
		t.Fatalf("kept round %d with %d seals", kept.Round, len(kept.CommittedSeal))
	}
}
