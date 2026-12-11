package misc

import (
	"testing"

	"go-smilo/src/blockchain/smilobft/params"
)

// The lowest gas limit of go-smilo is high (180 million); a chain without SmiloPay is an Ethereum chain, which has
// go-ethereum's (5000), so a block of an Ethereum network is not refused for its gas limit.
func TestVerifyGaslimitMinimum(t *testing.T) {
	smilo := &params.ChainConfig{}
	ethereum := &params.ChainConfig{NoSmiloPay: true}

	// the gas limit of Ethereum's networks, and of go-ethereum's developer chain
	for _, limit := range []uint64{30_000_000, 11_500_000, 60_000_000} {
		if err := VerifyGaslimit(ethereum, limit, limit); err != nil {
			t.Errorf("ethereum chain, gas limit %d: %v", limit, err)
		}
		if err := VerifyGaslimit(smilo, limit, limit); err == nil {
			t.Errorf("go-smilo chain, gas limit %d: below its floor and accepted", limit)
		}
	}
	// the floor of Ethereum is 5000
	if err := VerifyGaslimit(ethereum, 5000, 5000); err != nil {
		t.Errorf("ethereum chain at its floor: %v", err)
	}
	if err := VerifyGaslimit(ethereum, 5001, 4999); err == nil {
		t.Error("ethereum chain below its floor accepted")
	}
	// go-smilo's own floor is unchanged
	if err := VerifyGaslimit(smilo, params.MinGasLimit, params.MinGasLimit); err != nil {
		t.Errorf("go-smilo chain at its floor: %v", err)
	}
	// the bound of a step is the same on both
	if err := VerifyGaslimit(ethereum, 30_000_000, 30_000_000+30_000_000/params.GasLimitBoundDivisor); err == nil {
		t.Error("a step of the bound or more is accepted")
	}
}
