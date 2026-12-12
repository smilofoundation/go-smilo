package params

import (
	"encoding/json"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

// The jolteon section reads from the genesis and is checked: one validator or at least four, none twice, none zero.
func TestJolteonConfig(t *testing.T) {
	var c ChainConfig
	in := `{"chainId":1,"jolteon":{"validators":["0x0100000000000000000000000000000000000000","0x0200000000000000000000000000000000000000","0x0300000000000000000000000000000000000000","0x0400000000000000000000000000000000000000"],"block-period":2,"round-timeout":900}}`
	if err := json.Unmarshal([]byte(in), &c); err != nil {
		t.Fatal(err)
	}
	if c.Jolteon == nil || len(c.Jolteon.Validators) != 4 || c.Jolteon.BlockPeriod != 2 || c.Jolteon.RoundTimeout != 900 {
		t.Fatalf("read %+v", c.Jolteon)
	}
	if err := c.Jolteon.Check(); err != nil {
		t.Fatal(err)
	}
	if c.String() == "" || c.Jolteon.String() != "jolteon" {
		t.Fatalf("string %q", c.String())
	}
	a, b, d, e := common.Address{1}, common.Address{2}, common.Address{3}, common.Address{4}
	for name, tc := range map[string]struct {
		v  []common.Address
		ok bool
	}{
		"none": {nil, false}, "one": {[]common.Address{a}, true}, "two": {[]common.Address{a, b}, false}, "three": {[]common.Address{a, b, d}, false},
		"four": {[]common.Address{a, b, d, e}, true}, "twice": {[]common.Address{a, b, d, a}, false}, "zero": {[]common.Address{a, b, d, {}}, false},
	} {
		if err := (&JolteonConfig{Validators: tc.v}).Check(); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
	if out, _ := json.Marshal(&ChainConfig{}); json.Valid(out) && contains(string(out), `"jolteon"`) {
		t.Fatalf("a config without the section dumps it: %s", out)
	}
}
