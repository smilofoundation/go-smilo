package vm

import (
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
