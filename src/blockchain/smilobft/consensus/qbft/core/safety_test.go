package core

import (
	"sync"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
)

// A safetyNode is validator 0 of four at height 1, with nothing delivered: the test drives its core and sees what it sends.
type safetyNode struct {
	sys  *testSystem
	b    *testBackend
	c    *core
	mu   sync.Mutex
	sent []*message
}

func newSafetyNode(t *testing.T, loadFrom []byte) *safetyNode {
	n := &safetyNode{sys: newTestSystem(4, 60000)}
	n.sys.setDrop(func(from, to int, msg *message) bool {
		if from == 0 && to == 1 {
			n.mu.Lock()
			n.sent = append(n.sent, msg)
			n.mu.Unlock()
		}
		return true
	})
	n.b = n.sys.backends[0]
	n.b.loadFrom = loadFrom
	n.c = n.b.engine
	t.Cleanup(n.c.stopTimer)
	return n
}

func (n *safetyNode) messages() []*message {
	n.mu.Lock()
	defer n.mu.Unlock()
	out := n.sent
	n.sent = nil
	return out
}

// A message leaves only after it is on disk.
func TestNoMessageWithoutItsRecord(t *testing.T) {
	n := newSafetyNode(t, nil)
	n.c.startNewRound(common.Big0)
	n.c.current.setProposal(makeBlock(1))
	n.messages()
	n.b.failSave = true
	n.c.sendPrepare()
	if got := n.messages(); len(got) != 0 {
		t.Fatalf("%d messages left without their record", len(got))
	}
	n.b.failSave = false
	n.c.sendPrepare()
	if got := n.messages(); len(got) != 1 || got[0].Code != msgPrepare {
		t.Fatalf("sent %v", got)
	}
}

// A validator which restarts in the middle of a height starts above the round it signed in, and asks for that round with
// the block it had prepared.
func TestRestartKeepsTheRoundAndThePreparedBlock(t *testing.T) {
	n := newSafetyNode(t, nil)
	n.c.startNewRound(common.Big0)
	block := makeBlock(1)
	n.c.current.setProposal(block)
	n.c.sendPrepare()
	proof := [][]byte{{1}, {2}, {3}}
	n.c.preparedRound, n.c.preparedProposal, n.c.preparedProof = common.Big0, block, proof
	n.c.sendCommit()

	again := newSafetyNode(t, n.b.state)
	if err := again.c.Start(); err != nil {
		t.Fatal(err)
	}
	// (Stop drops the round: what follows is read before it)
	defer func() { _ = again.c.Stop() }()
	if round := again.c.current.Round().Uint64(); round != 1 {
		t.Fatalf("starts in round %d after a commit in round 0, want 1", round)
	}
	if again.c.preparedProposal == nil || again.c.preparedProposal.Hash() != block.Hash() || again.c.preparedRound.Uint64() != 0 || len(again.c.preparedProof) != 3 {
		t.Fatalf("the prepared block did not come back: %v %v", again.c.preparedRound, again.c.preparedProposal)
	}
	var asked []*roundChangeMsg
	for _, m := range again.messages() {
		if m.Code != msgRoundChange {
			t.Fatalf("a message of code %d at the restart", m.Code)
		}
		var rc *roundChangeMsg
		if err := m.Decode(&rc); err != nil {
			t.Fatal(err)
		}
		if err := rc.attach(m); err != nil {
			t.Fatal(err)
		}
		asked = append(asked, rc)
	}
	if len(asked) != 1 || asked[0].View.Round.Uint64() != 1 || !asked[0].Prepared || asked[0].Proposal.Hash() != block.Hash() {
		t.Fatalf("round changes at the restart: %+v", asked)
	}
}

// The round which was asked for comes back too: the validator does not go below it.
func TestRestartAfterARoundChange(t *testing.T) {
	n := newSafetyNode(t, nil)
	n.c.startNewRound(common.Big0)
	n.c.startNewRound(common.Big3)
	n.c.broadcastRoundChange(common.Big3)

	again := newSafetyNode(t, n.b.state)
	again.c.startNewRound(common.Big0)
	if round := again.c.current.Round().Uint64(); round != 3 || again.c.signedRound != 0 {
		t.Fatalf("round %d (signed %d), want 3", round, again.c.signedRound)
	}
}

