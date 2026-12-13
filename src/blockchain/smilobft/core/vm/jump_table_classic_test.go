package vm

import (
	"math/big"
	"reflect"
	"testing"

	"go-smilo/src/blockchain/smilobft/params"
)

func fn(f interface{}) uintptr {
	if f == nil || reflect.ValueOf(f).IsNil() {
		return 0
	}
	return reflect.ValueOf(f).Pointer()
}

// same compares an opcode of two tables by what it does: the function, the gas, the stack.
func same(a, b *operation) bool {
	return fn(a.execute) == fn(b.execute) && fn(a.dynamicGas) == fn(b.dynamicGas) && a.constantGas == b.constantGas &&
		a.minStack == b.minStack && a.maxStack == b.maxStack
}

// differences are the opcodes where two tables differ.
func differences(a, b *JumpTable) (ops []OpCode) {
	for i := range a {
		switch {
		case a[i] == nil && b[i] == nil:
		case a[i] == nil || b[i] == nil || !same(a[i], b[i]):
			ops = append(ops, OpCode(i))
		}
	}
	return ops
}

func classicRules(block int64) params.Rules {
	return params.ClassicChainConfig.Rules(big.NewInt(block), false, 1_700_000_000)
}

// The tables of Ethereum Classic by block: the bundles up to Berlin with the single EIPs of the config on top, never the tables of
// the later bundles (London has BASEFEE, the Merge one has PREVRANDAO in place of DIFFICULTY).
func TestClassicInstructionSets(t *testing.T) {
	for _, tt := range []struct {
		block int64
		base  *JumpTable
		diff  []OpCode // the opcodes which differ from the base
	}{
		{0, &frontierInstructionSet, nil},
		{1_150_000, &homesteadInstructionSet, nil},
		{2_500_000, &tangerineWhistleInstructionSet, nil},
		{2_999_999, &tangerineWhistleInstructionSet, nil},
		{3_000_000, &tangerineWhistleInstructionSet, []OpCode{EXP}}, // EIP-160 without EIP-158: the price of EXP only
		{8_771_999, &tangerineWhistleInstructionSet, []OpCode{EXP}},
		{8_772_000, &byzantiumInstructionSet, nil},
		{9_573_000, &constantinopleInstructionSet, nil},
		{10_500_839, &istanbulInstructionSet, nil},
		{13_189_133, &berlinInstructionSet, nil},
		{14_524_999, &berlinInstructionSet, nil},
		{14_525_000, &berlinInstructionSet, []OpCode{SSTORE, SELFDESTRUCT}}, // EIP-3529, not London
		{19_249_999, &berlinInstructionSet, []OpCode{SSTORE, SELFDESTRUCT}},
		{19_250_000, &berlinInstructionSet, []OpCode{SSTORE, PUSH0, CREATE, CREATE2, SELFDESTRUCT}}, // Spiral: PUSH0 and the initcode of EIP-3860
		{25_000_000, &berlinInstructionSet, []OpCode{SSTORE, PUSH0, CREATE, CREATE2, SELFDESTRUCT}},
	} {
		got := instructionSetFor(classicRules(tt.block))
		diff := differences(got, tt.base)
		if !reflect.DeepEqual(diff, tt.diff) {
			t.Errorf("block %d: the table differs from the base in %v, want %v", tt.block, diff, tt.diff)
		}
	}
	// the single EIPs are the ones of the bundles
	spiral := instructionSetFor(classicRules(19_250_000))
	london, shanghai := &londonInstructionSet, &shanghaiInstructionSet
	if !same(spiral[SSTORE], london[SSTORE]) || !same(spiral[SELFDESTRUCT], london[SELFDESTRUCT]) {
		t.Error("EIP-3529 of Mystique is not the one of London")
	}
	if !same(spiral[PUSH0], shanghai[PUSH0]) || !same(spiral[CREATE], shanghai[CREATE]) || !same(spiral[CREATE2], shanghai[CREATE2]) {
		t.Error("EIP-3855 and 3860 of Spiral are not the ones of Shanghai")
	}
	// never BASEFEE, and DIFFICULTY stays DIFFICULTY after Spiral (the Merge table has PREVRANDAO there)
	for _, block := range []int64{13_189_133, 14_525_000, 19_250_000, 30_000_000} {
		jt := instructionSetFor(classicRules(block))
		if same(jt[BASEFEE], london[BASEFEE]) || fn(jt[BASEFEE].execute) != fn(opUndefined) {
			t.Errorf("block %d: BASEFEE exists", block)
		}
		if fn(jt[DIFFICULTY].execute) != fn(opDifficulty) {
			t.Errorf("block %d: opcode 0x44 is not DIFFICULTY", block)
		}
	}
	// PUSH0 does not exist before Spiral
	if jt := instructionSetFor(classicRules(19_249_999)); fn(jt[PUSH0].execute) != fn(opUndefined) {
		t.Error("PUSH0 exists before Spiral")
	}
	// one table for one combination, shared (the EVM copies it before it adds the EIPs of the config)
	if instructionSetFor(classicRules(19_250_000)) != instructionSetFor(classicRules(21_000_000)) {
		t.Error("a composed table is made again for the same rules")
	}
	// the tables made are valid: every opcode has its gas and stack
	for _, block := range []int64{3_000_000, 14_525_000, 19_250_000} {
		jt := *instructionSetFor(classicRules(block))
		validate(jt)
	}
}

