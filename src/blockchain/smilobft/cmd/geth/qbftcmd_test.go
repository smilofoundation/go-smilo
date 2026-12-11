package main

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/types"
)

func TestQBFTGenesisExtra(t *testing.T) {
	a := "0x00000000000000000000000000000000000000b2"
	b := "00000000000000000000000000000000000000A1"
	extra, err := qbftGenesisExtra([]string{a, b})
	if err != nil {
		t.Fatal(err)
	}
	got, err := types.ExtractQBFTExtra(&types.Header{Extra: extra})
	if err != nil {
		t.Fatal(err)
	}
	// sorted, and the vanity is 32 zero bytes
	if len(got.Validators) != 2 || got.Validators[0] != common.HexToAddress(b) || got.Validators[1] != common.HexToAddress(a) {
		t.Fatalf("validators %v", got.Validators)
	}
	for _, v := range extra[:types.BFTExtraVanity] {
		if v != 0 {
			t.Fatal("vanity is not zero")
		}
	}
	if got.Round != 0 || got.Vote != nil || len(got.CommittedSeal) != 0 {
		t.Fatalf("extra %+v", got)
	}
	if _, err := qbftGenesisExtra([]string{a, a}); err == nil {
		t.Fatal("a validator twice")
	}
	if _, err := qbftGenesisExtra([]string{"0x1234"}); err == nil {
		t.Fatal("not an address")
	}
}
