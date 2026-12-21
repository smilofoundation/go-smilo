package main

import (
	"os"
	"path/filepath"
	"strings"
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

// A genesis with chain ID 1 and isSmilo is refused: the V of the transactions of chain 1 (37 and 38) is the V of a private
// transaction (#297). The genesis of an Ethereum chain (noSmiloPay) can have the ID.
func TestLoadGenesisChainIDOne(t *testing.T) {
	load := func(config string) error {
		path := filepath.Join(t.TempDir(), "genesis.json")
		if err := os.WriteFile(path, []byte(`{"config":{`+config+`},"gasLimit":"0x1000000","difficulty":"0x1","alloc":{}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := loadGenesis(path)
		return err
	}
	for _, config := range []string{`"chainId":1`, `"chainId":1,"isSmilo":true`, `"chainId":1,"isSmilo":true,"noSmiloPay":false`} {
		if err := load(config); err == nil || !strings.Contains(err.Error(), "chain ID 1") {
			t.Errorf("%s: %v", config, err)
		}
	}
	for _, config := range []string{`"chainId":1,"noSmiloPay":true`, `"chainId":1,"noSmiloPay":true,"isSmilo":true`, `"chainId":1,"isSmilo":false`, `"chainId":2`, `"chainId":10,"isSmilo":true`} {
		if err := load(config); err != nil {
			t.Errorf("%s: %v", config, err)
		}
	}
}
