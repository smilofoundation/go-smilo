package backend

import (
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// A header which has a field of the Cancun fork on a chain which has no such fork is refused.
func TestVerifyHeaderRefusesCancunFieldsBeforeTheFork(t *testing.T) {
	chain, engine, err := newBlockChain(1)
	if err != nil {
		t.Fatal(err)
	}
	block, err := makeBlockWithoutSeal(chain, engine, chain.Genesis())
	if err != nil {
		t.Fatal(err)
	}
	header := block.Header()
	excess := uint64(0)
	header.ExcessBlobGas = &excess
	err = engine.VerifyHeader(chain, header, false)
	if err == nil || !strings.Contains(err.Error(), "invalid excessBlobGas") {
		t.Errorf("have %v, want invalid excessBlobGas", err)
	}
}

// cancunChain is a chain whose configuration has the Cancun fork from its genesis, on top of the test chain.
type cancunChain struct {
	consensus.ChainReader
	config *params.ChainConfig
}

func (c *cancunChain) Config() *params.ChainConfig { return c.config }

func cancunConfigOf(config *params.ChainConfig) *params.ChainConfig {
	cpy := *config
	zero := uint64(0)
	cpy.LondonBlock = big.NewInt(1) // the block of the header: its parent, the genesis, has no base fee
	cpy.CancunTime = &zero
	return &cpy
}

// A header of the Cancun fork has the blob gas, the excess blob gas and the zero hash as the beacon root: the engine
// has no beacon chain. Without them, or with another root, the header is refused.
func TestVerifyHeaderOfTheCancunFork(t *testing.T) {
	chain, engine, err := newBlockChain(1)
	if err != nil {
		t.Fatal(err)
	}
	cancun := &cancunChain{ChainReader: consensus.ToChainReader(chain), config: cancunConfigOf(chain.Config())}
	block, err := makeBlockWithoutSeal(chain, engine, chain.Genesis())
	if err != nil {
		t.Fatal(err)
	}
	build := func(mutate func(*types.Header)) *types.Header {
		header := block.Header()
		header.BaseFee = big.NewInt(params.InitialBaseFee)
		header.GasLimit *= params.ElasticityMultiplier // the first London block
		used, excess, root := uint64(0), uint64(0), common.Hash{}
		header.BlobGasUsed, header.ExcessBlobGas, header.ParentBeaconRoot = &used, &excess, &root
		if mutate != nil {
			mutate(header)
		}
		return header
	}
	// the header is good as far as the fork goes: the error is the one of the seals, which are checked last
	err = engine.verifyHeader(cancun, build(nil), nil)
	if err == nil || strings.Contains(err.Error(), "blobGasUsed") || strings.Contains(err.Error(), "excessBlobGas") || strings.Contains(err.Error(), "eaconRoot") || strings.Contains(err.Error(), "gas limit") || strings.Contains(err.Error(), "baseFee") {
		t.Errorf("a header of the fork: have %v", err)
	}
	for name, mutate := range map[string]func(*types.Header){
		"missing beaconRoot":    func(h *types.Header) { h.ParentBeaconRoot = nil },
		"missing excessBlobGas": func(h *types.Header) { h.ExcessBlobGas = nil },
		"missing blobGasUsed":   func(h *types.Header) { h.BlobGasUsed = nil },
		"zero hash":             func(h *types.Header) { r := common.Hash{1}; h.ParentBeaconRoot = &r },
	} {
		err := engine.verifyHeader(cancun, build(mutate), nil)
		if err == nil || !(strings.Contains(err.Error(), "missing") || strings.Contains(err.Error(), "zero hash")) {
			t.Errorf("%s: have %v", name, err)
		}
	}
}
