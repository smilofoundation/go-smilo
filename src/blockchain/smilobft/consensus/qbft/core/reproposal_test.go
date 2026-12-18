package core

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// A validator which sends the prepared block with other seals, another round or another body cannot make the proposer
// propose that: every validator would refuse the proposal, round after round.
func TestPoisonedRoundChange(t *testing.T) {
	f := newJustificationFixture(t, 4)
	_, src := f.c.valSet.GetByAddress(f.sys.backends[1].address)
	message := func(block *types.Block) *message {
		m, err := (&roundChangeMsg{View: view(1, 1), Prepared: true, PreparedRound: big.NewInt(0), Proposal: block, Prepares: f.prepares([]int{0, 1, 2}, 0, f.a)}).message()
		if err != nil {
			t.Fatal(err)
		}
		m.Address = f.sys.backends[1].address
		return m
	}
	// the ROUND-CHANGE of the prepared block, with the given block next to it in its place
	handle := func(block *types.Block) error {
		m := message(f.a)
		var err error
		if m.Block, err = rlp.EncodeToBytes(block); err != nil {
			t.Fatal(err)
		}
		return f.c.handleRoundChange(m, src)
	}

	tx := types.NewTransaction(0, common.Address{2}, common.Big1, 21000, common.Big1, nil)
	other := types.NewBlockWithHeader(f.a.Header()).WithBody(types.Body{Transactions: types.Transactions{tx}})
	if err := handle(other); err != errInvalidJustification {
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
	// with seals in its block it is refused: the block comes as its proposer made it, or not at all
	if err := handle(junk); err != errInvalidJustification {
		t.Fatalf("a ROUND-CHANGE with seals in its block: %v", err)
	}
	// the sender's own encoding empties them
	if err := f.c.handleRoundChange(message(junk), src); err != nil {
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
