package misc

import (
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/misc/eip4844"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

func pragueConfig(cancun, prague uint64) *params.ChainConfig {
	config := cancunConfig(cancun)
	config.PragueTime = &prague
	return config
}

func pragueHeader(config *params.ChainConfig, parent *types.Header, time uint64) *types.Header {
	root := common.Hash{}
	excess := eip4844.CalcExcessBlobGas(config, parent, time)
	used := uint64(0)
	requests := types.EmptyRequestsHash
	return &types.Header{Number: new(big.Int).Add(parent.Number, big.NewInt(1)), Time: time, BlobGasUsed: &used, ExcessBlobGas: &excess,
		ParentBeaconRoot: &root, RequestsHash: &requests}
}

// The requests hash is in the header from the Prague fork on and not before (the engines of the BFT chains
// check it with the fields of the Cancun fork), and ethash and clique do not have the fork at all.
func TestVerifyPragueHeader(t *testing.T) {
	config := pragueConfig(0, 100)
	parent := cancunHeader(&types.Header{Number: big.NewInt(4), Time: 90}, 99, 0)
	parent.Number = big.NewInt(5)

	// before the fork a header of the Cancun fork has no requests hash
	before := cancunHeader(parent, 99, 0)
	if err := VerifyBFTCancunHeader(config, parent, before); err != nil {
		t.Errorf("a header before the fork: %v", err)
	}
	before.RequestsHash = &types.EmptyRequestsHash
	if err := VerifyBFTCancunHeader(config, parent, before); err == nil || !strings.Contains(err.Error(), "requestsHash") {
		t.Errorf("a header before the fork with a requests hash: have %v", err)
	}
	// from the fork on it has one, and its value is checked when the block is processed
	header := pragueHeader(config, parent, 100)
	if err := VerifyBFTCancunHeader(config, parent, header); err != nil {
		t.Errorf("a header of the fork: %v", err)
	}
	other := common.Hash{1}
	header.RequestsHash = &other
	if err := VerifyBFTCancunHeader(config, parent, header); err != nil {
		t.Errorf("the value of the requests hash is for the processing of the block: %v", err)
	}
	header.RequestsHash = nil
	if err := VerifyBFTCancunHeader(config, parent, header); err == nil || !strings.Contains(err.Error(), "requestsHash") {
		t.Errorf("a header of the fork without requests hash: have %v", err)
	}
	// the Prague fork keeps the rules of the Cancun fork for the rest of the header
	bad := pragueHeader(config, parent, 100)
	root := common.Hash{1}
	bad.ParentBeaconRoot = &root
	if err := VerifyBFTCancunHeader(config, parent, bad); err == nil {
		t.Errorf("a beacon root which is not the zero hash is accepted")
	}

	// ethash and clique do not support the fork
	if err := VerifyNoCancun(config, pragueHeader(config, parent, 100), "clique"); err == nil || !strings.Contains(err.Error(), "prague") {
		t.Errorf("clique accepts a header of the Prague fork: %v", err)
	}
	if err := VerifyNoPrague(config, &types.Header{Number: big.NewInt(6), Time: 99}, "ethash"); err != nil {
		t.Errorf("ethash refuses a header before the fork: %v", err)
	}
	if err := VerifyNoPrague(config, &types.Header{Number: big.NewInt(6), Time: 99, RequestsHash: &types.EmptyRequestsHash}, "ethash"); err == nil {
		t.Errorf("ethash accepts a requests hash before the fork")
	}
	// a chain without the Prague fork scheduled
	if err := VerifyNoCancun(cancunConfig(0), &types.Header{Number: big.NewInt(6), Time: 1 << 40, ParentBeaconRoot: nil}, "ethash"); err == nil {
		t.Errorf("ethash accepts a header of the Cancun fork")
	}
	// Prague needs London
	noLondon := *config
	noLondon.LondonBlock = nil
	if err := VerifyBFTCancunHeader(&noLondon, parent, &types.Header{Number: big.NewInt(6), Time: 200}); err != nil {
		t.Errorf("a chain without London has no Prague: %v", err)
	}
}
