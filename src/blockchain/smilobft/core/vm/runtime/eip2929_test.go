package runtime

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/params"
)

// EIP-2929 (go-ethereum 1.9.24, switched on by BerlinBlock since 1.10.0) makes the first access of a
// storage slot cost 2100 gas and the next ones 100, where SLOAD cost 800 each since
// Istanbul. Code which reads one slot twice costs 2100+100 against 800+800: 600 more.
// It is off in every network of go-smilo: this tests that the switch works at all.
func TestEIP2929SloadGas(t *testing.T) {
	// PUSH1 0, SLOAD, POP, PUSH1 0, SLOAD, POP, STOP
	code := common.FromHex("0x600054506000545000")
	contract := common.HexToAddress("0xc0de")

	used := func(yolo bool) uint64 {
		config := &params.ChainConfig{
			ChainID: big.NewInt(1), HomesteadBlock: big.NewInt(0), EIP150Block: big.NewInt(0),
			EIP155Block: big.NewInt(0), EIP158Block: big.NewInt(0), ByzantiumBlock: big.NewInt(0),
			ConstantinopleBlock: big.NewInt(0), PetersburgBlock: big.NewInt(0), IstanbulBlock: big.NewInt(0),
		}
		if yolo {
			config.BerlinBlock = big.NewInt(0)
		}
		statedb, err := state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
		require.NoError(t, err)
		statedb.SetCode(contract, code)
		cfg := &Config{ChainConfig: config, State: statedb, GasLimit: 100000, BlockNumber: big.NewInt(1)}
		_, left, err := Call(contract, nil, cfg, false)
		require.NoError(t, err)
		return 100000 - left
	}

	istanbul, yolo := used(false), used(true)
	assert.Equal(t, uint64(600), yolo-istanbul, "gas used: %d with EIP-2929, %d without", yolo, istanbul)
}
