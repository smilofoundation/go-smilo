package core

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/params"
)

// go-ethereum 1.10.4 puts the base fee of the genesis in the header whenever the genesis has one,
// with the London fork off as well. No network of go-smilo has the fork, and a header with a base fee
// has another hash: the genesis block of a --dev chain was not the one of the release before.
func TestGenesisBaseFeeOnlyWithLondon(t *testing.T) {
	fee := big.NewInt(params.InitialBaseFee)

	// the developer genesis, which is what `geth --dev` starts from
	dev := DeveloperGenesisBlock(0, common.Address{1}).ToBlock(nil)
	if dev.BaseFee() != nil {
		t.Errorf("developer genesis: base fee %v with London off", dev.BaseFee())
	}
	// a genesis which asks for a base fee, with the fork off
	asked := (&Genesis{Config: params.AllEthashProtocolChanges, BaseFee: fee}).ToBlock(nil)
	if asked.BaseFee() != nil {
		t.Errorf("London off: base fee %v in the header", asked.BaseFee())
	}
	// with the fork on, the header has it, and the initial one when the genesis has none
	london := *params.AllEthashProtocolChanges
	london.BerlinBlock, london.LondonBlock = big.NewInt(0), big.NewInt(0)
	on := (&Genesis{Config: &london, BaseFee: big.NewInt(7)}).ToBlock(nil)
	if on.BaseFee() == nil || on.BaseFee().Cmp(big.NewInt(7)) != 0 {
		t.Errorf("London on: base fee %v, want 7", on.BaseFee())
	}
	initial := (&Genesis{Config: &london}).ToBlock(nil)
	if initial.BaseFee() == nil || initial.BaseFee().Cmp(fee) != 0 {
		t.Errorf("London on, none set: base fee %v, want %v", initial.BaseFee(), fee)
	}
}