// The tables of every other chain are the ones of the bundles as before: the same cascade as it was in the EVM, for every
// combination of the bundle flags.
func TestBundleInstructionSetsUnchanged(t *testing.T) {
	legacy := func(r params.Rules) *JumpTable {
		switch {
		case r.IsPrague:
			return &pragueInstructionSet
		case r.IsCancun:
			return &cancunInstructionSet
		case r.IsShanghai:
			return &shanghaiInstructionSet
		case r.IsMerge:
			return &mergeInstructionSet
		case r.IsLondon:
			return &londonInstructionSet
		case r.IsBerlin:
			return &berlinInstructionSet
		case r.IsIstanbul:
			return &istanbulInstructionSet
		case r.IsConstantinople:
			return &constantinopleInstructionSet
		case r.IsByzantium:
			return &byzantiumInstructionSet
		case r.IsEIP158:
			return &spuriousDragonInstructionSet
		case r.IsEIP150:
			return &tangerineWhistleInstructionSet
		case r.IsHomestead:
			return &homesteadInstructionSet
		}
		return &frontierInstructionSet
	}
	zero := new(uint64)
	for _, cfg := range []*params.ChainConfig{params.MainnetChainConfig, params.AllEthashProtocolChanges, params.TestChainConfig} {
		for _, block := range []int64{0, 1, 2, 3, 100, 1_150_000, 2_463_000, 2_675_000, 4_370_000, 7_280_000, 9_069_000, 12_244_000, 12_965_000, 13_773_000, 15_050_000} {
			for _, ts := range []uint64{0, *zero + 1_681_338_455, 1_710_338_135, 1_746_612_311} {
				for _, merge := range []bool{false, true} {
					rules := cfg.Rules(big.NewInt(block), merge, ts)
					if !rulesAreBundles(rules) || rules.IsEIP160 != rules.IsEIP158 || rules.IsEIP3529 != rules.IsLondon ||
						rules.IsEIP3541 != rules.IsLondon || rules.IsEIP3651 != rules.IsShanghai || rules.IsEIP3855 != rules.IsShanghai ||
						rules.IsEIP3860 != rules.IsShanghai {
						t.Fatalf("block %d: the single-EIP flags of a bundle chain are not the bundles: %+v", block, rules)
					}
					if instructionSetFor(rules) != legacy(rules) {
						t.Errorf("block %d time %d merge %v: another table than before", block, ts, merge)
					}
				}
			}
		}
	}
}
