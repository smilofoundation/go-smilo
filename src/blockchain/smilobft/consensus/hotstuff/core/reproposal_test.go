package core

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// A validator which sends the right block with other seals, another round or another body cannot make the leader propose
// that: every replica would refuse the proposal, view after view.
func TestPoisonedNewView(t *testing.T) {
	var f *fixture
	for v := int64(1); ; v++ {
		if f = newFixture(t, 4, v); f.leader() == 0 {
			break
		}
	}
	view := f.c.currentView()
	block := f.block(1, 1)
	prepared := f.qc(phasePrepare, 0, block, 1, 2, 3)

	var proposed []*types.Block
	f.sys.setDrop(func(from, to int, msg *message) bool {
		if msg.Code == msgPropose && to == 1 {
			var p proposeMsg
			if err := msg.Decode(&p); err != nil {
				t.Error(err)
			} else {
				proposed = append(proposed, p.Proposal.(*types.Block))
			}
		}
		return true
	})
	newView := func(sender int, b *types.Block) error {
		enc, err := rlp.EncodeToBytes(b)
		if err != nil {
			t.Fatal(err)
		}
		payload, err := Encode(&newViewMsg{View: view, HighQC: []*qc{prepared}, Block: enc})
		if err != nil {
			t.Fatal(err)
		}
		address := f.sys.backends[sender].address
		_, src := f.c.valSet.GetByAddress(address)
		return f.c.handleNewView(&message{Code: msgNewView, Msg: payload, Address: address}, src)
	}

	tx := types.NewTransaction(0, common.Address{2}, common.Big1, 21000, common.Big1, nil)
	other := types.NewBlockWithHeader(block.Header()).WithBody(types.Body{Transactions: types.Transactions{tx}})
	if err := newView(1, other); err != errInvalidNewView {
		t.Fatalf("a NEW-VIEW with another body: %v", err)
	}

	header := block.Header()
	if err := types.SetQBFTExtra(header, &types.QBFTExtra{Validators: []common.Address{}, Round: 3, CommittedSeal: [][]byte{make([]byte, 65)}}); err != nil {
		t.Fatal(err)
	}
	junk := block.WithSeal(header)
	if junk.Hash() != block.Hash() {
		t.Fatal("the seals are part of the hash")
	}
	for sender := 1; sender <= 3; sender++ {
		if err := newView(sender, junk); err != nil {
			t.Fatal(err)
		}
	}
	if len(proposed) != 1 {
		t.Fatalf("%d proposals", len(proposed))
	}
	extra, err := types.ExtractQBFTExtra(proposed[0].Header())
	if err != nil {
		t.Fatal(err)
	}
	if proposed[0].Hash() != block.Hash() || extra.Round != 0 || len(extra.CommittedSeal) != 0 {
		t.Fatalf("proposed round %d with %d seals", extra.Round, len(extra.CommittedSeal))
	}
}
