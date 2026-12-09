package misc

import (
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

func cancunConfig(time uint64) *params.ChainConfig {
	config := *params.TestChainConfig
	config.LondonBlock = big.NewInt(0)
	config.CancunTime = &time
	return &config
}

func cancunHeader(parent *types.Header, time uint64, blobGasUsed uint64) *types.Header {
	excess := valueOf(parent.ExcessBlobGas) + valueOf(parent.BlobGasUsed)
	if target := uint64(3 * params.BlobTxBlobGasPerBlob); excess < target {
		excess = 0
	} else {
		excess -= target
	}
	root := common.Hash{}
	return &types.Header{Number: new(big.Int).Add(parent.Number, big.NewInt(1)), Time: time, BlobGasUsed: &blobGasUsed, ExcessBlobGas: &excess, ParentBeaconRoot: &root}
}

func valueOf(v *uint64) uint64 {
	if v == nil {
		return 0
	}
	return *v
}

func TestVerifyCancunHeader(t *testing.T) {
	config := cancunConfig(100)
	parent := &types.Header{Number: big.NewInt(5), Time: 99}

	// before the fork a header has none of the fields
	if err := VerifyBFTCancunHeader(config, &types.Header{Number: big.NewInt(4)}, parent); err != nil {
		t.Errorf("a header before the fork: %v", err)
	}
	for name, mutate := range map[string]func(*types.Header){
		"excessBlobGas":    func(h *types.Header) { v := uint64(0); h.ExcessBlobGas = &v },
		"blobGasUsed":      func(h *types.Header) { v := uint64(0); h.BlobGasUsed = &v },
		"parentBeaconRoot": func(h *types.Header) { h.ParentBeaconRoot = new(common.Hash) },
	} {
		header := &types.Header{Number: big.NewInt(6), Time: 99}
		mutate(header)
		if err := VerifyBFTCancunHeader(config, parent, header); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("a header before the fork with %s: have %v", name, err)
		}
	}

	// from the fork on it has all of them
	header := cancunHeader(parent, 100, 2*params.BlobTxBlobGasPerBlob)
	if err := VerifyBFTCancunHeader(config, parent, header); err != nil {
		t.Errorf("a header of the fork: %v", err)
	}
	// the next one follows the blob gas of the parent
	next := cancunHeader(header, 101, 0)
	if err := VerifyBFTCancunHeader(config, header, next); err != nil {
		t.Errorf("the next header: %v", err)
	}
	for name, mutate := range map[string]func(*types.Header){
		"missing blobGasUsed":   func(h *types.Header) { h.BlobGasUsed = nil },
		"missing excessBlobGas": func(h *types.Header) { h.ExcessBlobGas = nil },
		"missing beaconRoot":    func(h *types.Header) { h.ParentBeaconRoot = nil },
		"wrong excessBlobGas":   func(h *types.Header) { v := *h.ExcessBlobGas + 1; h.ExcessBlobGas = &v },
		"too much blob gas": func(h *types.Header) {
			v := uint64(params.MaxBlobGasPerBlock + params.BlobTxBlobGasPerBlob)
			h.BlobGasUsed = &v
		},
		"not a multiple of the blob":               func(h *types.Header) { v := uint64(1); h.BlobGasUsed = &v },
		"a beacon root which is not the zero hash": func(h *types.Header) { r := common.Hash{1}; h.ParentBeaconRoot = &r },
	} {
		bad := cancunHeader(parent, 100, params.BlobTxBlobGasPerBlob)
		mutate(bad)
		if err := VerifyBFTCancunHeader(config, parent, bad); err == nil {
			t.Errorf("%s: the header is accepted", name)
		}
	}
	// the engines which have no beacon chain of their own do not support the fork at all: ethash and clique
	if err := VerifyNoCancun(config, header, "clique"); err == nil {
		t.Errorf("clique accepts a header of the fork")
	}
	if err := VerifyNoCancun(config, &types.Header{Number: big.NewInt(6), Time: 99}, "clique"); err != nil {
		t.Errorf("clique refuses a header before the fork: %v", err)
	}
	// a chain without the fork scheduled
	if err := VerifyNoCancun(cancunConfig(100), &types.Header{Number: big.NewInt(6), Time: 1}, "ethash"); err != nil {
		t.Errorf("ethash: %v", err)
	}
	// Cancun needs London: a chain at the fork time without London has no Cancun
	noLondon := *config
	noLondon.LondonBlock = nil
	if err := VerifyBFTCancunHeader(&noLondon, parent, &types.Header{Number: big.NewInt(6), Time: 200}); err != nil {
		t.Errorf("a chain without London has no Cancun: %v", err)
	}
}
