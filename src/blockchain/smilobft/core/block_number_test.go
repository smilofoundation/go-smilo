package core

import (
	"errors"
	"math/big"
	"testing"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// An engine which takes block 0 for the genesis checks nothing of it: core
// does not give it such a block, nor one whose number does not fit 64 bits.
func TestInsertRefusesAMisreadNumber(t *testing.T) {
	gspec := &Genesis{Config: params.TestChainConfig}
	db := rawdb.NewMemoryDatabase()
	genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := NewBlockChain(db, nil, gspec.Config, ethash.NewFullFaker(), vm.Config{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer chain.Stop()

	two64 := new(big.Int).Lsh(big.NewInt(1), 64)
	for name, number := range map[string]*big.Int{"0": new(big.Int), "2^64": two64, "2^64+1": new(big.Int).Add(two64, big.NewInt(1))} {
		header := genesis.Header()
		header.ParentHash = genesis.Hash()
		header.Number = number
		block := types.NewBlockWithHeader(header)
		if _, err := chain.InsertChain(types.Blocks{block}); !errors.Is(err, consensus.ErrInvalidNumber) {
			t.Errorf("block %s: have %v", name, err)
		}
		if err := chain.InsertBlockWithoutSetHead(block); !errors.Is(err, consensus.ErrInvalidNumber) {
			t.Errorf("block %s without head: have %v", name, err)
		}
		if _, err := chain.InsertHeaderChain([]*types.Header{header}, 1); !errors.Is(err, consensus.ErrInvalidNumber) {
			t.Errorf("header %s: have %v", name, err)
		}
	}
	if head := chain.CurrentBlock(); head.Hash() != genesis.Hash() || chain.GetCanonicalHash(0) != genesis.Hash() {
		t.Errorf("the chain has moved: head %d %x", head.Number, head.Hash())
	}
}
