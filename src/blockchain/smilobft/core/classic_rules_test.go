package core

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// classicCall runs one message through the state transition of the real chain config of Ethereum Classic at a block, with the
// state of the accounts given, and returns the result and the error. The coinbase is a fresh account.
func classicCall(t *testing.T, block int64, setup func(*state.StateDB), to *common.Address, data []byte) (*ExecutionResult, error, *state.StateDB) {
	t.Helper()
	cfg := params.ClassicChainConfig
	statedb, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	from := common.HexToAddress("0x1000000000000000000000000000000000000001")
	statedb.SetBalance(from, uint256.MustFromBig(new(big.Int).Mul(big.NewInt(1000000), big.NewInt(params.Ether))), big.NewInt(0), tracing.BalanceChangeUnspecified)
	if setup != nil {
		setup(statedb)
	}
	evm := vm.NewEVM(vm.BlockContext{
		CanTransfer: CanTransfer, Transfer: Transfer, GetHash: func(uint64) common.Hash { return common.Hash{} },
		Coinbase: common.HexToAddress("0xc0ffee"), BlockNumber: big.NewInt(block), Time: big.NewInt(1_700_000_000), GasLimit: 30_000_000,
		Difficulty: big.NewInt(1),
	}, vm.TxContext{Origin: from, GasPrice: big.NewInt(1)}, statedb, statedb, cfg, vm.Config{})
	msg := newTestMessage(from, to, 0, new(big.Int), 10_000_000, big.NewInt(1), big.NewInt(1), big.NewInt(1), data, nil, true)
	result, err := ApplyMessage(evm, msg, new(GasPool).AddGas(30_000_000))
	return result, err, statedb
}