// A record of a height above the chain is not written over, and the validator signs nothing below it.
func TestSafetyRecordOfAHigherHeight(t *testing.T) {
	data, err := rlp.EncodeToBytes(&safetyRecord{Height: 3, Signed: 1, Prepared: []preparedRecord{}})
	if err != nil {
		t.Fatal(err)
	}
	n := newSafetyNode(t, data)
	n.c.startNewRound(common.Big0)
	n.c.current.setProposal(makeBlock(1))
	n.c.sendPrepare()
	n.c.startNewRound(common.Big1)
	n.c.broadcastRoundChange(common.Big1)
	if got := n.messages(); len(got) != 0 || n.b.saves != 0 {
		t.Fatalf("below the recorded height: %d messages, %d writes", len(got), n.b.saves)
	}
	if n.c.silent(3) || !n.c.silent(2) {
		t.Fatal("silent at the wrong heights")
	}
	if round := n.c.restore(3); round != 1 {
		t.Fatalf("at the recorded height: round %d", round)
	}
}

// A file which is not a record silences the height, and only that one.
func TestUnreadableSafetyRecord(t *testing.T) {
	for _, data := range [][]byte{{}, {1, 2, 3}} {
		n := newSafetyNode(t, data)
		n.c.startNewRound(common.Big0)
		n.c.current.setProposal(makeBlock(1))
		n.c.sendPrepare()
		if got := n.messages(); len(got) != 0 {
			t.Fatalf("%x: %d messages with a lost record", data, len(got))
		}
		if n.c.restore(2); n.c.silent(2) {
			t.Fatalf("%x: still silent at the next height", data)
		}
	}
}

// The empty record restores nothing and silences nothing.
func TestEmptySafetyRecord(t *testing.T) {
	n := newSafetyNode(t, EmptyRecord())
	if round := n.c.restore(1); round != 0 || n.c.silent(1) {
		t.Fatalf("round %d, silent %v", round, n.c.silent(1))
	}
}

// What was signed at a height says nothing about the next one.
func TestSafetyDataStartsAgainAtTheNextHeight(t *testing.T) {
	n := newSafetyNode(t, nil)
	n.c.startNewRound(common.Big0)
	n.c.startNewRound(common.Big2)
	n.c.current.setProposal(makeBlock(1))
	n.c.sendPrepare()
	n.c.broadcastRoundChange(common.Big2)
	n.b.mu.Lock()
	n.b.committed = append(n.b.committed, committedBlock{proposal: makeBlock(1)})
	n.b.mu.Unlock()
	n.c.startNewRound(common.Big0)
	if got := n.c.current.Sequence().Uint64(); got != 2 {
		t.Fatalf("at height %d", got)
	}
	n.c.current.setProposal(makeBlock(2))
	n.c.sendPrepare()
	var r safetyRecord
	if err := rlp.DecodeBytes(n.b.state, &r); err != nil || r.Height != 2 || r.Signed != 1 || r.RoundChange != 0 {
		t.Fatalf("%+v %v", r, err)
	}
}

// A ROUND-CHANGE is for the round the validator is in: not one which it asked for when the chain went on meanwhile.
func TestNoRoundChangeForARoundTheValidatorIsNotIn(t *testing.T) {
	n := newSafetyNode(t, nil)
	n.c.startNewRound(common.Big0)
	n.messages()
	n.c.broadcastRoundChange(common.Big3)
	if got := n.messages(); len(got) != 0 || n.b.saves != 0 || n.c.sentRoundChange != nil {
		t.Fatalf("%d messages, %d writes for another round", len(got), n.b.saves)
	}
}

// A file which could not be read and is of a higher height when it can, is kept; one which still is no record is written
// over at the next height.
func TestAHigherRecordIsKeptAfterAReadFailure(t *testing.T) {
	high, err := rlp.EncodeToBytes(&safetyRecord{Height: 9, Signed: 1, Prepared: []preparedRecord{}})
	if err != nil {
		t.Fatal(err)
	}
	n := newSafetyNode(t, []byte{1, 2, 3})
	n.c.startNewRound(common.Big0)
	if !n.c.silent(1) {
		t.Fatal("not silent with a file which is not a record")
	}
	n.b.loadFrom = high
	n.c.restore(2)
	if !n.c.silent(2) || !n.c.silent(8) || n.c.silent(9) {
		t.Fatalf("silent %v %v %v", n.c.silent(2), n.c.silent(8), n.c.silent(9))
	}
}

// Stopping and starting the engine in one process (miner_stop, miner_start) brings the round back as a restart does.
func TestStopAndStartKeepTheSafetyData(t *testing.T) {
	n := newSafetyNode(t, nil)
	n.c.startNewRound(common.Big0)
	n.c.current.setProposal(makeBlock(1))
	n.c.sendPrepare()
	n.b.loadFrom = n.b.state
	n.c.current = nil // what Stop leaves
	n.c.signedRound = 0
	for i := 0; i < 2; i++ {
		if err := n.c.Start(); err != nil {
			t.Fatal(err)
		}
		if got := n.c.current.Round().Uint64(); got != 1 {
			t.Fatalf("round %d after a PREPARE in round 0", got)
		}
		if err := n.c.Stop(); err != nil {
			t.Fatal(err)
		}
	}
}
