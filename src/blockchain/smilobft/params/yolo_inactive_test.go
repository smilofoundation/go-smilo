package params

import (
	"math/big"
	"testing"
)

// go-ethereum 1.9.24 has EIP-2929 (the YOLO v2 gas repricing) in the EVM, switched on by
// YoloV2Block. It changes what a transaction costs, so it must not be on in a network of
// go-smilo until a release says so: the access list was not tried with the private state.
func TestYoloV2IsOffInEveryNetworkOfGoSmilo(t *testing.T) {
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
		if config.YoloV2Block != nil {
			t.Errorf("%s has YoloV2Block %v", name, config.YoloV2Block)
		}
		if config.IsYoloV2(far) {
			t.Errorf("%s has YOLO v2 on", name)
		}
	}
}
