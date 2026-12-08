//go:build faulty
// +build faulty

// Runs four validators in one process, one of them byzantine:
// go test -tags faulty -run TestByzantine ./src/blockchain/smilobft/consensus/sport/smilobftcore/

package smilobftcore

import (
	"errors"
	"math/big"
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/sport"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/trie"
)

// byzantineBackend checks the body of a proposal, as the real backend does, and
// records what its node sends and commits.
type byzantineBackend struct {
	*testSystemBackend

	mu        sync.Mutex
	sent      map[uint64]int
	committed chan *types.Block
}

func (b *byzantineBackend) Verify(proposal sport.BlockProposal) (time.Duration, error) {
	block, ok := proposal.(*types.Block)
	if !ok || types.DeriveSha(block.Transactions(), trie.NewStackTrie(nil)) != block.TxHash() {
		return 0, errors.New("the body does not match the header")
	}
	return 0, nil
}

func (b *byzantineBackend) Broadcast(_ sport.FullnodeSet, payload []byte) error {
	var m message
	if err := rlp.DecodeBytes(payload, &m); err != nil {
		return err
	}
	b.mu.Lock()
	b.sent[m.Code]++
	b.mu.Unlock()
	// Straight into the queue, without waiting: a core would block for good
	// once the test system has stopped listening. The embedded Broadcast is
	// not safe to call concurrently.
	go func() {
		select {
		case b.sys.queuedMessage <- sport.MessageEvent{Payload: payload}:
		case <-b.sys.quit:
		}
	}()
	return nil
}

func (b *byzantineBackend) Commit(proposal sport.BlockProposal, seals [][]byte) error {
	b.committed <- proposal.(*types.Block)
	return nil
}

func (b *byzantineBackend) count(code uint64) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sent[code]
}

// startByzantine starts four validators, of which node bad misbehaves. Node 0 is
// the speaker of the first round, node 1 of the second.
func startByzantine(t *testing.T, bad int, mode uint64) ([]*byzantineBackend, func()) {
	sys := NewTestSystemWithBackend(4)
	backends := make([]*byzantineBackend, len(sys.backends))
	for i, b := range sys.backends {
		backends[i] = &byzantineBackend{testSystemBackend: b, sent: map[uint64]int{}, committed: make(chan *types.Block, 8)}
		c := b.engine.(*core)
		c.backend = backends[i]
		// the test system skips the first round, which creates this
		c.roundChangeSet = newRoundChangeSet(c.fullnodeSet)
		if i == bad {
			c.faults.mode = mode
		}
	}
	return backends, sys.Run(true)
}

func testBlock(timestamp uint64) *types.Block {
	return types.NewBlock(&types.Header{Number: big.NewInt(1), Difficulty: big.NewInt(1), Time: timestamp}, nil, nil, nil, trie.NewStackTrie(nil))
}

func assertCommits(t *testing.T, backends []*byzantineBackend, honest []int, want *types.Block) {
	t.Helper()
	for _, i := range honest {
		select {
		case block := <-backends[i].committed:
			if block.Hash() != want.Hash() || len(block.Transactions()) != 0 {
				t.Errorf("node %d committed block %x with %d transactions, want %x without any", i, block.Hash(), len(block.Transactions()), want.Hash())
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("node %d did not commit", i)
		}
	}
}

// A node which is not the speaker proposes its own block, before the speaker does.
func TestByzantineAlwaysPropose(t *testing.T) {
	const bad = 3
	backends, stop := startByzantine(t, bad, FaultyAlwaysPropose)
	defer stop()

	good, other := testBlock(1), testBlock(2)
	backends[bad].NewRequest(other)
	deadline := time.Now().Add(5 * time.Second)
	for backends[bad].count(msgPreprepare) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the faulty node sent no proposal")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // let the others receive it first
	backends[0].NewRequest(good)

	assertCommits(t, backends, []int{0, 1, 2}, good)
}

// A node answers everything with a request to change the round. Alone it is less
// than the F+1 the others need to follow.
func TestByzantineAlwaysRoundChange(t *testing.T) {
	const bad = 3
	backends, stop := startByzantine(t, bad, FaultyAlwaysRoundChange)
	defer stop()

	good := testBlock(1)
	backends[0].NewRequest(good)

	assertCommits(t, backends, []int{0, 1, 2}, good)
	// The others commit without waiting for it: its request may be sent after that.
	deadline := time.Now().Add(5 * time.Second)
	for backends[bad].count(msgRoundChange) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the faulty node asked for no round change")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := backends[bad].count(msgPrepare) + backends[bad].count(msgCommit); n != 0 {
		t.Errorf("the faulty node voted %d times", n)
	}
}

// The speaker proposes a block whose body does not match its header. The others
// reject it and commit the block of the next speaker.
func TestByzantineBadBlock(t *testing.T) {
	const bad = 0
	backends, stop := startByzantine(t, bad, FaultyBadBlock)
	defer stop()

	good := testBlock(1)
	for _, i := range []int{1, 2, 3} {
		backends[i].NewRequest(good)
	}
	time.Sleep(100 * time.Millisecond) // the next speaker needs its request
	backends[bad].NewRequest(good)

	assertCommits(t, backends, []int{1, 2, 3}, good)
	if backends[1].count(msgPreprepare) == 0 {
		t.Error("the block was committed without a new proposal")
	}
}
