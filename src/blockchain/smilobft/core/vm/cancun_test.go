package vm

import (
	"math/big"
	"testing"

	"go-smilo/src/blockchain/smilobft/params"
)

// The opcodes of the Cancun fork are in the jump table of a block of the fork, and in no table before it: a chain
// which has not scheduled the fork runs as it did.
func TestCancunJumpTable(t *testing.T) {
	cancunOps := []OpCode{TLOAD, TSTORE, MCOPY, BLOBHASH}

	cancun, err := LookupInstructionSet(params.Rules{IsCancun: true, IsShanghai: true, IsMerge: true, IsLondon: true, IsBerlin: true, IsIstanbul: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range cancunOps {
		if !cancun[op].HasCost() {
			t.Errorf("%v is not in the instruction set of Cancun", op)
		}
	}
	// SELFDESTRUCT is the one of EIP-6780: it does not delete an existing contract
	if cancun[SELFDESTRUCT] == shanghaiInstructionSet[SELFDESTRUCT] {
		t.Errorf("the SELFDESTRUCT of Cancun is the one of Shanghai")
	}

	for name, rules := range map[string]params.Rules{
		"shanghai": {IsShanghai: true, IsMerge: true, IsLondon: true, IsBerlin: true, IsIstanbul: true},
		"london":   {IsLondon: true, IsBerlin: true, IsIstanbul: true},
		"istanbul": {IsIstanbul: true},
	} {
		set, err := LookupInstructionSet(rules)
		if err != nil {
			t.Fatal(err)
		}
		for _, op := range cancunOps {
			if set[op].HasCost() {
				t.Errorf("%v is in the instruction set of %s", op, name)
			}
		}
	}
	// the opcodes of the extra EIPs of the tests are still there
	for _, eip := range []int{1153, 4844, 5656, 6780} {
		if !ValidEip(eip) {
			t.Errorf("EIP-%d can not be enabled", eip)
		}
	}
}

// A simulated call (NoBaseFee) which pays no gas price and no blob fee runs with a base fee and a blob base fee
// of zero (go-ethereum 1.13.5), so that BASEFEE <= GASPRICE holds for it. A call which pays keeps the fees of the
// block, and so does a call of a VM which has the base fee check on.
func TestNoBaseFeeZeroesTheFees(t *testing.T) {
	block := func() BlockContext {
		return BlockContext{BaseFee: big.NewInt(7), BlobBaseFee: big.NewInt(9)}
	}
	for name, test := range map[string]struct {
		cfg                Config
		tx                 TxContext
		wantBase, wantBlob int64
	}{
		"free call":         {Config{NoBaseFee: true}, TxContext{GasPrice: new(big.Int), BlobFeeCap: new(big.Int)}, 0, 0},
		"free, no blob cap": {Config{NoBaseFee: true}, TxContext{GasPrice: new(big.Int)}, 0, 9},
		"paying call":       {Config{NoBaseFee: true}, TxContext{GasPrice: big.NewInt(1), BlobFeeCap: big.NewInt(1)}, 7, 9},
		"base fee checked":  {Config{}, TxContext{GasPrice: new(big.Int), BlobFeeCap: new(big.Int)}, 7, 9},
	} {
		evm := NewEVM(block(), test.tx, nil, nil, params.AllEthashProtocolChanges, test.cfg)
		if have := evm.Context.BaseFee.Int64(); have != test.wantBase {
			t.Errorf("%s: base fee %d, want %d", name, have, test.wantBase)
		}
		if have := evm.Context.BlobBaseFee.Int64(); have != test.wantBlob {
			t.Errorf("%s: blob base fee %d, want %d", name, have, test.wantBlob)
		}
	}
}
