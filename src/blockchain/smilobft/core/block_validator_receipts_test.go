package core

import (
	"errors"
	"math/big"
	"testing"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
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
