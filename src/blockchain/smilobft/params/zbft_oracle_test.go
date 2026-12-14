package params

import (
	"encoding/json"
	"math/big"
	"strings"
	"testing"
)

func oracleBase() *ZBFTConfig {
	return &ZBFTConfig{BlockPeriod: 1, EpochPeriod: 30, SeatSize: big.NewInt(1000), UnbondingPeriod: 300, TermLength: 300,
		Oracle: &ZBFTOracleConfig{Symbols: []string{"AAA-USD"}}}
}

func TestZBFTOracleDefaultsAndLimits(t *testing.T) {
	c := oracleBase()
	if !c.OracleOn() {
		t.Fatalf("an oracle with a symbol is on")
	}
	if (&ZBFTConfig{}).OracleOn() || (&ZBFTConfig{Oracle: &ZBFTOracleConfig{}}).OracleOn() || (*ZBFTConfig)(nil).OracleOn() {
		t.Fatalf("no oracle, or no symbols, is off")
	}
	r := c.Oracle.Resolved()
	if r.VotePeriod != 30 || r.OutlierPercent != 10 || r.SlashThreshold != 225 || r.SlashBaseBps != 10 || r.SlashCapBps != 1000 ||
		r.RevealThreshold != 3 || r.RevealReset != 10 || r.QuorumBps != 3334 || r.MinReporters != 3 || r.MinSeats != 1 || r.MaxVoters != 128 {
		t.Fatalf("defaults: %+v", r)
	}
	if err := c.Oracle.Check(c); err != nil {
		t.Fatalf("the defaults are valid: %v", err)
	}
	if len(c.Oracle.Symbols) != 1 || c.Oracle.VotePeriod != 0 {
		t.Fatalf("Resolved changed the config")
	}
}

func TestZBFTOracleCheckRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		mut  func(*ZBFTConfig)
		want string
	}{
		"no symbols":          {func(c *ZBFTConfig) { c.Oracle.Symbols = nil }, "no symbols"},
		"too many symbols":    {func(c *ZBFTConfig) { c.Oracle.Symbols = strings.Split("a,b,c,d,e,f,g,h,i", ",") }, "at most 8"},
		"empty symbol":        {func(c *ZBFTConfig) { c.Oracle.Symbols = []string{""} }, "1 to 32"},
		"long symbol":         {func(c *ZBFTConfig) { c.Oracle.Symbols = []string{strings.Repeat("x", 33)} }, "1 to 32"},
		"twice":               {func(c *ZBFTConfig) { c.Oracle.Symbols = []string{"a", "a"} }, "twice"},
		"short period":        {func(c *ZBFTConfig) { c.Oracle.VotePeriod = 9 }, "below 10"},
		"outlier above 100":   {func(c *ZBFTConfig) { c.Oracle.OutlierPercent = 101 }, "above 100"},
		"base above 100%":     {func(c *ZBFTConfig) { c.Oracle.SlashBaseBps = 10001 }, "10000"},
		"cap above 100%":      {func(c *ZBFTConfig) { c.Oracle.SlashCapBps = 10001 }, "10000"},
		"quorum above 100%":   {func(c *ZBFTConfig) { c.Oracle.QuorumBps = 10001 }, "10000"},
		"share above 50%":     {func(c *ZBFTConfig) { c.Oracle.ShareBps = 5001; c.RewardShareBps = 1000 }, "5000"},
		"threshold at reset":  {func(c *ZBFTConfig) { c.Oracle.RevealThreshold = 10 }, "below reveal-reset"},
		"too many voters":     {func(c *ZBFTConfig) { c.Oracle.MaxVoters = 257 }, "above 256"},
		"min reporters":       {func(c *ZBFTConfig) { c.Oracle.MinReporters = 200; c.Oracle.MaxVoters = 100 }, "min-reporters"},
		"unbonding too short": {func(c *ZBFTConfig) { c.UnbondingPeriod = 60 }, "two oracle rounds"},
		"share without pool":  {func(c *ZBFTConfig) { c.Oracle.ShareBps = 1000 }, "reward-share-bps"},
		"share without terms": {func(c *ZBFTConfig) { c.Oracle.ShareBps = 1000; c.RewardShareBps = 1000; c.TermLength = 0 }, "term-length"},
	} {
		c := oracleBase()
		tc.mut(c)
		err := c.Oracle.Check(c)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want an error with %q", name, err, tc.want)
		}
	}
	// the share is fine with the pool and terms
	c := oracleBase()
	c.Oracle.ShareBps, c.RewardShareBps = 2000, 1000
	if err := c.Oracle.Check(c); err != nil {
		t.Fatalf("share with a pool: %v", err)
	}
	// the whole config checks the oracle (the genesis stakers are checked too, so the error may be about the stakers: the oracle is
	// checked first)
	bad := oracleBase()
	bad.Oracle.Symbols = nil
	if err := bad.Check(); err == nil || !strings.Contains(err.Error(), "oracle") {
		t.Fatalf("Check does not check the oracle: %v", err)
	}
}

// A chain with no oracle keeps the config it had: no key in the JSON.
func TestZBFTOracleLeavesNoKeyInTheConfigOfAChainWithout(t *testing.T) {
	c := &ZBFTConfig{BlockPeriod: 1, EpochPeriod: 30}
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "oracle") {
		t.Fatalf("the config of a chain without an oracle has an oracle key: %s", b)
	}
	c.Oracle = &ZBFTOracleConfig{Symbols: []string{"A"}, VotePeriod: 20}
	b, _ = json.Marshal(c)
	var back ZBFTConfig
	if err := json.Unmarshal(b, &back); err != nil || back.Oracle == nil || back.Oracle.VotePeriod != 20 || back.Oracle.Symbols[0] != "A" {
		t.Fatalf("round trip: %v %+v", err, back.Oracle)
	}
}

// Defaults written out are not a change; a real change is, and so is adding or removing the oracle.
func TestZBFTOracleDefaultsAreNotAChange(t *testing.T) {
	stored, explicit := oracleBase(), oracleBase()
	explicit.Oracle = &ZBFTOracleConfig{Symbols: []string{"AAA-USD"}}
	*explicit.Oracle = explicit.Oracle.Resolved()
	if err := stored.CheckChange(explicit); err != nil {
		t.Fatalf("the defaults written out: %v", err)
	}
	if err := explicit.CheckChange(stored); err != nil {
		t.Fatalf("the defaults left out: %v", err)
	}
	explicit.Oracle.QuorumBps = 5000
	if err := stored.CheckChange(explicit); err == nil {
		t.Fatalf("another quorum is a change")
	}
	explicit.Oracle.QuorumBps = 0
	explicit.Oracle.Symbols = []string{"AAA-USD", "BBB-USD"}
	if err := stored.CheckChange(explicit); err == nil {
		t.Fatalf("another symbol list is a change")
	}
	none := oracleBase()
	none.Oracle = nil
	if err := stored.CheckChange(none); err == nil {
		t.Fatalf("removing the oracle is a change")
	}
	if err := none.CheckChange(stored); err == nil {
		t.Fatalf("adding the oracle is a change")
	}
}
