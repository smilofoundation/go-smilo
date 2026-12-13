package params

import (
	"errors"
	"fmt"
	"math/big"
)

// ClassicConfig is the rule set of Ethereum Classic (ETC) for a chain of proof of work (`pow.classic` in the genesis).
// ETC took parts of the Ethereum forks, so its rules are not the bundles of go-ethereum: this section holds the
// differences. The forks which are the same as the Ethereum ones stay in the top level of the config (homesteadBlock,
// eip150Block, eip155Block, eip158Block, byzantiumBlock, constantinopleBlock, petersburgBlock, istanbulBlock, berlinBlock),
// the Etchash fork (ECIP-1099) is `pow.ecip1099Block`. A nil block is a rule which is never active.
//
//   - EIP160Block: the price of EXP (EIP-160) before the empty accounts of EIP-161/170 (`eip158Block`): ETC has it at 3,000,000
//     and the rest at 8,772,000. Earlier than eip158Block or equal.
//   - ECIP1010PauseBlock and ECIP1010Length: the difficulty bomb stops at the pause block for Length blocks (ECIP-1010).
//   - ECIP1017Block and ECIP1017EraRounds: the block reward falls by 20% every EraRounds blocks, and the uncle rewards change
//     (ECIP-1017; 5,000,000 on the mainnet, 2,000,000 on Mordor).
//   - ECIP1041Block: the bomb is removed (ECIP-1041).
//   - EIP3529Block and EIP3541Block: of London, only the refund reduction and the refusal of the code which starts with 0xEF
//     (Mystique). No base fee (EIP-1559), no BASEFEE opcode.
//   - EIP3651Block, EIP3855Block, EIP3860Block: of Shanghai, only the warm coinbase, PUSH0 and the initcode limit (Spiral). No
//     withdrawals. EIP-6049 (a deprecation of SELFDESTRUCT) changes nothing and is not here.
//
// Not implemented: ECBP-1100 (MESS, a rule of the choice of the chain against deep reorganisations, not of the validity of a
// block).
type ClassicConfig struct {
	EIP160Block        *big.Int `json:"eip160Block,omitempty"`
	ECIP1010PauseBlock *big.Int `json:"ecip1010PauseBlock,omitempty"`
	ECIP1010Length     *big.Int `json:"ecip1010Length,omitempty"`
	ECIP1017Block      *big.Int `json:"ecip1017Block,omitempty"`
	ECIP1017EraRounds  *big.Int `json:"ecip1017EraRounds,omitempty"`
	ECIP1041Block      *big.Int `json:"ecip1041Block,omitempty"`
	EIP3529Block       *big.Int `json:"eip3529Block,omitempty"`
	EIP3541Block       *big.Int `json:"eip3541Block,omitempty"`
	EIP3651Block       *big.Int `json:"eip3651Block,omitempty"`
	EIP3855Block       *big.Int `json:"eip3855Block,omitempty"`
	EIP3860Block       *big.Int `json:"eip3860Block,omitempty"`
}

// IsClassic returns whether the chain has the rule set of Ethereum Classic.
func (c *ChainConfig) IsClassic() bool {
	return c.PoW != nil && c.PoW.Classic != nil
}

// classic returns the section of Ethereum Classic, or nil.
func (c *ChainConfig) classic() *ClassicConfig {
	if c.PoW == nil {
		return nil
	}
	return c.PoW.Classic
}

// forkBlocks are the blocks of the section which are a fork of the protocol, for the fork id (the ids of Ethereum Classic
// are made of these and of the Ethereum ones: the pause of ECIP-1010 and its end are blocks of their own; on ETC the end, 5,000,000,
// is the block of ECIP-1017 too).
func (cl *ClassicConfig) forkBlocks() []*big.Int {
	if cl == nil {
		return nil
	}
	blocks := []*big.Int{cl.EIP160Block, cl.ECIP1010PauseBlock, cl.ECIP1017Block, cl.ECIP1041Block, cl.EIP3529Block, cl.EIP3541Block,
		cl.EIP3651Block, cl.EIP3855Block, cl.EIP3860Block}
	if cl.ECIP1010PauseBlock != nil && cl.ECIP1010Length != nil { // the bomb goes on again where the pause ends (core-geth has it in its ids)
		blocks = append(blocks, new(big.Int).Add(cl.ECIP1010PauseBlock, cl.ECIP1010Length))
	}
	return blocks
}

