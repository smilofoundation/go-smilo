// Package headertest runs the rules of eip1559.VerifyBFTGasHeader against the header verification of an engine, so
// that each engine shows that it has them.
package headertest

import (
	"errors"
	"math"
	"math/big"
	"strings"
	"testing"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/misc/eip1559"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// Verify is the header verification of an engine for a chain with the given configuration.
type Verify func(config *params.ChainConfig, header *types.Header) error

// Rules changes one field at a time of good, a child of parent which verify takes, on a chain without London and on
// one which has London from the block of good on.
func Rules(t *testing.T, config *params.ChainConfig, parent, good *types.Header, verify Verify) {
	t.Helper()
	if config.IsLondon(good.Number) {
		t.Fatal("the chain of the test has London already")
	}
	if err := verify(config, types.CopyHeader(good)); err != nil {
		t.Fatalf("the good header is refused: %v", err)
	}
	step := parent.GasLimit / params.GasLimitBoundDivisor
	if step < 2 {
		t.Fatalf("a parent with the gas limit %d has nothing to test", parent.GasLimit)
	}
	for name, test := range map[string]struct {
		change func(h *types.Header)
		want   string
	}{
		"the gas limit goes up too far":   {func(h *types.Header) { h.GasLimit = parent.GasLimit + step }, "invalid gas limit"},
		"the gas limit goes down too far": {func(h *types.Header) { h.GasLimit = parent.GasLimit - step }, "invalid gas limit"},
		"a gas limit of 2^62":             {func(h *types.Header) { h.GasLimit = 1 << 62 }, "invalid gas limit"},
		"a gas limit over the maximum":    {func(h *types.Header) { h.GasLimit = math.MaxUint64 }, "invalid gasLimit"},
		"more gas used than the limit":    {func(h *types.Header) { h.GasUsed = h.GasLimit + 1 }, "invalid gasUsed"},
		"a base fee before London":        {func(h *types.Header) { h.BaseFee = big.NewInt(params.InitialBaseFee) }, "invalid baseFee before fork"},
	} {
		header := types.CopyHeader(good)
		test.change(header)
		if err := verify(config, header); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: have %v, want %q", name, err, test.want)
		}
	}

	// an engine takes a block of number 0 for the genesis, and reads the low 64 bits of a number
	two64 := new(big.Int).Lsh(big.NewInt(1), 64)
	for name, number := range map[string]*big.Int{
		"number 0 and not the genesis": new(big.Int),
		"number 2^64":                  two64,
		"number 2^64 more":             new(big.Int).Add(two64, good.Number),
	} {
		header := types.CopyHeader(good)
		header.Number = number
		if err := verify(config, header); !errors.Is(err, consensus.ErrInvalidNumber) {
			t.Errorf("%s: have %v, want %v", name, err, consensus.ErrInvalidNumber)
		}
	}

	london := *config
	london.LondonBlock = new(big.Int).Set(good.Number)
	// the first London block: twice the gas limit of the parent and the initial base fee
	first := types.CopyHeader(good)
	first.GasLimit = parent.GasLimit * params.ElasticityMultiplier
	first.BaseFee = eip1559.CalcBaseFee(&london, parent)
	// the change of the fields breaks the seals of good: the header has to get past the rules of this package only
	if err := verify(&london, types.CopyHeader(first)); err != nil && (strings.Contains(err.Error(), "gas") || strings.Contains(err.Error(), "baseFee")) {
		t.Errorf("the first London block: %v", err)
	}
	for name, test := range map[string]struct {
		change func(h *types.Header)
		want   string
	}{
		"London without a base fee":     {func(h *types.Header) { h.BaseFee = nil }, "header is missing baseFee"},
		"London with another base fee":  {func(h *types.Header) { h.BaseFee = big.NewInt(1) }, "invalid baseFee"},
		"London without the elasticity": {func(h *types.Header) { h.GasLimit = parent.GasLimit }, "invalid gas limit"},
	} {
		header := types.CopyHeader(first)
		test.change(header)
		if err := verify(&london, header); err == nil || !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: have %v, want %q", name, err, test.want)
		}
	}
}

// WithoutBaseFee turns London on in config from the block of header, a child of parent which was built without London,
// and returns header as a London block which has no base fee: a proposal of it panicked the node which executed it. The
// engine has to refuse it with the error of CheckRefused.
func WithoutBaseFee(t *testing.T, config *params.ChainConfig, parent, header *types.Header) *types.Header {
	t.Helper()
	if config.LondonBlock != nil {
		t.Fatal("the chain of the test has London already")
	}
	config.LondonBlock = new(big.Int).Set(header.Number)
	t.Cleanup(func() { config.LondonBlock = nil }) // some tests share the configuration
	bad := types.CopyHeader(header)
	bad.GasLimit = parent.GasLimit * params.ElasticityMultiplier
	bad.BaseFee = nil
	return bad
}

// CheckRefused fails unless err is the refusal of a header without a base fee.
func CheckRefused(t *testing.T, err error) {
	t.Helper()
	if err == nil || !strings.Contains(err.Error(), "header is missing baseFee") {
		t.Fatalf("a London proposal without a base fee: have %v", err)
	}
}
