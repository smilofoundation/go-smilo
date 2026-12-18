package core

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// sealedForks is a chain whose validators vote from the block `from` on, and two forks of it from the genesis.
func sealedForks(t *testing.T, from int64, short, long int) (*BlockChain, types.Blocks, types.Blocks) {
	t.Helper()
	config := *params.TestChainConfig
	config.HotStuff = &params.HotStuffConfig{ValidatorVoteBlock: big.NewInt(from)}
	genesis := &Genesis{Config: &config}
	engine := ethash.NewFaker()
	db := rawdb.NewMemoryDatabase()
	block := genesis.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	one, _ := GenerateChain(&config, block, engine, db, short, func(i int, b *BlockGen) { b.SetCoinbase(common.Address{1}) })
	two, _ := GenerateChain(&config, block, engine, db, long, func(i int, b *BlockGen) { b.SetCoinbase(common.Address{2}) })
	chain, err := NewBlockChain(db, nil, &config, engine, vm.Config{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(chain.Stop)
	return chain, one, two
}

func insert(t *testing.T, chain *BlockChain, blocks types.Blocks) {
	t.Helper()
	if _, err := chain.InsertChain(blocks); err != nil {
		t.Fatal(err)
	}
}

func setRequired(t *testing.T, chain *BlockChain, blocks map[uint64]common.Hash) {
	t.Helper()
	if err := chain.SetRequiredBlocks(blocks); err != nil {
		t.Fatal(err)
	}
}

func headAt(t *testing.T, chain *BlockChain, want *types.Block, what string) {
	t.Helper()
	if got := chain.CurrentBlock(); got.Hash() != want.Hash() {
		t.Fatalf("%s: head %d %x, want %d %x", what, got.Number, got.Hash(), want.Number(), want.Hash())
	}
}

// From the validator vote block on a longer chain which drops a sealed block is not taken; up to it the total difficulty
// decides.
func TestSealedBlocksStay(t *testing.T) {
	chain, short, long := sealedForks(t, 5, 5, 8)
	insert(t, chain, short[:4]) // head 4, below the block
	insert(t, chain, long)
	headAt(t, chain, long[7], "below the block")

	chain, short, long = sealedForks(t, 5, 5, 8)
	insert(t, chain, short) // head 5, the block itself
	// as long as it is no heavier it is a side chain like any other
	insert(t, chain, long[:5])
	if i, err := chain.InsertChain(long[5:]); !errors.Is(err, ErrDropsSealedBlock) || i != 2 {
		t.Fatalf("a longer chain which drops a sealed block: item %d, %v", i, err)
	}
	headAt(t, chain, short[4], "at the block")
	// again, now that the blocks are known
	if _, err := chain.InsertChain(long); !errors.Is(err, ErrDropsSealedBlock) {
		t.Fatalf("the refused chain a second time: %v", err)
	}
	headAt(t, chain, short[4], "after the second import")
	// the node's own blocks again are no error
	insert(t, chain, short)
}

// The required blocks: a header which contradicts one is refused, and until the chain has passed them its blocks are not
// kept against a heavier chain.
func TestRequiredBlocks(t *testing.T) {
	chain, short, long := sealedForks(t, 1, 4, 8)
	setRequired(t, chain, map[uint64]common.Hash{6: long[5].Hash(), 2: long[1].Hash()})
	// a peer gave a fork which ends below the required blocks: it is taken, and left again for the chain which has them
	_, err := chain.InsertChain(short)
	if err == nil {
		t.Fatal("a block which contradicts the required one of its number was imported")
	}
	insert(t, chain, long)
	headAt(t, chain, long[7], "the chain with the required blocks")

	chain, short, long = sealedForks(t, 1, 4, 8)
	setRequired(t, chain, map[uint64]common.Hash{6: long[5].Hash()})
	insert(t, chain, short) // below the required block
	headAt(t, chain, short[3], "a fork below the required block")
	insert(t, chain, long)
	headAt(t, chain, long[7], "the chain with the required block takes over")

	// past them the sealed blocks stay
	chain, short, long = sealedForks(t, 1, 8, 12)
	setRequired(t, chain, map[uint64]common.Hash{3: short[2].Hash()})
	insert(t, chain, short)
	if _, err := chain.InsertChain(long); err == nil {
		t.Fatal("a chain without the required block was imported")
	}
	headAt(t, chain, short[7], "past the required block")
	// headers alone are refused too
	headers := []*types.Header{long[0].Header(), long[1].Header(), long[2].Header()}
	if i, err := chain.InsertHeaderChain(headers, 1); err == nil || i != 2 {
		t.Fatalf("headers which contradict: item %d, %v", i, err)
	}

	// a node which has another chain already goes back to before the first block which contradicts
	chain, short, long = sealedForks(t, 1, 8, 12)
	insert(t, chain, short)
	setRequired(t, chain, map[uint64]common.Hash{6: long[5].Hash(), 3: long[2].Hash(), 20: {1}})
	headAt(t, chain, short[1], "before the first contradicted block")
	setRequired(t, chain, map[uint64]common.Hash{6: long[5].Hash(), 3: long[2].Hash()})
	insert(t, chain, long)
	headAt(t, chain, long[11], "the chain with the required blocks, after the rewind")
	// with the required blocks in the chain a restart leaves it
	setRequired(t, chain, map[uint64]common.Hash{3: long[2].Hash()})
	headAt(t, chain, long[11], "nothing contradicts")

	// the engines which can vote, on a chain which does not configure it, take no required blocks from here either
	unvoted := *params.TestChainConfig
	unvoted.QBFT = &params.QBFTConfig{}
	if err := (&BlockChain{chainConfig: &unvoted}).SetRequiredBlocks(map[uint64]common.Hash{1: {1}}); err != nil {
		t.Fatal(err)
	}

	// a chain whose validators do not vote takes no required blocks from here
	config := *params.TestChainConfig
	db := rawdb.NewMemoryDatabase()
	(&Genesis{Config: &config}).MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	plain, err := NewBlockChain(db, nil, &config, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Stop()
	setRequired(t, plain, map[uint64]common.Hash{1: {1}})
	if plain.required != nil {
		t.Fatal("required blocks on a chain without voting")
	}
}
