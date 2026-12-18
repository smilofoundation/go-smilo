package core

import (
	"go-smilo/src/blockchain/smilobft/triedb"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

type tdChain struct {
	cfg *params.ChainConfig
	tds map[common.Hash]*big.Int
}

func (c *tdChain) Config() *params.ChainConfig { return c.cfg }
func (c *tdChain) GetTd(hash common.Hash, _ uint64) *big.Int {
	return c.tds[hash]
}

func (c *tdChain) GetHeader(common.Hash, uint64) *types.Header { return nil }

func headerWithTd(chain *tdChain, number int64, extra byte, td int64) *types.Header {
	h := &types.Header{Number: big.NewInt(number), Extra: []byte{extra}, Difficulty: big.NewInt(1)}
	chain.tds[h.Hash()] = big.NewInt(td)
	return h
}

// The fork choice follows the total difficulty, then the lower number, then the preferred block; after the
// terminal total difficulty it always takes the new header.
func TestForkChoiceRules(t *testing.T) {
	chain := &tdChain{cfg: &params.ChainConfig{}, tds: map[common.Hash]*big.Int{}}
	current := headerWithTd(chain, 10, 1, 100)

	for _, tc := range []struct {
		name   string
		header *types.Header
		want   bool
	}{
		{"higher td wins", headerWithTd(chain, 10, 2, 101), true},
		{"lower td loses", headerWithTd(chain, 10, 3, 99), false},
		{"same td, lower number wins", headerWithTd(chain, 9, 4, 100), true},
	} {
		got, err := NewForkChoice(chain, nil).ReorgNeeded(current, tc.header)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %v, %v, want %v", tc.name, got, err, tc.want)
		}
	}
	// same td, same number: the preferred (local) block wins, the preferred current one stays
	side := headerWithTd(chain, 10, 5, 100)
	if got, _ := NewForkChoice(chain, func(h *types.Header) bool { return h.Hash() == side.Hash() }).ReorgNeeded(current, side); !got {
		t.Error("the preferred block must win a tie")
	}
	if got, _ := NewForkChoice(chain, func(h *types.Header) bool { return h.Hash() == current.Hash() }).ReorgNeeded(current, side); got {
		t.Error("the preferred current head must stay in a tie")
	}
	// a header without a known difficulty is an error
	if _, err := NewForkChoice(chain, nil).ReorgNeeded(current, &types.Header{Number: big.NewInt(11), Extra: []byte{9}}); err == nil {
		t.Error("an unknown difficulty must be an error")
	}
	// after the terminal total difficulty every header is taken
	chain.cfg = &params.ChainConfig{TerminalTotalDifficulty: big.NewInt(50)}
	if got, err := NewForkChoice(chain, nil).ReorgNeeded(current, headerWithTd(chain, 10, 6, 60)); err != nil || !got {
		t.Errorf("past the terminal difficulty the header must win: %v, %v", got, err)
	}
}

// InsertBlockWithoutSetHead stores a block and its state without moving the head, SetCanonical then moves it.
func TestInsertWithoutSetHeadThenSetCanonical(t *testing.T) {
	engine := ethash.NewFaker()
	db := rawdb.NewMemoryDatabase()
	genesis := (&Genesis{BaseFee: big.NewInt(params.InitialBaseFee)}).MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := NewBlockChain(db, nil, params.AllEthashProtocolChanges, engine, vm.Config{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer chain.Stop()

	blocks := makeBlockChain(genesis, 4, engine, db, canonicalSeed)
	for _, block := range blocks {
		if err := chain.InsertBlockWithoutSetHead(block); err != nil {
			t.Fatalf("insert %d: %v", block.NumberU64(), err)
		}
	}
	if head := chain.CurrentBlock(); head.Number.Uint64() != 0 {
		t.Fatalf("the head moved to %d, want 0", head.Number.Uint64())
	}
	for _, block := range blocks {
		if !chain.HasBlockAndState(block.Hash(), block.NumberU64()) {
			t.Fatalf("block %d or its state is missing", block.NumberU64())
		}
	}
	// a head two blocks ahead of the current one: the blocks in between become canonical too
	if hash, err := chain.SetCanonical(blocks[3]); err != nil || hash != blocks[3].Hash() {
		t.Fatalf("SetCanonical: %x, %v", hash, err)
	}
	if head := chain.CurrentBlock(); head.Hash() != blocks[3].Hash() {
		t.Fatalf("head %d, want 4", head.Number.Uint64())
	}
	for _, block := range blocks {
		if chain.GetCanonicalHash(block.NumberU64()) != block.Hash() {
			t.Errorf("block %d is not canonical", block.NumberU64())
		}
	}
	// rewinding to an earlier block removes the markers above it
	if _, err := chain.SetCanonical(blocks[1]); err != nil {
		t.Fatal(err)
	}
	if chain.GetCanonicalHash(blocks[3].NumberU64()) != (common.Hash{}) {
		t.Error("the canonical marker above the new head must be removed")
	}
}
