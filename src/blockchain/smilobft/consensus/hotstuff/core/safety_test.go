package core

import (
	"sync/atomic"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
)

// leaderFixture is a fixture whose validator 0 leads the view it is in. The keys are random, so the view is searched in one
// network: round robin gives validator 0 one of the views 0 to 3.
func leaderFixture(t *testing.T) (*fixture, int64, *atomic.Int32) {
	f := newFixture(t, 4, 0)
	f.c.address = f.sys.backends[0].address
	for v := int64(0); v < 4; v++ {
		f.c.current = newViewState(view(1, v), nil)
		f.c.valSet.CalcProposer(common.Address{}, uint64(v))
		if !f.c.isLeader() {
			continue
		}
		sent := new(atomic.Int32)
		f.sys.setDrop(func(from, to int, msg *message) bool {
			if msg.Code == msgPropose && to == 1 {
				sent.Add(1)
			}
			return true
		})
		return f, v, sent
	}
	t.Fatal("validator 0 leads no view")
	return nil, 0, nil
}

// A proposal is on disk before it leaves, and a view is led with one block: also after a restart.
func TestOneProposalPerViewAcrossARestart(t *testing.T) {
	f, v, sent := leaderFixture(t)
	first, second := f.block(0, 1), f.block(0, 2)

	f.sys.backends[0].failSave = true
	f.c.sendPropose(first, nil)
	if sent.Load() != 0 || f.c.proposed.Hash != (common.Hash{}) || f.c.sentPropose {
		t.Fatalf("a proposal left without its record: %d sent, %+v", sent.Load(), f.c.proposed)
	}
	f.sys.backends[0].failSave = false
	f.c.sendPropose(first, nil)
	if sent.Load() != 1 {
		t.Fatalf("%d proposals sent, want 1", sent.Load())
	}
	saved := f.sys.backends[0].state
	f.c.sendPropose(second, nil)
	if sent.Load() != 1 {
		t.Fatal("a second proposal in the view")
	}

	// what the process had is gone: only the record on disk is left
	f.c.proposed, f.c.sentPropose = proposedRecord{}, false
	f.sys.backends[0].loadFrom = saved
	floor, ok := f.c.restore(1)
	if !ok || floor != uint64(v)+1 {
		t.Fatalf("restore: view %d, %v; want %d", floor, ok, v+1)
	}
	f.c.sendPropose(second, nil)
	if sent.Load() != 1 {
		t.Fatal("after the restart the view was led with a second block")
	}
}

// A record of a height above the chain (the head went back) is not written over, and the validator neither votes nor
// proposes below it.
func TestSafetyRecordOfAHigherHeight(t *testing.T) {
	high := newFixture(t, 4, 2)
	high.c.voted = votedRecord{Height: 3, View: 2, Phase: phasePrepare, Hash: common.Hash{1}}
	if err := high.c.persist(); err != nil {
		t.Fatal(err)
	}
	record := high.sys.backends[0].state

	f, _, sent := leaderFixture(t)
	b := f.sys.backends[0]
	b.loadFrom = record
	for height := uint64(1); height < 3; height++ {
		if _, ok := f.c.restore(height); ok {
			t.Fatalf("the record of height 3 restored at height %d", height)
		}
		if !f.c.silent(height) {
			t.Fatalf("not silent at height %d", height)
		}
	}
	f.c.current.setProposal(f.block(0, 1))
	if f.c.vote(phasePrepare) {
		t.Fatal("a vote below the recorded height")
	}
	f.c.sendPropose(f.block(0, 1), nil)
	if sent.Load() != 0 || b.saves != 0 {
		t.Fatalf("below the recorded height: %d proposals, %d writes", sent.Load(), b.saves)
	}
	floor, ok := f.c.restore(3)
	if !ok || floor != 3 || f.c.silent(3) || f.c.voted.View != 2 {
		t.Fatalf("at the recorded height: view %d %v, silent %v, %+v", floor, ok, f.c.silent(3), f.c.voted)
	}
}

// The record of a release before the proposal was saved has five fields: it is read as it is.
func TestSafetyRecordWithoutProposal(t *testing.T) {
	data, err := rlp.EncodeToBytes([]interface{}{
		votedRecord{Height: 1, View: 4, Phase: phasePrepare, Hash: common.Hash{2}}, []*qc{}, []byte{}, []*qc{}, []byte{},
	})
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, 4, 0)
	f.sys.backends[0].loadFrom = data
	floor, ok := f.c.restore(1)
	if !ok || floor != 5 || f.c.silent(1) || f.c.proposed.Hash != (common.Hash{}) {
		t.Fatalf("view %d %v, silent %v", floor, ok, f.c.silent(1))
	}
}

// The empty record, which the engine writes at the first start, restores nothing and silences nothing.
func TestEmptySafetyRecord(t *testing.T) {
	f := newFixture(t, 4, 0)
	f.sys.backends[0].loadFrom = EmptyRecord()
	if floor, ok := f.c.restore(1); ok || floor != 0 || f.c.silent(1) {
		t.Fatalf("view %d %v, silent %v", floor, ok, f.c.silent(1))
	}
}

// A file which could not be read and is of a higher height when it can, is not written over.
func TestAHigherRecordIsKeptAfterAReadFailure(t *testing.T) {
	high := newFixture(t, 4, 2)
	high.c.voted = votedRecord{Height: 9, View: 2, Phase: phasePrepare, Hash: common.Hash{1}}
	if err := high.c.persist(); err != nil {
		t.Fatal(err)
	}
	f := newFixture(t, 4, 0)
	b := f.sys.backends[0]
	b.loadFrom = []byte{1, 2, 3}
	f.c.restore(1)
	if !f.c.silent(1) {
		t.Fatal("not silent with a file which is not a record")
	}
	b.loadFrom = high.sys.backends[0].state
	f.c.restore(2)
	if b.saves != 0 || !f.c.silent(2) || !f.c.silent(8) || f.c.silent(9) {
		t.Fatalf("%d writes, silent %v %v %v", b.saves, f.c.silent(2), f.c.silent(8), f.c.silent(9))
	}
}

// Stopping and starting the engine in one process (miner_stop, miner_start) brings the votes back as a restart does.
func TestStopAndStartKeepTheSafetyData(t *testing.T) {
	sys := newTestSystem(4, 60000)
	sys.setDrop(func(from, to int, msg *message) bool { return true })
	b := sys.backends[0]
	c := b.engine
	c.startNewView(common.Big0)
	c.voted = votedRecord{Height: 1, View: 4, Phase: phasePrepare, Hash: common.Hash{1}}
	if err := c.persist(); err != nil {
		t.Fatal(err)
	}
	b.loadFrom = b.state
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	if err := c.Stop(); err != nil {
		t.Fatal(err)
	}
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Stop() }()
	if got := c.current.Round().Uint64(); got != 5 {
		t.Fatalf("view %d after a vote in view 4", got)
	}
}
