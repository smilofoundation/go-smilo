package params

import (
	"encoding/json"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

// The monadbft section reads from the genesis and is checked: at least four validators, none twice, none zero.
func TestMonadBFTConfig(t *testing.T) {
	var c ChainConfig
	in := `{"chainId":1,"monadbft":{"validators":["0x0100000000000000000000000000000000000000","0x0200000000000000000000000000000000000000","0x0300000000000000000000000000000000000000","0x0400000000000000000000000000000000000000"],"block-period":2,"round-timeout":900}}`
	if err := json.Unmarshal([]byte(in), &c); err != nil {
		t.Fatal(err)
	}
	if c.MonadBFT == nil || len(c.MonadBFT.Validators) != 4 || c.MonadBFT.BlockPeriod != 2 || c.MonadBFT.RoundTimeout != 900 {
		t.Fatalf("read %+v", c.MonadBFT)
	}
	if err := c.MonadBFT.Check(); err != nil {
		t.Fatal(err)
	}
	if c.String() == "" || c.MonadBFT.String() != "monadbft" {
		t.Fatalf("string %q", c.String())
	}
	a, b, d, e := common.Address{1}, common.Address{2}, common.Address{3}, common.Address{4}
	for name, tc := range map[string]struct {
		v  []common.Address
		ok bool
	}{
		"none": {nil, false}, "one": {[]common.Address{a}, false}, "three": {[]common.Address{a, b, d}, false}, "four": {[]common.Address{a, b, d, e}, true},
		"twice": {[]common.Address{a, b, d, a}, false}, "zero": {[]common.Address{a, b, d, {}}, false},
	} {
		if err := (&MonadBFTConfig{Validators: tc.v}).Check(); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	if out, _ := json.Marshal(&ChainConfig{}); json.Valid(out) && contains(string(out), `"monadbft"`) {
		t.Fatalf("a config without the section dumps it: %s", out)
	}
}
