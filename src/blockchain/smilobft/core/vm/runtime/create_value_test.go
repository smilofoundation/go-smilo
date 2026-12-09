package runtime

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// A contract which is created with a value holds that value, whatever IsSmilo says: the creator
// pays it, the new contract gets it, the zero address gets nothing. The chains without IsSmilo
// (the Ethereum presets, the test configurations) used to send it to the zero address.
func TestCreateCarriesTheValue(t *testing.T) {
	for _, isSmilo := range []bool{false, true} {
		var (
			origin = common.Address{1}
			value  = big.NewInt(5)
			cfg    = &Config{
				ChainConfig: &params.ChainConfig{
					ChainID:             big.NewInt(1),
					HomesteadBlock:      new(big.Int),
					EIP150Block:         new(big.Int),
					EIP155Block:         new(big.Int),
					EIP158Block:         new(big.Int),
					ByzantiumBlock:      new(big.Int),
					ConstantinopleBlock: new(big.Int),
					PetersburgBlock:     new(big.Int),
					IstanbulBlock:       new(big.Int),
					BerlinBlock:         new(big.Int),
					LondonBlock:         new(big.Int),
					IsSmilo:             isSmilo,
				},
				Origin: origin,
				Value:  value,
			}
		)
		cfg.State, _ = state.New(types.EmptyRootHash, state.NewDatabaseForTesting())
		cfg.State.SetBalance(origin, uint256.NewInt(100), new(big.Int), tracing.BalanceChangeUnspecified)

		// The deployment code is a single STOP: the creation succeeds with an empty contract.
		_, address, _, err := Create([]byte{0x00}, cfg, false)
		if err != nil {
			t.Fatalf("isSmilo=%v: create failed: %v", isSmilo, err)
		}
		if have := cfg.State.GetBalance(address); have.Cmp(uint256.MustFromBig(value)) != 0 {
			t.Errorf("isSmilo=%v: the contract holds %v, want %v", isSmilo, have, value)
		}
		if have := cfg.State.GetBalance(common.Address{}); have.Sign() != 0 {
			t.Errorf("isSmilo=%v: the zero address holds %v, want 0", isSmilo, have)
		}
		if have, want := cfg.State.GetBalance(origin), uint256.NewInt(95); have.Cmp(want) != 0 {
			t.Errorf("isSmilo=%v: the creator holds %v, want %v", isSmilo, have, want)
		}
	}
}
