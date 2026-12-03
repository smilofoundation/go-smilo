package vm

import (
	"math/big"
	"testing"

	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/params"
)

// MULMOD and ADDMOD with a modulus of 0 give 0 and must not stop the node.
// go-ethereum 1.9.16 and 1.9.17 crashed in block processing on mulmod(a, b, 0),
// in version 1.1.0 of the uint256 library (CVE-2020-26242). Anyone can send a
// transaction which does this.
func TestModuloByZeroAndLargeValues(t *testing.T) {
	maxUint := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	seven := big.NewInt(7)
	for _, test := range []struct {
		name    string
		op      executionFunc
		x, y, m *big.Int
		want    *big.Int
	}{
		{"mulmod by zero", opMulmod, big.NewInt(5), big.NewInt(3), big.NewInt(0), big.NewInt(0)},
		{"mulmod of zero by zero", opMulmod, big.NewInt(0), big.NewInt(0), big.NewInt(0), big.NewInt(0)},
		{"mulmod of the largest values by zero", opMulmod, maxUint, maxUint, big.NewInt(0), big.NewInt(0)},
		{"mulmod of the largest values", opMulmod, maxUint, maxUint, seven, new(big.Int).Mod(new(big.Int).Mul(maxUint, maxUint), seven)},
		{"mulmod above 256 bits before the reduction", opMulmod, maxUint, big.NewInt(3), maxUint, big.NewInt(0)},
		{"addmod by zero", opAddmod, big.NewInt(5), big.NewInt(3), big.NewInt(0), big.NewInt(0)},
		{"addmod of the largest values", opAddmod, maxUint, maxUint, seven, new(big.Int).Mod(new(big.Int).Add(maxUint, maxUint), seven)},
	} {
		var (
			env            = NewEVM(BlockContext{}, TxContext{}, nil, nil, params.TestChainConfig, Config{})
			stack          = newstack()
			evmInterpreter = NewEVMInterpreter(env, env.vmConfig)
			pc             = uint64(0)
		)
		// the modulus goes first and the first operand last, as the opcode pops them
		for _, v := range []*big.Int{test.m, test.y, test.x} {
			item, _ := uint256.FromBig(v)
			stack.push(item)
		}
		if _, err := test.op(&pc, evmInterpreter, &ScopeContext{nil, stack, nil}, false); err != nil {
			t.Fatalf("%s: %v", test.name, err)
		}
		if len(stack.data) != 1 {
			t.Fatalf("%s: %d items left on the stack, want 1", test.name, len(stack.data))
		}
		got := stack.pop()
		if got.ToBig().Cmp(test.want) != 0 {
			t.Errorf("%s: have %v, want %v", test.name, got.ToBig(), test.want)
		}
	}
}