// ForkBlocksOf is forkBlocks for the other packages (the fork id): the set blocks of the section, nil section or not.
func (cl *ClassicConfig) ForkBlocksOf() []*big.Int {
	var out []*big.Int
	for _, b := range cl.forkBlocks() {
		if b != nil {
			out = append(out, b)
		}
	}
	return out
}

// named lists the blocks of the section by name (the lengths of ECIP-1010 and ECIP-1017 are sizes, not blocks), for the
// compatibility check.
func (cl *ClassicConfig) named() []struct {
	name  string
	block *big.Int
} {
	if cl == nil {
		cl = &ClassicConfig{}
	}
	return []struct {
		name  string
		block *big.Int
	}{
		{"EIP-160", cl.EIP160Block}, {"ECIP-1010 pause", cl.ECIP1010PauseBlock},
		{"ECIP-1017", cl.ECIP1017Block}, {"ECIP-1041", cl.ECIP1041Block},
		{"EIP-3529", cl.EIP3529Block}, {"EIP-3541", cl.EIP3541Block}, {"EIP-3651", cl.EIP3651Block}, {"EIP-3855", cl.EIP3855Block},
		{"EIP-3860", cl.EIP3860Block},
	}
}

// ClassicActive returns whether the block of the section is active at num: a nil block never is.
func classicActive(block, num *big.Int) bool {
	return isForked(block, num)
}

// IsEIP160 returns whether the price of EXP of EIP-160 applies at num: with EIP-158 (the Ethereum bundle), or from the
// block of the section of Ethereum Classic.
func (c *ChainConfig) IsEIP160(num *big.Int) bool {
	if c.IsEIP158(num) {
		return true
	}
	cl := c.classic()
	return cl != nil && classicActive(cl.EIP160Block, num)
}

// IsEIP3529 returns whether the refund reduction of EIP-3529 applies at num (London, or Mystique of Ethereum Classic).
func (c *ChainConfig) IsEIP3529(num *big.Int) bool {
	cl := c.classic()
	return c.IsLondon(num) || cl != nil && classicActive(cl.EIP3529Block, num)
}

// IsEIP3541 returns whether the refusal of the code which starts with 0xEF of EIP-3541 applies at num.
func (c *ChainConfig) IsEIP3541(num *big.Int) bool {
	cl := c.classic()
	return c.IsLondon(num) || cl != nil && classicActive(cl.EIP3541Block, num)
}

// IsEIP3651 returns whether the warm coinbase of EIP-3651 applies (Shanghai, or Spiral of Ethereum Classic).
func (c *ChainConfig) IsEIP3651(num *big.Int, time uint64) bool {
	cl := c.classic()
	return c.IsShanghai(num, time) || cl != nil && classicActive(cl.EIP3651Block, num)
}

// IsEIP3855 returns whether PUSH0 of EIP-3855 exists (Shanghai, or Spiral of Ethereum Classic).
func (c *ChainConfig) IsEIP3855(num *big.Int, time uint64) bool {
	cl := c.classic()
	return c.IsShanghai(num, time) || cl != nil && classicActive(cl.EIP3855Block, num)
}

// IsEIP3860 returns whether the limit and the price of the initcode of EIP-3860 apply (Shanghai, or Spiral of Ethereum Classic).
func (c *ChainConfig) IsEIP3860(num *big.Int, time uint64) bool {
	cl := c.classic()
	return c.IsShanghai(num, time) || cl != nil && classicActive(cl.EIP3860Block, num)
}

