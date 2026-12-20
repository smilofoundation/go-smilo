package eip1559

import (
	"math/big"
	"strings"
	"testing"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

func TestVerifyBFTGasHeader(t *testing.T) {
	const min = params.MinGasLimit // of a chain with SmiloPay
	smilo := &params.ChainConfig{}
	ethereum := &params.ChainConfig{NoSmiloPay: true}
	london := &params.ChainConfig{LondonBlock: big.NewInt(0)}

	header := func(number int64, limit uint64, baseFee int64) *types.Header {
		h := &types.Header{Number: big.NewInt(number), GasLimit: limit}
		if baseFee >= 0 {
			h.BaseFee = big.NewInt(baseFee)
		}
		return h
	}
	step := func(limit uint64) uint64 { return limit/params.GasLimitBoundDivisor - 1 }

	for name, test := range map[string]struct {
		config        *params.ChainConfig
		parent, child *types.Header
		want          string // "" for a header which is taken
	}{
		"the same limit":                       {smilo, header(1, min, -1), header(2, min, -1), ""},
		"one step up":                          {smilo, header(1, 2*min, -1), header(2, 2*min+step(2*min), -1), ""},
		"one step down":                        {smilo, header(1, 2*min, -1), header(2, 2*min-step(2*min), -1), ""},
		"more than a step up":                  {smilo, header(1, 2*min, -1), header(2, 2*min+step(2*min)+1, -1), "invalid gas limit"},
		"under the minimum of the chain":       {smilo, header(1, min, -1), header(2, min-1, -1), "invalid gas limit"},
		"a chain which starts low climbs":      {smilo, header(1, 30_000_000, -1), header(2, 30_000_000+step(30_000_000), -1), ""},
		"a chain which starts low can go down": {smilo, header(1, 30_000_000, -1), header(2, 30_000_000-step(30_000_000), -1), ""},
		"no jump to the minimum":               {smilo, header(1, 30_000_000, -1), header(2, min, -1), "invalid gas limit"},
		"under 5000":                           {ethereum, header(1, 5000, -1), header(2, 4999, -1), "invalid gas limit"},
		"a genesis under 5000":                 {ethereum, header(1, 4000, -1), header(2, 4000, -1), ""},
		"a parent with no step":                {ethereum, header(1, 1023, -1), header(2, 1023, -1), "invalid gas limit"},
		// the parent is a header which nobody verified (a batch): CalcBaseFee divides by half of its limit
		"a parent with a gas limit of 1":      {london, &types.Header{Number: big.NewInt(1), GasLimit: 1, GasUsed: 1, BaseFee: big.NewInt(1)}, header(2, 1, 1), "invalid gas limit"},
		"a London parent without a base fee":  {london, header(1, 2*min, -1), header(2, 2*min, 1), "parent header is missing baseFee"},
		"the base fee of the parent's blocks": {london, header(1, 2*min, 1_000_000_000), header(2, 2*min, 875_000_000), ""},
	} {
		err := VerifyBFTGasHeader(test.config, test.parent, test.child)
		switch {
		case test.want == "" && err != nil:
			t.Errorf("%s: %v", name, err)
		case test.want != "" && (err == nil || !strings.Contains(err.Error(), test.want)):
			t.Errorf("%s: have %v, want %q", name, err, test.want)
		}
	}
}
