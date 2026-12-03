package params

import (
	"math/big"
	"testing"
)

// go-ethereum 1.9.24 has EIP-2929 (the gas repricing of state access) in the EVM, and 1.10.0
// has it in the Berlin fork, with typed transactions (EIP-2718, EIP-2930). It changes what a
// transaction costs, so neither Berlin nor the YOLO v3 test fork must be on in a network of
// go-smilo until a release says so: the access list was not tried with the private state.
func TestBerlinIsOffInEveryNetworkOfGoSmilo(t *testing.T) {
	far := new(big.Int).Lsh(big.NewInt(1), 62)
	for name, config := range map[string]*ChainConfig{
		"MainnetChainConfig":       MainnetChainConfig,
		"TestnetChainConfig":       TestnetChainConfig,
		"RinkebyChainConfig":       RinkebyChainConfig,
		"GoerliChainConfig":        GoerliChainConfig,
		"SportChainConfig":         SportChainConfig,
		"TestChainConfig":          TestChainConfig,
		"SmiloTestChainConfig":     SmiloTestChainConfig,
		"AllEthashProtocolChanges": AllEthashProtocolChanges,
		"AllCliqueProtocolChanges": AllCliqueProtocolChanges,
	} {
		if config.BerlinBlock != nil {
			t.Errorf("%s has BerlinBlock %v", name, config.BerlinBlock)
		}
		if config.YoloV3Block != nil {
			t.Errorf("%s has YoloV3Block %v", name, config.YoloV3Block)
		}
		if config.IsBerlin(far) {
			t.Errorf("%s has Berlin on", name)
		}
	}
}
