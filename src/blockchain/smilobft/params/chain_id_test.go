package params

import (
	"math/big"
	"strings"
	"testing"
)

// Chain ID 1 is Ethereum's: the V of its EIP-155 transactions, 37 and 38, is the V of a private transaction, so a Smilo chain
// can not have it (#297).
func TestCheckChainID(t *testing.T) {
	for name, tc := range map[string]struct {
		config *ChainConfig
		ok     bool
	}{
		"smilo, ID 1":             {&ChainConfig{ChainID: big.NewInt(1), IsSmilo: true}, false},
		"smilo, ID 10":            {&ChainConfig{ChainID: big.NewInt(10), IsSmilo: true}, true},
		"smilo, ID 2":             {&ChainConfig{ChainID: big.NewInt(2), IsSmilo: true}, true},
		"smilo, ID 0":             {&ChainConfig{ChainID: big.NewInt(0), IsSmilo: true}, true},
		"smilo, no ID":            {&ChainConfig{IsSmilo: true}, true},
		"smilo, an ID of 2^64+1":  {&ChainConfig{ChainID: new(big.Int).Add(new(big.Int).Lsh(big.NewInt(1), 64), big.NewInt(1)), IsSmilo: true}, true},
		"ethereum, ID 1":          {&ChainConfig{ChainID: big.NewInt(1)}, true},
		"ethereum, ID 1, pow":     {&ChainConfig{ChainID: big.NewInt(1), NoSmiloPay: true, PoW: &PoWConfig{}}, true},
		"the config of mainnet":   {MainnetChainConfig, true},
		"the merged test config":  {MergedTestChainConfig, true},
		"the config of Smilo":     {SmiloTestChainConfig, true},
		"the config of the sport": {SportChainConfig, true},
	} {
		err := tc.config.CheckChainID()
		if tc.ok && err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if !tc.ok && (err == nil || !strings.Contains(err.Error(), "chain ID 1")) {
			t.Errorf("%s: the error is %v", name, err)
		}
	}
	if EthereumChainID != 1 {
		t.Fatalf("EthereumChainID is %d", EthereumChainID)
	}
}
