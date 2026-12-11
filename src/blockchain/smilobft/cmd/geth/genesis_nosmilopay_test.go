package main

import (
	"os"
	"path/filepath"
	"testing"
)

// A genesis file of go-ethereum has no isSmilo, isGas and isGasRefunded, which default to true in go-smilo. A chain
// with noSmiloPay is an Ethereum chain: gas is charged (isGas on) and never refunded, and the rules of Smilo are off,
// whatever the file says.
func TestLoadGenesisNoSmiloPay(t *testing.T) {
	load := func(config string) (isSmilo, isGas, isRefunded bool) {
		path := filepath.Join(t.TempDir(), "genesis.json")
		if err := os.WriteFile(path, []byte(`{"config":{"chainId":7771,`+config+`},"gasLimit":"0x1000000","difficulty":"0x1","alloc":{}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		genesis, err := loadGenesis(path)
		if err != nil {
			t.Fatal(err)
		}
		return genesis.Config.IsSmilo, genesis.Config.IsGas, genesis.Config.IsGasRefunded
	}
	if a, b, c := load(`"homesteadBlock":0`); !a || !b || !c {
		t.Errorf("a genesis without the keys has isSmilo, isGas and isGasRefunded on: %v %v %v", a, b, c)
	}
	for _, config := range []string{`"noSmiloPay":true`, `"noSmiloPay":true,"isSmilo":true,"isGas":true,"isGasRefunded":true`} {
		if a, b, c := load(config); a || !b || c {
			t.Errorf("%s: isSmilo, isGas, isGasRefunded are %v %v %v, want false true false", config, a, b, c)
		}
	}
}
