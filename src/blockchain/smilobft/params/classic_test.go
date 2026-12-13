package params

import (
	"encoding/json"
	"math/big"
	"testing"
)

func TestClassicConfigsAreValid(t *testing.T) {
	for name, c := range map[string]*ChainConfig{"classic": ClassicChainConfig, "mordor": MordorChainConfig} {
		if err := c.CheckConfigForkOrder(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if err := c.CheckPoW(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if !c.IsClassic() || c.IsSmilo || !c.IsGas || c.IsGasRefunded || !c.NoSmiloPay {
			t.Errorf("%s: the flags of an Ethereum chain: %+v", name, c)
		}
		// a config survives the genesis file
		raw, err := json.Marshal(c)
		if err != nil {
			t.Fatal(err)
		}
		var back ChainConfig
		if err := json.Unmarshal(raw, &back); err != nil {
			t.Fatal(err)
		}
		if !back.IsClassic() || back.PoW.Classic.ECIP1017EraRounds.Cmp(c.PoW.Classic.ECIP1017EraRounds) != 0 {
			t.Errorf("%s: the classic section did not come back: %s", name, raw)
		}
	}
}

// The rules of Ethereum Classic by block: each EIP of Mystique and Spiral on its own, and none of London and Shanghai.
func TestClassicRulesByBlock(t *testing.T) {
	c := ClassicChainConfig
	for _, tt := range []struct {
		block                                                       int64
		eip160, eip158, eip3529, eip3541, eip3651, eip3855, eip3860 bool
	}{
		{2_999_999, false, false, false, false, false, false, false},
		{3_000_000, true, false, false, false, false, false, false}, // EIP-160 five million blocks before EIP-158
		{8_772_000, true, true, false, false, false, false, false},
		{14_524_999, true, true, false, false, false, false, false},
		{14_525_000, true, true, true, true, false, false, false}, // Mystique
		{19_249_999, true, true, true, true, false, false, false},
		{19_250_000, true, true, true, true, true, true, true}, // Spiral
	} {
		r := c.Rules(big.NewInt(tt.block), false, 1_900_000_000)
		got := []bool{r.IsEIP160, r.IsEIP158, r.IsEIP3529, r.IsEIP3541, r.IsEIP3651, r.IsEIP3855, r.IsEIP3860}
		want := []bool{tt.eip160, tt.eip158, tt.eip3529, tt.eip3541, tt.eip3651, tt.eip3855, tt.eip3860}
		for i := range got {
			if got[i] != want[i] {
				t.Errorf("block %d: flags %v, want %v", tt.block, got, want)
				break
			}
		}
		// never the bundles which have more than ETC took
		if r.IsLondon || r.IsShanghai || r.IsMerge || r.IsCancun || r.IsPrague || !r.IsClassic {
			t.Errorf("block %d: London, Shanghai, Merge, Cancun or Prague is on, or not classic: %+v", tt.block, r)
		}
	}
	// the bundle chains: the single flags are the bundles
	r := AllEthashProtocolChanges.Rules(big.NewInt(1), false, 0)
	if r.IsClassic || r.IsEIP160 != r.IsEIP158 || r.IsEIP3529 != r.IsLondon || r.IsEIP3855 != r.IsShanghai {
		t.Errorf("a chain of Ethereum: %+v", r)
	}
}

func TestClassicConfigChecks(t *testing.T) {
	base := func() *ChainConfig {
		c := *ClassicChainConfig
		cl := *ClassicChainConfig.PoW.Classic
		c.PoW = &PoWConfig{ECIP1099Block: ClassicChainConfig.PoW.ECIP1099Block, Classic: &cl}
		return &c
	}
	if err := base().CheckPoW(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*ChainConfig){
		"london":                 func(c *ChainConfig) { c.LondonBlock = big.NewInt(14_525_000) },
		"shanghai":               func(c *ChainConfig) { c.ShanghaiTime = new(uint64) },
		"ttd":                    func(c *ChainConfig) { c.TerminalTotalDifficulty = big.NewInt(1) },
		"era length 0":           func(c *ChainConfig) { c.PoW.Classic.ECIP1017EraRounds = big.NewInt(0) },
		"era length missing":     func(c *ChainConfig) { c.PoW.Classic.ECIP1017EraRounds = nil },
		"pause without length":   func(c *ChainConfig) { c.PoW.Classic.ECIP1010Length = nil },
		"length without pause":   func(c *ChainConfig) { c.PoW.Classic.ECIP1010PauseBlock = nil },
		"eip160 after eip158":    func(c *ChainConfig) { c.PoW.Classic.EIP160Block = big.NewInt(9_000_000) },
		"eip160 before eip150":   func(c *ChainConfig) { c.PoW.Classic.EIP160Block = big.NewInt(1) },
		"mystique before berlin": func(c *ChainConfig) { c.PoW.Classic.EIP3529Block = big.NewInt(13_000_000) },
		"spiral without berlin": func(c *ChainConfig) {
			c.BerlinBlock = nil
			c.PoW.Classic.EIP3529Block = nil
			c.PoW.Classic.EIP3541Block = nil
		},
		"negative":             func(c *ChainConfig) { c.PoW.Classic.ECIP1041Block = big.NewInt(-1) },
		"constantinople alone": func(c *ChainConfig) { c.PetersburgBlock = nil },
	} {
		c := base()
		mutate(c)
		if err := c.CheckPoW(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// A node with another rule for a block the chain is past is refused, as it is for the forks of Ethereum.
func TestClassicCompatibility(t *testing.T) {
	stored := ClassicChainConfig
	for name, tt := range map[string]struct {
		change func(*ClassicConfig)
		head   int64
		bad    bool
	}{
		"era length, chain past 1017":   {func(c *ClassicConfig) { c.ECIP1017EraRounds = big.NewInt(1_000_000) }, 5_500_000, true},
		"era length, chain before 1017": {func(c *ClassicConfig) { c.ECIP1017EraRounds = big.NewInt(1_000_000) }, 4_000_000, false},
		"pause length, chain past it":   {func(c *ClassicConfig) { c.ECIP1010Length = big.NewInt(1_000_000) }, 3_500_000, true},
		"spiral moved, chain past it":   {func(c *ClassicConfig) { c.EIP3855Block = big.NewInt(20_000_000) }, 19_500_000, true},
		"spiral moved, chain before it": {func(c *ClassicConfig) { c.EIP3855Block = big.NewInt(20_000_000) }, 15_000_000, false},
		"mystique moved, chain past it": {func(c *ClassicConfig) { c.EIP3529Block = big.NewInt(15_000_000) }, 14_600_000, true},
		"disposal moved, chain past it": {func(c *ClassicConfig) { c.ECIP1041Block = big.NewInt(6_000_000) }, 5_950_000, true},
		"pause removed, chain past it":  {func(c *ClassicConfig) { c.ECIP1010PauseBlock = nil; c.ECIP1010Length = nil }, 4_000_000, true},
		"1017 moved, chain past it":     {func(c *ClassicConfig) { c.ECIP1017Block = big.NewInt(5_000_001) }, 5_500_000, true},
		"eip160 moved, chain past it":   {func(c *ClassicConfig) { c.EIP160Block = big.NewInt(3_000_001) }, 4_000_000, true},
	} {
		cl := *stored.PoW.Classic
		tt.change(&cl)
		c := *stored
		c.PoW = &PoWConfig{ECIP1099Block: stored.PoW.ECIP1099Block, Classic: &cl}
		err := stored.CheckCompatible(&c, uint64(tt.head), 0, false)
		if (err != nil) != tt.bad {
			t.Errorf("%s: error %v, want error %v", name, err, tt.bad)
		}
	}
	// a classic chain which becomes one of Ethereum, or the other way, when the chain is past the rules
	other := *stored
	other.PoW = &PoWConfig{ECIP1099Block: stored.PoW.ECIP1099Block}
	if err := stored.CheckCompatible(&other, 20_000_000, 0, false); err == nil {
		t.Error("the classic section dropped: accepted")
	}
}

// Every single EIP has its own block: a config with all of them apart (the real ones share blocks), so a flag which reads the
// block of another EIP shows.
func TestClassicEIPsHaveTheirOwnBlocks(t *testing.T) {
	c := &ChainConfig{ChainID: big.NewInt(1), NoSmiloPay: true, EIP150Block: big.NewInt(0), EIP158Block: big.NewInt(100), BerlinBlock: big.NewInt(0),
		PoW: &PoWConfig{Classic: &ClassicConfig{
			EIP160Block: big.NewInt(10), EIP3529Block: big.NewInt(20), EIP3541Block: big.NewInt(30), EIP3651Block: big.NewInt(40),
			EIP3855Block: big.NewInt(50), EIP3860Block: big.NewInt(60),
		}}}
	for _, tt := range []struct {
		block int64
		flags [6]bool // 160, 3529, 3541, 3651, 3855, 3860
	}{
		{9, [6]bool{false, false, false, false, false, false}},
		{10, [6]bool{true, false, false, false, false, false}},
		{20, [6]bool{true, true, false, false, false, false}},
		{30, [6]bool{true, true, true, false, false, false}},
		{40, [6]bool{true, true, true, true, false, false}},
		{50, [6]bool{true, true, true, true, true, false}},
		{60, [6]bool{true, true, true, true, true, true}},
	} {
		r := c.Rules(big.NewInt(tt.block), false, 0)
		if got := [6]bool{r.IsEIP160, r.IsEIP3529, r.IsEIP3541, r.IsEIP3651, r.IsEIP3855, r.IsEIP3860}; got != tt.flags {
			t.Errorf("block %d: flags %v, want %v", tt.block, got, tt.flags)
		}
	}
}

// The things a peer of the real network checks, typed here from the real chains (the blocks fetched from the RPC of core-geth nodes
// on 2026-12-12): a wrong hash drops every real peer at the handshake.
func TestClassicNetworkConstants(t *testing.T) {
	for number, hash := range map[uint64]string{
		1_920_000: "0x94365e3a8c0b35089c1d1195081fe7489b528a84b22199c916180db8b28ade7f",
		2_500_000: "0xca12c63534f565899681965528d536c52cb05b7c48e269c2a6cb77ad864d878a",
	} {
		if got := ClassicRequiredBlocks[number].Hex(); got != hash {
			t.Errorf("ETC block %d: %s, the chain has %s", number, got, hash)
		}
	}
	for number, hash := range map[uint64]string{
		840_013: "0x2ceada2b191879b71a5bcf2241dd9bc50d6d953f1640e62f9c2cee941dc61c9d",
		840_014: "0x8ec29dd692c8985b82410817bac232fc82805b746538d17bc924624fe74a0fcf",
	} {
		if got := MordorRequiredBlocks[number].Hex(); got != hash {
			t.Errorf("Mordor block %d: %s, the chain has %s", number, got, hash)
		}
	}
	if len(ClassicRequiredBlocks) != 2 || len(MordorRequiredBlocks) != 2 {
		t.Error("the required blocks are the ones of core-geth")
	}
	const key = "enrtree://AJE62Q4DUX4QMMXEHCSSCSC65TDHZYSMONSD64P3WULVLSF6MRQ3K@"
	if KnownDNSNetworks[ClassicGenesisHash] != key+"all.classic.etcdisco.net" || KnownDNSNetworks[MordorGenesisHash] != key+"all.mordor.etcdisco.net" {
		t.Errorf("the DNS trees: %v", KnownDNSNetworks)
	}
	if ClassicChainConfig.ChainID.Int64() != 61 || MordorChainConfig.ChainID.Int64() != 63 {
		t.Error("chain ids of ETC (61) and Mordor (63)")
	}
	// a new config for each call: no one changes the global one by the one of a genesis
	if NewClassicChainConfig() == NewClassicChainConfig() || NewClassicChainConfig().PoW.Classic == NewClassicChainConfig().PoW.Classic {
		t.Error("a config is shared")
	}
	c := NewMordorChainConfig()
	c.PoW.Classic.ECIP1017EraRounds.SetInt64(7)
	if NewMordorChainConfig().PoW.Classic.ECIP1017EraRounds.Int64() != 2_000_000 {
		t.Error("a change of a config reached the next one")
	}
}

func TestClassicRefusesGlaciers(t *testing.T) {
	for name, set := range map[string]func(*ChainConfig){
		"muir":  func(c *ChainConfig) { c.MuirGlacierBlock = big.NewInt(11_000_000) },
		"arrow": func(c *ChainConfig) { c.ArrowGlacierBlock = big.NewInt(14_000_000) },
		"gray":  func(c *ChainConfig) { c.GrayGlacierBlock = big.NewInt(15_000_000) },
	} {
		c := NewClassicChainConfig()
		set(c)
		if err := c.CheckPoW(); err == nil {
			t.Errorf("%s glacier accepted", name)
		}
	}
}
