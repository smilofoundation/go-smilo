package vm

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The four ways of calling (CALL, CALLCODE, DELEGATECALL, STATICCALL) run what is at
// the address, with the state it lives in, and give back the gas which is left.
// go-ethereum 1.9.17 rewrote them, and our additions sit around them: the choice of
// the private or public state, and the precompiles of the Autonity contract.
func TestCallVariants(t *testing.T) {
	var (
		returns42  = common.FromHex("0x602a60005260206000f3") // MSTORE 42, RETURN 32 bytes: 18 gas
		reverts    = common.FromHex("0x60006000fd")           // REVERT with no data: 6 gas
		invalid    = common.FromHex("0xfe")                   // INVALID: all gas
		identity   = common.BytesToAddress([]byte{4})         // precompile: 15 + 3 per word
		caller     = AccountRef(common.HexToAddress("0xca11e5"))
		noCode     = common.HexToAddress("0x0c0de0")
		private    = map[string][]byte{"0xaa01": returns42, "0xaa02": reverts, "0xaa03": invalid}
		input      = []byte{1, 2, 3}
		startGas   = uint64(100000)
		expectWord = common.LeftPadBytes([]byte{42}, 32)
	)
	type call func(w *privateWorld, to common.Address, in []byte) ([]byte, uint64, error)
	variants := map[string]call{
		"CALL": func(w *privateWorld, to common.Address, in []byte) ([]byte, uint64, error) {
			return w.evm.Call(caller, to, in, startGas, new(uint256.Int), w.isPrivate(to))
		},
		"CALLCODE": func(w *privateWorld, to common.Address, in []byte) ([]byte, uint64, error) {
			return w.evm.CallCode(caller, to, in, startGas, new(uint256.Int), w.isPrivate(to))
		},
		"DELEGATECALL": func(w *privateWorld, to common.Address, in []byte) ([]byte, uint64, error) {
			// a delegated call takes the caller of the contract which calls, so that is a contract
			parent := NewContract(caller, caller, new(uint256.Int), startGas)
			calling := NewContract(parent, AccountRef(common.HexToAddress("0xca11ee")), new(uint256.Int), startGas)
			return w.evm.DelegateCall(calling, to, in, startGas, w.isPrivate(to))
		},
		"STATICCALL": func(w *privateWorld, to common.Address, in []byte) ([]byte, uint64, error) {
			return w.evm.StaticCall(caller, to, in, startGas, w.isPrivate(to))
		},
	}
	for name, do := range variants {
		do := do
		t.Run(name, func(t *testing.T) {
			w := newPrivateWorld(t)
			for addr, code := range private {
				a := common.HexToAddress(addr)
				w.private.CreateAccount(a)
				w.private.SetCode(a, code)
			}

			// code which lives in the private state only
			ret, left, err := do(w, common.HexToAddress("0xaa01"), nil)
			require.NoError(t, err)
			assert.Equal(t, expectWord, ret)
			assert.Equal(t, startGas-18, left)

			// a revert gives the gas which is left back
			_, left, err = do(w, common.HexToAddress("0xaa02"), nil)
			assert.Equal(t, ErrExecutionReverted, err)
			assert.Equal(t, startGas-6, left)

			// any other failure takes all of it
			_, left, err = do(w, common.HexToAddress("0xaa03"), nil)
			assert.Error(t, err)
			assert.Equal(t, uint64(0), left)

			// a precompile, which no state holds
			ret, left, err = do(w, identity, input)
			require.NoError(t, err)
			assert.Equal(t, input, ret)
			assert.Equal(t, startGas-18, left)

			// an account with no code: nothing runs and no gas is used
			ret, left, err = do(w, noCode, nil)
			require.NoError(t, err)
			assert.Empty(t, ret)
			assert.Equal(t, startGas, left)
		})
	}
}
