package core

import (
	"errors"
	"math/big"
	"testing"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/trie"
	"go-smilo/src/blockchain/smilobft/triedb"
)

func TestCheckReceiptsSize(t *testing.T) {
	with := func(data int) types.Receipts {
		return types.Receipts{{Status: types.ReceiptStatusSuccessful, Logs: []*types.Log{{Data: make([]byte, data)}}}}
	}
	large := with(params.MaxBlockReceiptsSize)
	for name, tc := range map[string]struct {
		from     *big.Int
		number   int64
		receipts types.Receipts
		refused  bool
	}{
		"no rule":              {nil, 100, large, false},
		"before the block":     {big.NewInt(10), 9, large, false},
		"at the block":         {big.NewInt(10), 10, large, true},
		"after the block":      {big.NewInt(10), 11, large, true},
		"just below the limit": {big.NewInt(0), 1, with(params.MaxBlockReceiptsSize - 1000), false},
		"no receipts":          {big.NewInt(0), 1, nil, false},
	} {
		err := CheckReceiptsSize(&params.ChainConfig{ReceiptsLimitBlock: tc.from}, big.NewInt(tc.number), tc.receipts)
		if errors.Is(err, ErrReceiptsTooLarge) != tc.refused || err != nil && !tc.refused {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// The block of the rule can not be moved once the chain is past it.
func TestReceiptsLimitBlockIsAFork(t *testing.T) {
	config := func(from *big.Int) *params.ChainConfig {
		c := *params.TestChainConfig
		c.ReceiptsLimitBlock = from
		return &c
	}
	if err := config(nil).CheckCompatible(config(big.NewInt(100)), 50, 0, false); err != nil {
		t.Errorf("a block ahead of the head: %v", err)
	}
	if err := config(nil).CheckCompatible(config(big.NewInt(10)), 50, 0, false); err == nil {
		t.Error("a block behind the head was taken")
	}
	if err := config(big.NewInt(10)).CheckCompatible(config(nil), 50, 0, false); err == nil {
		t.Error("the rule was removed behind the head")
	}
}

// The receipts of the transactions count. The one of the finalization of a Tendermint chain follows them and does not: a
// proposer can not make it smaller, so a rule on it would leave no block which is valid.
func TestValidateStateDoesNotCountTheFinalizeReceipt(t *testing.T) {
	config := *params.TestChainConfig
	config.ReceiptsLimitBlock = new(big.Int)
	statedb, err := state.New(types.EmptyRootHash, state.NewDatabase(triedb.NewDatabase(rawdb.NewMemoryDatabase(), nil), nil))
	if err != nil {
		t.Fatal(err)
	}
	large := &types.Receipt{Status: types.ReceiptStatusSuccessful, Logs: []*types.Log{{Data: make([]byte, params.MaxBlockReceiptsSize)}}}
	large.Bloom = types.CreateBloom(large)
	receipts := types.Receipts{large}
	header := &types.Header{Number: big.NewInt(1), Root: statedb.IntermediateRoot(true), Bloom: types.MergeBloom(receipts),
		ReceiptHash: types.DeriveSha(receipts, trie.NewStackTrie(nil))}
	validator := &BlockValidator{config: &config}

	// a block with no transaction: the receipt is the one of the finalization
	if err := validator.ValidateState(types.NewBlockWithHeader(header), nil, statedb, receipts, 0); err != nil {
		t.Errorf("the finalize receipt was counted: %v", err)
	}
	// the same receipt as the one of a transaction
	tx := types.NewTransaction(0, params.ZBFTStakingAddress, new(big.Int), 21000, new(big.Int), nil)
	block := types.NewBlockWithHeader(header).WithBody(types.Body{Transactions: types.Transactions{tx}})
	if err := validator.ValidateState(block, nil, statedb, receipts, 0); !errors.Is(err, ErrReceiptsTooLarge) {
		t.Errorf("the receipt of a transaction was not counted: %v", err)
	}
}
