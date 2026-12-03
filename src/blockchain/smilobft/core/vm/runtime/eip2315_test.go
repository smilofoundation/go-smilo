package runtime

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// go-ethereum 1.10.1 takes EIP-2315 (the subroutine opcodes BEGINSUB, JUMPSUB and RETURNSUB)
// out of the Berlin fork, and removes them. With the fork on they must be invalid opcodes,
// as before the fork: 1.10.0 had them in Berlin.
func TestSubroutineOpcodesAreNotInBerlin(t *testing.T) {
	contract := common.HexToAddress("0xc0de")
	for name, op := range map[string]vm.OpCode{"BEGINSUB": vm.OpCode(0x5c), "RETURNSUB": vm.OpCode(0x5d), "JUMPSUB": vm.OpCode(0x5e)} {
		for _, berlin := range []bool{false, true} {
			config := &params.ChainConfig{
				ChainID: big.NewInt(1), HomesteadBlock: big.NewInt(0), EIP150Block: big.NewInt(0),
				EIP155Block: big.NewInt(0), EIP158Block: big.NewInt(0), ByzantiumBlock: big.NewInt(0),
				ConstantinopleBlock: big.NewInt(0), PetersburgBlock: big.NewInt(0), IstanbulBlock: big.NewInt(0),
			}
			if berlin {
				config.BerlinBlock = big.NewInt(0)
			}
			statedb, err := state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
			require.NoError(t, err)
			// PUSH1 0, <op>: the opcode is reached with a valid stack
			statedb.SetCode(contract, []byte{byte(vm.PUSH1), 0, byte(op)})
			cfg := &Config{ChainConfig: config, State: statedb, GasLimit: 100000, BlockNumber: big.NewInt(1)}
			_, _, err = Call(contract, nil, cfg, false)
			require.Error(t, err, "%s, Berlin %v", name, berlin)
			assert.Contains(t, err.Error(), "invalid opcode", "%s, Berlin %v", name, berlin)
		}
	}
}