// The rules of Mystique and Spiral in the state transition and the EVM of a classic chain, each with a transaction whose gas or result
// differs by the rule, and the exact numbers (worked out by hand in the comments).
func TestClassicRulesInTheEVM(t *testing.T) {
	const (
		beforeMystique, mystique = 14_524_999, 14_525_000
		beforeSpiral, spiral     = 19_249_999, 19_250_000
	)
	// 1. EIP-3529: the refund of clearing 10 slots, and the cap of the refund. The code: for each i, SSTORE(i, 0): PUSH1 0, PUSH1 i,
	// SSTORE. Each slot held 1. A cold clear costs 2100 + 2900 = 5000 and the two pushes 6: 5006. Ten of them: 50060, plus 21000
	// = 71060 before the refund. London's refund of a clear is 4800 under EIP-3529 and 15000 before; the cap is a fifth of the gas
	// used with EIP-3529 and a half before.
	//   before Mystique: min(10 x 15000, 71060/2 = 35530) = 35530  -> used 35530
	//   after Mystique:  min(10 x 4800 = 48000, 71060/5 = 14212) = 14212 -> used 56848
	clearer := common.HexToAddress("0xc1ea")
	var code []byte
	for i := byte(0); i < 10; i++ {
		code = append(code, 0x60, 0x00, 0x60, i, 0x55)
	}
	code = append(code, 0x00)
	setupClearer := func(s *state.StateDB) {
		s.SetCode(clearer, code)
		for i := byte(0); i < 10; i++ {
			s.SetState(clearer, common.BigToHash(big.NewInt(int64(i))), common.BigToHash(big.NewInt(1)))
		}
		s.Commit(0, false)
	}
	for block, want := range map[int64]uint64{beforeMystique: 35530, mystique: 56848} {
		res, err, _ := classicCall(t, block, setupClearer, &clearer, nil)
		require.NoError(t, err)
		require.False(t, res.Failed())
		require.Equal(t, want, res.UsedGas, "gas used at block %d", block)
	}

	// 2. EIP-3541: the code which starts with 0xEF is refused from Mystique, by a creation transaction, by CREATE and by CREATE2.
	initcode := []byte{0x60, 0xef, 0x60, 0x00, 0x53, 0x60, 0x01, 0x60, 0x00, 0xf3} // returns the code 0xEF
	for block, refused := range map[int64]bool{beforeMystique: false, mystique: true} {
		res, err, _ := classicCall(t, block, nil, nil, initcode)
		require.NoError(t, err)
		require.Equal(t, refused, res.Failed(), "creation transaction at block %d", block)
	}
	// the factories: they put the initcode in memory (PUSH10, MSTORE at 0: the bytes sit at 22..31) and create from it, and return
	// the address which the creation gave (zero when it failed)
	push10 := append([]byte{0x69}, initcode...)
	factory := func(create2 bool) []byte {
		c := append(append([]byte{}, push10...), 0x60, 0x00, 0x52) // PUSH10 initcode; PUSH1 0; MSTORE
		if create2 {
			c = append(c, 0x60, 0x00, 0x60, 0x0a, 0x60, 0x16, 0x60, 0x00, 0xf5) // salt 0, size 10, offset 22, value 0, CREATE2
		} else {
			c = append(c, 0x60, 0x0a, 0x60, 0x16, 0x60, 0x00, 0xf0) // size 10, offset 22, value 0, CREATE
		}
		return append(c, 0x60, 0x00, 0x52, 0x60, 0x20, 0x60, 0x00, 0xf3) // MSTORE the address at 0, RETURN 32 bytes
	}
	for name, create2 := range map[string]bool{"CREATE": false, "CREATE2": true} {
		fa := common.HexToAddress("0xfac7")
		for block, refused := range map[int64]bool{beforeMystique: false, mystique: true} {
			res, err, _ := classicCall(t, block, func(s *state.StateDB) { s.SetCode(fa, factory(create2)) }, &fa, nil)
			require.NoError(t, err)
			require.False(t, res.Failed(), "%s at block %d", name, block)
			created := new(big.Int).SetBytes(res.ReturnData)
			require.Equal(t, refused, created.Sign() == 0, "%s at block %d: the address is %x", name, block, res.ReturnData)
		}
	}

	// 3. EIP-3651: the coinbase is warm from Spiral. COINBASE BALANCE POP STOP: 2 + (2600 cold | 100 warm) + 2, on 21000.
	probe := common.HexToAddress("0xb01d")
	for block, want := range map[int64]uint64{beforeSpiral: 21000 + 2 + 2600 + 2, spiral: 21000 + 2 + 100 + 2} {
		res, err, _ := classicCall(t, block, func(s *state.StateDB) { s.SetCode(probe, []byte{0x41, 0x31, 0x50, 0x00}); s.Commit(0, false) }, &probe, nil)
		require.NoError(t, err)
		require.Equal(t, want, res.UsedGas, "warm coinbase at block %d", block)
	}

	// 4. EIP-3855: PUSH0 (0x5f) is an invalid opcode before Spiral.
	pusher := common.HexToAddress("0x5f5f")
	for block, failed := range map[int64]bool{beforeSpiral: true, spiral: false} {
		res, err, _ := classicCall(t, block, func(s *state.StateDB) { s.SetCode(pusher, []byte{0x5f, 0x00}); s.Commit(0, false) }, &pusher, nil)
		require.NoError(t, err)
		require.Equal(t, failed, res.Failed(), "PUSH0 at block %d", block)
	}

	// 5. EIP-3860: the initcode of a creation transaction costs 2 gas a word from Spiral, and is limited to 49152 bytes.
	// 64 zero bytes (two words): 53000 + 64 x 4 (a zero byte costs 4) = 53256 before, + 2 x 2 = 53260 after. The code is STOPs: no deposit.
	data := make([]byte, 64)
	for block, want := range map[int64]uint64{beforeSpiral: 53256, spiral: 53260} {
		res, err, _ := classicCall(t, block, nil, nil, data)
		require.NoError(t, err)
		require.Equal(t, want, res.UsedGas, "initcode gas at block %d", block)
	}
	big := make([]byte, params.MaxInitCodeSize+1)
	_, err, _ := classicCall(t, beforeSpiral, nil, nil, big)
	require.NoError(t, err, "no limit of the initcode before Spiral")
	_, err, _ = classicCall(t, spiral, nil, nil, big)
	require.Error(t, err)
	require.Contains(t, err.Error(), "max initcode size exceeded")
}
