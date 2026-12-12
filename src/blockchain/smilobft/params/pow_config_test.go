package params

import (
	"encoding/json"
	"math/big"
	"testing"
)

// The pow section of the genesis is read, an Ethereum chain only, and the fork block of Etchash cannot change once the chain
// has passed it.
func TestPoWConfig(t *testing.T) {
	var c ChainConfig
	if err := json.Unmarshal([]byte(`{"chainId":61,"noSmiloPay":true,"pow":{"ecip1099Block":11700000}}`), &c); err != nil {
		t.Fatal(err)
	}
	if c.PoW == nil || c.PoW.ECIP1099Block.Uint64() != 11700000 || *c.PoW.ForkBlock() != 11700000 {
		t.Fatalf("read %+v", c.PoW)
	}
	if err := c.CheckPoW(); err != nil {
		t.Fatal(err)
	}
	if c.PoW.String() != "pow (etchash)" || (&PoWConfig{}).String() != "pow (ethash)" || (*PoWConfig)(nil).ForkBlock() != nil {
		t.Fatal("strings")
	}
	for name, bad := range map[string]ChainConfig{
		"no noSmiloPay": {PoW: &PoWConfig{}},
		"isSmilo":       {NoSmiloPay: true, IsSmilo: true, PoW: &PoWConfig{}},
		"negative":      {NoSmiloPay: true, PoW: &PoWConfig{ECIP1099Block: big.NewInt(-5)}},
		"not an epoch":  {NoSmiloPay: true, PoW: &PoWConfig{ECIP1099Block: big.NewInt(100000)}},
		"over 64 bits":  {NoSmiloPay: true, PoW: &PoWConfig{ECIP1099Block: new(big.Int).Lsh(big.NewInt(60000), 64)}},
	} {
		if err := bad.CheckPoW(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, ok := range []int64{0, 60000, 2_520_000, 11_700_000} {
		if err := (&ChainConfig{NoSmiloPay: true, PoW: &PoWConfig{ECIP1099Block: big.NewInt(ok)}}).CheckPoW(); err != nil {
			t.Errorf("fork block %d refused: %v", ok, err)
		}
	}
	if err := (&ChainConfig{}).CheckPoW(); err != nil {
		t.Fatal("a chain without the section is not checked")
	}
	if (&ChainConfig{PoW: &PoWConfig{}}).String() == "" {
		t.Fatal("string")
	}
	// the fork block is a fork: once the chain is past it, a config which moves it is refused
	a := &ChainConfig{PoW: &PoWConfig{ECIP1099Block: big.NewInt(100)}}
	b := &ChainConfig{PoW: &PoWConfig{ECIP1099Block: big.NewInt(200)}}
	if err := a.CheckCompatible(b, 150, 0, false); err == nil {
		t.Fatal("the fork block moved after the chain passed it")
	}
	if err := a.CheckCompatible(b, 50, 0, false); err != nil {
		t.Fatalf("not yet passed: %v", err)
	}
}
