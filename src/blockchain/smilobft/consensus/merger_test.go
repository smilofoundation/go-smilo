package consensus

import (
	"testing"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
)

func TestMergerPersistsTheTransition(t *testing.T) {
	db := rawdb.NewMemoryDatabase()
	m := NewMerger(db)
	if m.TDDReached() || m.PoSFinalized() {
		t.Fatal("a fresh database has no transition")
	}
	m.ReachTTD()
	if !m.TDDReached() || m.PoSFinalized() {
		t.Fatal("after ReachTTD only the terminal total difficulty is reached")
	}
	m.FinalizePoS()
	if !m.TDDReached() || !m.PoSFinalized() {
		t.Fatal("after FinalizePoS both are set")
	}
	// A new merger on the same database sees it
	again := NewMerger(db)
	if !again.TDDReached() || !again.PoSFinalized() {
		t.Fatal("the transition is not persisted")
	}
}
