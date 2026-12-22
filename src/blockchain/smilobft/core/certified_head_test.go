package core

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// certifiedByChildEngine is an engine whose block is certified by the header of its child, on a node which does not run it
// when the flag is set (consensus.CertifiedByChild).
type certifiedByChildEngine struct {
	consensus.Engine
	on bool
}

func (e certifiedByChildEngine) CertifiedByChild() bool { return e.on }

type certifiedHeadNet struct {
	t       *testing.T
	db      ethdb.Database
	gspec   *Genesis
	genesis *types.Block
	chain   *BlockChain
	engine  consensus.Engine
	heads   chan ChainHeadEvent
	events  chan ChainEvent
}

func newCertifiedHeadNet(t *testing.T, on bool) *certifiedHeadNet {
	db := rawdb.NewMemoryDatabase()
	gspec := &Genesis{Config: params.TestChainConfig}
	genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	engine := certifiedByChildEngine{Engine: ethash.NewFaker(), on: on}
	chain, err := NewBlockChain(db, nil, gspec.Config, engine, vm.Config{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(chain.Stop)
	n := &certifiedHeadNet{t: t, db: db, gspec: gspec, genesis: genesis, chain: chain, engine: engine,
		heads: make(chan ChainHeadEvent, 64), events: make(chan ChainEvent, 64)}
	chain.SubscribeChainHeadEvent(n.heads)
	chain.SubscribeChainEvent(n.events)
	return n
}

// fork makes k blocks on the genesis; a fork with another coinbase has other blocks of the same difficulty.
func (n *certifiedHeadNet) fork(k int, coinbase byte) []*types.Block {
	blocks, _ := GenerateChain(n.gspec.Config, n.genesis, ethash.NewFaker(), n.db, k, func(_ int, g *BlockGen) {
		g.SetCoinbase(common.Address{coinbase})
	})
	return blocks
}

func (n *certifiedHeadNet) insert(blocks ...*types.Block) {
	n.t.Helper()
	if _, err := n.chain.InsertChain(blocks); err != nil {
		n.t.Fatal(err)
	}
}

func (n *certifiedHeadNet) head() common.Hash { return n.chain.CurrentBlock().Hash() }

func (n *certifiedHeadNet) drain() (hashes []common.Hash, heads []common.Hash) {
	for {
		select {
		case e := <-n.events:
			hashes = append(hashes, e.Header.Hash())
		case h := <-n.heads:
			heads = append(heads, h.Header.Hash())
		default:
			return
		}
	}
}

func hashes(blocks []*types.Block) []common.Hash {
	out := make([]common.Hash, len(blocks))
	for i, b := range blocks {
		out[i] = b.Hash()
	}
	return out
}

func equal(a, b []common.Hash) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// A block of an engine which is certified by its child is not the head of a node which does not run the engine: its parent is.
func TestCertifiedByChildHeadIsTheParentOfTheNewestBlock(t *testing.T) {
	n := newCertifiedHeadNet(t, true)
	blocks := n.fork(6, 1)

	n.insert(blocks[0])
	if n.head() != n.genesis.Hash() {
		t.Fatalf("the head after block 1 is not the genesis: %d", n.chain.CurrentBlock().Number)
	}
	if n.chain.GetBlock(blocks[0].Hash(), 1) == nil || !n.chain.HasState(blocks[0].Root()) {
		t.Fatal("block 1 is stored with its state")
	}
	n.insert(blocks[1])
	if n.head() != blocks[0].Hash() {
		t.Fatalf("the head after block 2 is not block 1: %d", n.chain.CurrentBlock().Number)
	}
	// a batch
	n.drain()
	n.insert(blocks[2:5]...)
	if n.head() != blocks[3].Hash() {
		t.Fatalf("the head after a batch to block 5 is not block 4: %d", n.chain.CurrentBlock().Number)
	}
	events, heads := n.drain()
	if !equal(events, hashes(blocks[1:4])) {
		t.Fatalf("chain events: have %x, want the blocks 2 to 4", events)
	}
	if !equal(heads, hashes(blocks[3:4])) {
		t.Fatalf("one head event for a batch, for block 4: have %x", heads)
	}
	if n.chain.GetCanonicalHash(5) != (common.Hash{}) {
		t.Fatal("block 5 is not canonical")
	}
	// the transactions and numbers follow the head
	if n.chain.GetBlockByNumber(4) == nil || n.chain.GetBlockByNumber(4).Hash() != blocks[3].Hash() {
		t.Fatal("block 4 is the canonical block of its number")
	}
	// one more
	n.insert(blocks[5])
	if n.head() != blocks[4].Hash() {
		t.Fatalf("the head after block 6 is not block 5: %d", n.chain.CurrentBlock().Number)
	}
	// blocks which are known move nothing
	n.insert(blocks[5])
	n.insert(blocks[1])
	n.insert(blocks[3], blocks[4], blocks[5])
	if n.head() != blocks[4].Hash() {
		t.Fatalf("a known block moved the head to %d", n.chain.CurrentBlock().Number)
	}
	n.insert(blocks[4], blocks[5])
	if n.head() != blocks[4].Hash() {
		t.Fatalf("known blocks moved the head to %d", n.chain.CurrentBlock().Number)
	}
}

// An engine without the marker, and a node which runs the engine (the marker is false): the block is the head.
func TestCertifiedByChildOffTheBlockIsTheHead(t *testing.T) {
	n := newCertifiedHeadNet(t, false)
	blocks := n.fork(3, 1)
	n.insert(blocks[0])
	if n.head() != blocks[0].Hash() {
		t.Fatal("the block is the head")
	}
	n.insert(blocks[1], blocks[2])
	if n.head() != blocks[2].Hash() {
		t.Fatal("the block is the head")
	}
}

// A chain which is longer takes the head, and one which is not longer does not. The block without a child of the shorter chain
// is never the head.
func TestCertifiedByChildForks(t *testing.T) {
	n := newCertifiedHeadNet(t, true)
	a, b, c := n.fork(4, 1), n.fork(6, 2), n.fork(2, 3)
	n.insert(a...)
	if n.head() != a[2].Hash() {
		t.Fatalf("the head is block 3 of the first chain: %d", n.chain.CurrentBlock().Number)
	}
	// a shorter chain, and the tip of it
	n.insert(c...)
	if n.head() != a[2].Hash() {
		t.Fatal("a shorter chain does not move the head")
	}
	// a longer chain: its head is the parent of its tip, and the canonical chain is its own
	n.insert(b...)
	if n.head() != b[4].Hash() {
		t.Fatalf("the head is block 5 of the longer chain: %d", n.chain.CurrentBlock().Number)
	}
	for i := 0; i < 5; i++ {
		if n.chain.GetCanonicalHash(uint64(i+1)) != b[i].Hash() {
			t.Fatalf("block %d of the canonical chain is not the one of the longer chain", i+1)
		}
	}
	if n.chain.GetCanonicalHash(6) != (common.Hash{}) {
		t.Fatal("the tip is not canonical")
	}
}

// The head is where it was when the node starts again.
func TestCertifiedByChildHeadSurvivesARestart(t *testing.T) {
	n := newCertifiedHeadNet(t, true)
	blocks := n.fork(4, 1)
	n.insert(blocks...)
	n.chain.Stop()
	chain, err := NewBlockChain(n.db, nil, n.gspec.Config, n.engine, vm.Config{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer chain.Stop()
	if chain.CurrentBlock().Hash() != blocks[2].Hash() {
		t.Fatalf("the head after a restart is %d, want 3", chain.CurrentBlock().Number)
	}
	if _, err := chain.InsertChain(blocks[3:]); err != nil {
		t.Fatal(err)
	}
	if chain.CurrentBlock().Hash() != blocks[2].Hash() {
		t.Fatal("a known block moved the head")
	}
}

// The head was set back, and the blocks which the node has (with their state) are imported again: the head is again the parent
// of the newest, not the newest.
func TestCertifiedByChildKnownBlocksAfterAHeadSetBack(t *testing.T) {
	n := newCertifiedHeadNet(t, true)
	blocks := n.fork(5, 1)
	n.insert(blocks...)
	if n.head() != blocks[3].Hash() {
		t.Fatal("the head is block 4")
	}
	if _, err := n.chain.SetCanonical(blocks[1]); err != nil {
		t.Fatal(err)
	}
	if n.head() != blocks[1].Hash() {
		t.Fatal("the head was set back to block 2")
	}
	n.drain()
	n.insert(blocks[2:]...)
	if n.head() != blocks[3].Hash() {
		t.Fatalf("the head is block %d, want 4", n.chain.CurrentBlock().Number)
	}
	if _, heads := n.drain(); len(heads) == 0 || heads[len(heads)-1] != blocks[3].Hash() {
		t.Fatalf("the last head event is not for block 4: %x", heads)
	}
}

// A longer chain which forks from a block whose state is pruned is written as a side chain and executed again when it is heavier:
// the head is the parent of its newest block (insertSideChain).
func TestCertifiedByChildSideChainOfPrunedBlocks(t *testing.T) {
	engine := certifiedByChildEngine{Engine: ethash.NewFaker(), on: true}
	gspec := &Genesis{Config: params.TestChainConfig}
	db := rawdb.NewMemoryDatabase()
	genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	main, _ := GenerateChain(params.TestChainConfig, genesis, ethash.NewFaker(), db, 2*state.TriesInMemory, func(_ int, g *BlockGen) { g.SetCoinbase(common.Address{1}) })
	// a fork of block 5 which is three blocks longer
	side, _ := GenerateChain(params.TestChainConfig, main[4], ethash.NewFaker(), db, len(main)-5+3, func(_ int, g *BlockGen) { g.SetCoinbase(common.Address{2}) })

	diskdb := rawdb.NewMemoryDatabase()
	gspec.MustCommit(diskdb, triedb.NewDatabase(diskdb, triedb.HashDefaults))
	chain, err := NewBlockChain(diskdb, nil, params.TestChainConfig, engine, vm.Config{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer chain.Stop()
	if _, err := chain.InsertChain(main); err != nil {
		t.Fatal(err)
	}
	if chain.CurrentBlock().Hash() != main[len(main)-2].Hash() {
		t.Fatalf("the head is block %d, want %d", chain.CurrentBlock().Number, len(main)-1)
	}
	if chain.HasBlockAndState(main[4].Hash(), main[4].NumberU64()) {
		t.Fatal("block 5 is not pruned: the test does not go through the side chain")
	}
	if _, err := chain.InsertChain(side); err != nil {
		t.Fatal(err)
	}
	if chain.CurrentBlock().Hash() != side[len(side)-2].Hash() {
		t.Fatalf("the head is block %d, want the parent of the newest block of the longer chain (%d)", chain.CurrentBlock().Number, side[len(side)-2].NumberU64())
	}
	if chain.GetCanonicalHash(side[len(side)-1].NumberU64()) != (common.Hash{}) {
		t.Fatal("the newest block is not canonical")
	}
}
