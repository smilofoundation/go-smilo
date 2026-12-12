package vm

import (
	"sync"

	"go-smilo/src/blockchain/smilobft/params"
)

// instructionSetFor is the one place which chooses the jump table for the rules: the EVM and LookupInstructionSet take it.
//
// On an Ethereum chain the table is the one of the latest bundle (Prague ... Frontier), and the single-EIP flags of the rules
// (IsEIP160, IsEIP3529, IsEIP3855, IsEIP3860) are the bundle's. On a chain of Ethereum Classic they are not: it has the price
// of EXP before the empty accounts, the refund reduction without London, and PUSH0 and the initcode limit without Shanghai.
// Then the table is made from the Berlin one (the last bundle ETC has whole) and the EIPs are added one by one, and kept
// for the next use. The tables of the later bundles are not a base: the Merge one replaces DIFFICULTY (0x44) by PREVRANDAO and
// London has BASEFEE, which ETC does not have.
func instructionSetFor(rules params.Rules) *JumpTable {
	if !rulesAreBundles(rules) {
		return composedInstructionSet(rules)
	}
	switch {
	case rules.IsPrague:
		return &pragueInstructionSet
	case rules.IsCancun:
		return &cancunInstructionSet
	case rules.IsShanghai:
		return &shanghaiInstructionSet
	case rules.IsMerge:
		return &mergeInstructionSet
	case rules.IsLondon:
		return &londonInstructionSet
	case rules.IsBerlin:
		return &berlinInstructionSet
	case rules.IsIstanbul:
		return &istanbulInstructionSet
	case rules.IsConstantinople:
		return &constantinopleInstructionSet
	case rules.IsByzantium:
		return &byzantiumInstructionSet
	case rules.IsEIP158:
		return &spuriousDragonInstructionSet
	case rules.IsEIP150:
		return &tangerineWhistleInstructionSet
	case rules.IsHomestead:
		return &homesteadInstructionSet
	}
	return &frontierInstructionSet
}

// rulesAreBundles says whether the table is the one of a bundle: every chain but Ethereum Classic.
func rulesAreBundles(r params.Rules) bool {
	return !r.IsClassic
}

// classicKey is what a composed table depends on.
type classicKey struct {
	stage                     int // the bundle below Berlin or Berlin itself: the stages are numbered as in the cascade
	eip3529, eip3855, eip3860 bool
}

var (
	composedMu     sync.Mutex
	composedTables = map[classicKey]*JumpTable{}
)

// composedInstructionSet returns the table of a chain with single EIPs: Berlin or earlier by the bundle flags (the price
// of EXP of EIP-160 stands for the EIP-158 step) plus the EIPs. A table is made once per combination and is not changed:
// the EVM copies it before it adds the EIPs of the config (ExtraEips).
func composedInstructionSet(rules params.Rules) *JumpTable {
	key := classicKey{eip3529: rules.IsEIP3529, eip3855: rules.IsEIP3855, eip3860: rules.IsEIP3860}
	var base *JumpTable
	switch {
	case rules.IsBerlin:
		key.stage, base = 9, &berlinInstructionSet
	case rules.IsIstanbul:
		key.stage, base = 8, &istanbulInstructionSet
	case rules.IsConstantinople:
		key.stage, base = 7, &constantinopleInstructionSet
	case rules.IsByzantium:
		key.stage, base = 6, &byzantiumInstructionSet
	case rules.IsEIP160:
		key.stage, base = 5, &spuriousDragonInstructionSet
	case rules.IsEIP150:
		key.stage, base = 4, &tangerineWhistleInstructionSet
	case rules.IsHomestead:
		key.stage, base = 3, &homesteadInstructionSet
	default:
		key.stage, base = 0, &frontierInstructionSet
	}
	composedMu.Lock()
	defer composedMu.Unlock()
	if t, ok := composedTables[key]; ok {
		return t
	}
	t := copyJumpTable(base)
	if key.eip3529 {
		enable3529(t)
	}
	if key.eip3855 {
		enable3855(t)
	}
	if key.eip3860 {
		enable3860(t)
	}
	validated := validate(*t)
	composedTables[key] = &validated
	return &validated
}