// checkClassic checks the section of Ethereum Classic of a chain of proof of work.
func (c *ChainConfig) checkClassic() error {
	cl := c.classic()
	if cl == nil {
		return nil
	}
	if c.LondonBlock != nil || c.ShanghaiTime != nil || c.CancunTime != nil || c.PragueTime != nil || c.MergeNetsplitBlock != nil ||
		c.TerminalTotalDifficulty != nil {
		return errors.New("pow: a chain of Ethereum Classic has no london, merge, shanghai, cancun or prague (the EIPs of Mystique and Spiral are in pow.classic)")
	}
	if c.MuirGlacierBlock != nil || c.ArrowGlacierBlock != nil || c.GrayGlacierBlock != nil {
		return errors.New("pow: a chain of Ethereum Classic has no muirGlacier, arrowGlacier or grayGlacier (the bomb is ECIP-1010 and ECIP-1041)")
	}
	for _, f := range append(cl.named(), struct {
		name  string
		block *big.Int
	}{"ECIP-1010 length", cl.ECIP1010Length}, struct {
		name  string
		block *big.Int
	}{"ECIP-1017 era rounds", cl.ECIP1017EraRounds}) {
		if f.block != nil && (f.block.Sign() < 0 || !f.block.IsUint64()) {
			return fmt.Errorf("pow.classic: %s is negative or does not fit in 64 bits", f.name)
		}
	}
	if cl.ECIP1017Block != nil && (cl.ECIP1017EraRounds == nil || cl.ECIP1017EraRounds.Sign() <= 0) {
		return errors.New("pow.classic: ecip1017Block needs ecip1017EraRounds above 0")
	}
	if cl.ECIP1010PauseBlock != nil && (cl.ECIP1010Length == nil || cl.ECIP1010Length.Sign() <= 0) {
		return errors.New("pow.classic: ecip1010PauseBlock needs ecip1010Length above 0")
	}
	if cl.ECIP1010PauseBlock == nil && cl.ECIP1010Length != nil {
		return errors.New("pow.classic: ecip1010Length without ecip1010PauseBlock")
	}
	// the price of EXP comes with or before the empty accounts, and the rules of Mystique and Spiral are on top of Berlin
	if cl.EIP160Block != nil && c.EIP158Block != nil && cl.EIP160Block.Cmp(c.EIP158Block) > 0 {
		return errors.New("pow.classic: eip160Block is after eip158Block")
	}
	if cl.EIP160Block != nil && c.EIP150Block != nil && cl.EIP160Block.Cmp(c.EIP150Block) < 0 {
		return errors.New("pow.classic: eip160Block is before eip150Block")
	}
	for _, f := range []struct {
		name  string
		block *big.Int
	}{{"eip3529Block", cl.EIP3529Block}, {"eip3541Block", cl.EIP3541Block}, {"eip3651Block", cl.EIP3651Block},
		{"eip3855Block", cl.EIP3855Block}, {"eip3860Block", cl.EIP3860Block}} {
		if f.block != nil && (c.BerlinBlock == nil || f.block.Cmp(c.BerlinBlock) < 0) {
			return fmt.Errorf("pow.classic: %s is before berlinBlock (or berlinBlock is not set)", f.name)
		}
	}
	if c.ConstantinopleBlock != nil && c.PetersburgBlock == nil {
		return errors.New("pow.classic: petersburgBlock must be set (to constantinopleBlock when it is the same block: EIP-1283 is not in Ethereum Classic)")
	}
	return nil
}

// checkClassicCompatible is the check of the config of the node against the stored one for the section of Ethereum Classic.
func (c *ChainConfig) checkClassicCompatible(newcfg *ChainConfig, head *big.Int) *ConfigCompatError {
	if !c.IsClassic() && !newcfg.IsClassic() {
		return nil
	}
	old, cur := c.classic().named(), newcfg.classic().named()
	for i := range old {
		if isForkIncompatible(old[i].block, cur[i].block, head) {
			return newBlockCompatError("Ethereum Classic "+old[i].name, old[i].block, cur[i].block)
		}
	}
	// the sizes: once the rule they belong to is active, a change is a fork too
	oc, nc := c.classic(), newcfg.classic()
	if oc == nil {
		oc = &ClassicConfig{}
	}
	if nc == nil {
		nc = &ClassicConfig{}
	}
	if isForked(oc.ECIP1017Block, head) && !configNumEqual(oc.ECIP1017EraRounds, nc.ECIP1017EraRounds) {
		return newBlockCompatError("Ethereum Classic ECIP-1017 era rounds", oc.ECIP1017EraRounds, nc.ECIP1017EraRounds)
	}
	if isForked(oc.ECIP1010PauseBlock, head) && !configNumEqual(oc.ECIP1010Length, nc.ECIP1010Length) {
		return newBlockCompatError("Ethereum Classic ECIP-1010 length", oc.ECIP1010Length, nc.ECIP1010Length)
	}
	return nil
}
