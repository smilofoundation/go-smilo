package misc

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

func TestVerifyWithdrawalsHash(t *testing.T) {
	forkTime := uint64(100)
	config := &params.ChainConfig{ChainID: big.NewInt(1), LondonBlock: new(big.Int), ShanghaiTime: &forkTime}
	other := common.Hash{1}
	cases := []struct {
		name    string
		time    uint64
		hash    *common.Hash
		wantErr bool
	}{
		{"before the fork, no hash", 99, nil, false},
		{"before the fork, a hash", 99, &types.EmptyRootHash, true},
		{"at the fork, no hash", 100, nil, true},
		{"at the fork, the empty root", 100, &types.EmptyRootHash, false},
		{"at the fork, another root", 100, &other, true},
	}
	for _, c := range cases {
		err := VerifyWithdrawalsHash(config, &types.Header{Number: big.NewInt(1), Time: c.time, WithdrawalsHash: c.hash})
		if (err != nil) != c.wantErr {
			t.Errorf("%s: got %v, want error %v", c.name, err, c.wantErr)
		}
	}
	// a chain without the fork never has the hash
	nofork := &params.ChainConfig{ChainID: big.NewInt(1)}
	if err := VerifyWithdrawalsHash(nofork, &types.Header{Number: big.NewInt(1), Time: 1 << 40}); err != nil {
		t.Errorf("no fork, no hash: %v", err)
	}
	if err := VerifyWithdrawalsHash(nofork, &types.Header{Number: big.NewInt(1), Time: 1 << 40, WithdrawalsHash: &types.EmptyRootHash}); err == nil {
		t.Error("no fork, a hash: want an error")
	}
	// the engines which have no Shanghai at all
	if err := VerifyNoWithdrawals(config, &types.Header{Number: big.NewInt(1), Time: 100}, "clique"); err == nil {
		t.Error("clique at the fork: want an error")
	}
	if err := VerifyNoWithdrawals(config, &types.Header{Number: big.NewInt(1), Time: 99, WithdrawalsHash: &types.EmptyRootHash}, "clique"); err == nil {
		t.Error("clique with a hash: want an error")
	}
	if err := VerifyNoWithdrawals(config, &types.Header{Number: big.NewInt(1), Time: 99}, "clique"); err != nil {
		t.Errorf("clique before the fork: %v", err)
	}
}
