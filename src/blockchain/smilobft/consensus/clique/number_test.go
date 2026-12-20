package clique

import (
	"errors"
	"math/big"
	"testing"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core/types"
)

type onlyGenesis struct {
	consensus.ChainHeaderReader
	genesis *types.Header
}

func (c onlyGenesis) GetHeaderByNumber(uint64) *types.Header { return c.genesis }

// A header of number 0 which is not the genesis was taken without a seal, and relayed (#301).
func TestVerifyHeaderRefusesAnotherBlockZero(t *testing.T) {
	chain := onlyGenesis{genesis: &types.Header{Number: new(big.Int)}}
	other := &types.Header{Number: new(big.Int), Time: 1}
	if err := new(Clique).VerifyHeader(chain, other, true); !errors.Is(err, consensus.ErrInvalidNumber) {
		t.Fatalf("have %v", err)
	}
}
