package params

import (
	"math/big"
	"testing"
)

// go-ethereum 1.9.24 has EIP-2929 (the gas repricing of state access) in the EVM, 1.10.0 has it
// in the Berlin fork with typed transactions (EIP-2718, EIP-2930), and 1.10.4 has EIP-1559 (the
// base fee, the fee cap and the tip) in the London fork. They change what a transaction costs
// and who gets it: SmiloPay and the coin of go-smilo (docs/fees.md) are not designed for them, and
// the access list and the dynamic fee were not tried with the private state. Neither Berlin nor
// London must be on in a network of go-smilo until a release says so.
func TestBerlinAndLondonAreOffInEveryNetworkOfGoSmilo(t *testing.T) {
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
		if config.LondonBlock != nil {
			t.Errorf("%s has LondonBlock %v", name, config.LondonBlock)
		}
		if config.IsBerlin(far) {
			t.Errorf("%s has Berlin on", name)
		}
		if config.IsLondon(far) {
			t.Errorf("%s has London on", name)
		}
	}
}
