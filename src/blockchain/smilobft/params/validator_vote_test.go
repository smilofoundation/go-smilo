package params

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

// The block of the validator votes and their epoch can change while the chain has not passed that block, and not after.
func TestValidatorVoteCompatible(t *testing.T) {
	chain := func(engine string, block int64, epoch uint64) *ChainConfig {
		c := &ChainConfig{ChainID: big.NewInt(10)}
		var from *big.Int
		if block >= 0 {
			from = big.NewInt(block)
		}
		if engine == "qbft" {
			c.QBFT = &QBFTConfig{ValidatorVoteBlock: from, Epoch: epoch}
		} else {
			c.HotStuff = &HotStuffConfig{ValidatorVoteBlock: from, Epoch: epoch}
		}
		return c
	}
	for _, engine := range []string{"qbft", "hotstuff"} {
		for name, c := range map[string]struct {
			old, new   *ChainConfig
			head       int64
			compatible bool
		}{
			"scheduled later":                {chain(engine, -1, 0), chain(engine, 100, 0), 50, true},
			"scheduled in the past":          {chain(engine, -1, 0), chain(engine, 100, 0), 150, false},
			"moved before it":                {chain(engine, 100, 0), chain(engine, 200, 0), 50, true},
			"moved after it":                 {chain(engine, 100, 0), chain(engine, 200, 0), 150, false},
			"removed after it":               {chain(engine, 100, 0), chain(engine, -1, 0), 150, false},
			"epoch changed before it":        {chain(engine, 100, 10), chain(engine, 100, 20), 50, true},
			"epoch changed after it":         {chain(engine, 100, 10), chain(engine, 100, 20), 150, false},
			"the default epoch named":        {chain(engine, 100, 0), chain(engine, 100, 30000), 150, true},
			"epoch of a chain without votes": {chain(engine, -1, 10), chain(engine, -1, 20), 150, true},
			"nothing changed":                {chain(engine, 100, 10), chain(engine, 100, 10), 150, true},
		} {
			err := c.old.checkValidatorVoteCompatible(c.new, big.NewInt(c.head))
			if (err == nil) != c.compatible {
				t.Errorf("%s, %s: %v", engine, name, err)
			}
			// through the check of the whole config
			if err := c.old.checkCompatible(c.new, big.NewInt(c.head), 0, false); (err == nil) != c.compatible {
				t.Errorf("%s, %s (whole config): %v", engine, name, err)
			}
		}
	}
	if _, _, ok := (&ChainConfig{}).ValidatorVoting(); ok {
		t.Error("a chain without one of the two engines has validator voting")
	}
}

// The block of the BLS certificates and its keys can change while the chain has not passed that block, and not after.
func TestBLSCompatible(t *testing.T) {
	chain := func(block int64, epoch uint64, key byte) *ChainConfig {
		h := &HotStuffConfig{Epoch: epoch}
		if block >= 0 {
			h.BLSBlock = big.NewInt(block)
		}
		if key != 0 {
			h.BLSKeys = map[common.Address]BLSKey{{1}: {Key: []byte{key}, Proof: []byte{key}}}
		}
		return &ChainConfig{ChainID: big.NewInt(10), HotStuff: h}
	}
	for name, c := range map[string]struct {
		old, new   *ChainConfig
		head       int64
		compatible bool
	}{
		"scheduled later":         {chain(-1, 0, 0), chain(100, 0, 1), 50, true},
		"scheduled in the past":   {chain(-1, 0, 0), chain(100, 0, 1), 150, false},
		"moved after it":          {chain(100, 0, 1), chain(200, 0, 1), 150, false},
		"keys changed before it":  {chain(100, 0, 1), chain(100, 0, 2), 50, true},
		"keys changed after it":   {chain(100, 0, 1), chain(100, 0, 2), 150, false},
		"keys removed after it":   {chain(100, 0, 1), chain(100, 0, 0), 150, false},
		"epoch changed after it":  {chain(100, 10, 1), chain(100, 20, 1), 150, false},
		"epoch changed before it": {chain(100, 10, 1), chain(100, 20, 1), 50, true},
		"nothing changed":         {chain(100, 10, 1), chain(100, 10, 1), 150, true},
	} {
		if err := c.old.checkCompatible(c.new, big.NewInt(c.head), 0, false); (err == nil) != c.compatible {
			t.Errorf("%s: %v", name, err)
		}
	}
}
