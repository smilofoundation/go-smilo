package params

import (
	"bytes"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// What ZBFTConfig.Check refuses: each setting which would make the engine run in a way it does not support.
func TestZBFTConfigCheck(t *testing.T) {
	good := func() *ZBFTConfig {
		return &ZBFTConfig{BlockPeriod: 1, EpochPeriod: 30, Transport: "engine", TermLength: 90, TermFreeze: 60}
	}
	// the settings below are checked before the seats and the stakers (which this test does not build): a valid one gets as far as them
	if err := good().Check(); err == nil || !strings.Contains(err.Error(), "seat-size") {
		t.Fatalf("a valid config is refused for another reason: %v", err)
	}
	for name, tc := range map[string]struct {
		change func(c *ZBFTConfig)
		want   string
	}{
		"lottery without terms":                          {func(c *ZBFTConfig) { c.TermLength, c.TermFreeze, c.Lottery = 0, 0, true }, "lottery needs terms"},
		"the removed ACN":                                {func(c *ZBFTConfig) { c.Transport = "acn" }, "acn transport was removed"},
		"term not a multiple":                            {func(c *ZBFTConfig) { c.TermLength = 100 }, "multiple"},
		"freeze shorter than two epochs":                 {func(c *ZBFTConfig) { c.TermFreeze = 59 }, "shorter than two epochs"},
		"freeze as long as a term":                       {func(c *ZBFTConfig) { c.TermFreeze = 90 }, "term-freeze"},
		"freeze without terms":                           {func(c *ZBFTConfig) { c.TermLength, c.Transport = 0, "engine" }, "term-freeze"},
		"penalty above 100%":                             {func(c *ZBFTConfig) { c.SlashEquivocationBps = 10001 }, "basis points"},
		"reveal penalty above 100%":                      {func(c *ZBFTConfig) { c.SlashRevealBps = 10001 }, "basis points"},
		"correlation above 100%":                         {func(c *ZBFTConfig) { c.SlashCorrelationBps = 10001 }, "basis points"},
		"share above 100%":                               {func(c *ZBFTConfig) { c.ReporterShareBps = 10001 }, "basis points"},
		"unknown transport":                              {func(c *ZBFTConfig) { c.TermLength, c.TermFreeze, c.Transport = 0, 0, "udp" }, "is not engine"},
		"reward share above 100%":                        {func(c *ZBFTConfig) { c.RewardShareBps = 10001 }, "basis points"},
		"silent penalty above 100%":                      {func(c *ZBFTConfig) { c.SilentBps = 10001 }, "basis points"},
		"rewards without terms":                          {func(c *ZBFTConfig) { c.TermLength, c.TermFreeze, c.RewardShareBps = 0, 0, 100 }, "need terms"},
		"silent penalty without terms":                   {func(c *ZBFTConfig) { c.TermLength, c.TermFreeze, c.SilentBps = 0, 0, 100 }, "need terms"},
		"silent penalty on a sample of one":              {func(c *ZBFTConfig) { c.SilentBps, c.MinSample = 100, 7 }, "min-sample"},
		"reporter paid all of the penalty from the fees": {func(c *ZBFTConfig) { c.RewardShareBps, c.ReporterShareBps = 100, 10000 }, "reporter-share-bps"},
		"min sample without terms":                       {func(c *ZBFTConfig) { c.TermLength, c.TermFreeze, c.MinSample = 0, 0, 5 }, "need terms"},
	} {
		c := good()
		tc.change(c)
		err := c.Check()
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: refused for another reason: %v (want %q)", name, err, tc.want)
		}
	}
}

func recoveryMembers(n int) []ZBFTRecoveryMember {
	out := make([]ZBFTRecoveryMember, n)
	for i := range out {
		sk, err := blst.RandKey()
		if err != nil {
			panic(err)
		}
		key := sk.PublicKey().Marshal()
		out[i] = ZBFTRecoveryMember{Address: common.Address{byte(i + 1)}, ConsensusKey: key}
	}
	return out
}

// RecoveryAt gives the fork which holds the committee of a height: the fork block is inside the epoch (above its first block's
// predecessor) and reached.
func TestZBFTRecoveryAt(t *testing.T) {
	c := &ZBFTConfig{RecoveryForks: []ZBFTRecoveryFork{{Block: 40, Members: recoveryMembers(1)}, {Block: 95, Members: recoveryMembers(4)}}}
	for _, tc := range []struct {
		height, epochBlock uint64
		want               uint64 // the block of the fork, 0 for none
	}{
		{39, 30, 0},  // before the fork
		{40, 30, 40}, // the fork block
		{60, 30, 40}, // the end of its epoch
		{61, 60, 0},  // the next epoch is the one of the staking again
		{40, 40, 0},  // the epoch which starts at the fork (the epoch block is the fork block: the fork is not inside it)
		{95, 90, 95},
		{100, 90, 95},
		{100, 30, 95}, // the later fork wins
	} {
		f := c.RecoveryAt(tc.height, tc.epochBlock)
		if tc.want == 0 {
			if f != nil {
				t.Errorf("height %d epoch block %d: fork %d, want none", tc.height, tc.epochBlock, f.Block)
			}
		} else if f == nil || f.Block != tc.want {
			t.Errorf("height %d epoch block %d: %v, want fork %d", tc.height, tc.epochBlock, f, tc.want)
		}
	}
	if (*ZBFTConfig)(nil).RecoveryAt(5, 0) != nil || (*ZBFTConfig)(nil).RecoveryAtBlock(5) != nil {
		t.Error("a nil config has no fork")
	}
	if c.RecoveryAtBlock(95) == nil || c.RecoveryAtBlock(96) != nil {
		t.Error("RecoveryAtBlock")
	}
}

func TestZBFTRecoveryForksCheck(t *testing.T) {
	base := func() *ZBFTConfig {
		return &ZBFTConfig{EpochPeriod: 30, Transport: "engine", TermLength: 90, TermFreeze: 60,
			RecoveryForks: []ZBFTRecoveryFork{{Block: 40, Members: recoveryMembers(4)}}}
	}
	// the checks of the fork come before the seats and the stakers
	if err := base().Check(); err == nil || !strings.Contains(err.Error(), "seat-size") {
		t.Fatalf("a valid fork is refused for another reason: %v", err)
	}
	for name, tc := range map[string]struct {
		change func(c *ZBFTConfig)
		want   string
	}{
		"no terms": {func(c *ZBFTConfig) { c.TermLength, c.TermFreeze = 0, 0 }, "need terms"},
		"block 0":  {func(c *ZBFTConfig) { c.RecoveryForks[0].Block = 0 }, "ascending"},
		"not ascending": {func(c *ZBFTConfig) {
			c.RecoveryForks = append(c.RecoveryForks, ZBFTRecoveryFork{Block: 40, Members: recoveryMembers(4)})
		}, "ascending"},
		"two members":   {func(c *ZBFTConfig) { c.RecoveryForks[0].Members = recoveryMembers(2) }, "one or at least four"},
		"no member":     {func(c *ZBFTConfig) { c.RecoveryForks[0].Members = nil }, "one or at least four"},
		"zero address":  {func(c *ZBFTConfig) { c.RecoveryForks[0].Members[0].Address = common.Address{} }, "zero address"},
		"address twice": {func(c *ZBFTConfig) { c.RecoveryForks[0].Members[1].Address = c.RecoveryForks[0].Members[0].Address }, "twice"},
		"48 bytes, not a key": {func(c *ZBFTConfig) {
			c.RecoveryForks[0].Members[0].ConsensusKey = bytes.Repeat([]byte{0xff}, 48)
		}, "not a BLS public key"},
		"short key": {func(c *ZBFTConfig) { c.RecoveryForks[0].Members[0].ConsensusKey = []byte{1} }, "48 bytes"},
		"key twice": {func(c *ZBFTConfig) {
			c.RecoveryForks[0].Members[1].ConsensusKey = c.RecoveryForks[0].Members[0].ConsensusKey
		}, "twice"},
	} {
		c := base()
		tc.change(c)
		err := c.Check()
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: refused for another reason: %v (want %q)", name, err, tc.want)
		}
	}
	// a fork with one member is fine
	c := base()
	c.RecoveryForks[0].Members = recoveryMembers(1)
	if err := c.Check(); err == nil || !strings.Contains(err.Error(), "seat-size") {
		t.Errorf("a recovery to one member is refused: %v", err)
	}
}

// A penalty for silent keys on a sample of MinSilentSample blocks is accepted (the check goes on to the seats, which this test does not
// build), one block less is not.
func TestZBFTSilentPenaltyNeedsASample(t *testing.T) {
	c := &ZBFTConfig{BlockPeriod: 1, EpochPeriod: 30, Transport: "engine", TermLength: 90, TermFreeze: 60}
	reason := func() string {
		if err := c.Check(); err != nil {
			return err.Error()
		}
		return ""
	}
	c.SilentBps, c.MinSample = 100, MinSilentSample
	if r := reason(); strings.Contains(r, "min-sample") {
		t.Fatalf("the least sample is refused: %s", r)
	}
	c.MinSample = MinSilentSample - 1
	if r := reason(); !strings.Contains(r, "min-sample") {
		t.Fatalf("a sample below the least was accepted: %q", r)
	}
	c.SilentBps = 0 // rewards alone do not judge anyone
	if r := reason(); strings.Contains(r, "min-sample") {
		t.Fatalf("no penalty, no floor: %s", r)
	}
}

// With the fees set aside the share of the reporter is below 100%: 99.99% is accepted, 100% is not, and the default (0 means 10%) is.
func TestZBFTReporterShareBound(t *testing.T) {
	reason := func(share uint64) string {
		c := &ZBFTConfig{BlockPeriod: 1, EpochPeriod: 30, Transport: "engine", TermLength: 90, TermFreeze: 60, RewardShareBps: 100, ReporterShareBps: share}
		if err := c.Check(); err != nil {
			return err.Error()
		}
		return ""
	}
	for share, refused := range map[uint64]bool{0: false, 9999: false, 10000: true} {
		if got := strings.Contains(reason(share), "reporter-share-bps"); got != refused {
			t.Errorf("share %d: refused=%v, want %v (%s)", share, got, refused, reason(share))
		}
	}
}

// The rules of the paper (slash-rule-bps) need terms, keep their range within the hashes the chain has, and an innocence window which the
// unbonding period holds.
func TestZBFTAccountabilityBounds(t *testing.T) {
	base := func() *ZBFTConfig {
		return &ZBFTConfig{BlockPeriod: 1, EpochPeriod: 30, Transport: "engine", TermLength: 90, TermFreeze: 60, UnbondingPeriod: 1000, SlashRuleBps: 500}
	}
	reason := func(c *ZBFTConfig) string {
		if err := c.Check(); err != nil {
			return err.Error()
		}
		return ""
	}
	if r := reason(base()); strings.Contains(r, "accountab") || strings.Contains(r, "slash-rule") || strings.Contains(r, "innocence") {
		t.Fatalf("the defaults are refused: %s", r)
	}
	for name, tc := range map[string]struct {
		mod  func(c *ZBFTConfig)
		want string
	}{
		"above 100%":              {func(c *ZBFTConfig) { c.SlashRuleBps = 10001 }, "slash-rule-bps"},
		"no terms":                {func(c *ZBFTConfig) { c.TermLength, c.TermFreeze = 0, 0 }, "needs terms"},
		"range beyond the hashes": {func(c *ZBFTConfig) { c.AccountabilityRange = 257 }, "256"},
		"delta fills the range":   {func(c *ZBFTConfig) { c.AccountabilityRange, c.AccountabilityDelta = 40, 30 }, "delta"},
		"window as the unbonding": {func(c *ZBFTConfig) { c.InnocenceWindow = 1000 }, "unbonding"},
		"committee too big":       {func(c *ZBFTConfig) { c.MaxCommitteeSize = 1025 }, "1024"},
		"window without a rate":   {func(c *ZBFTConfig) { c.SlashRuleBps, c.InnocenceWindow = 0, 10 }, "slash-rule-bps"},
	} {
		c := base()
		tc.mod(c)
		if got := reason(c); !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q does not mention %q", name, got, tc.want)
		}
	}
	ok := base()
	ok.AccountabilityRange, ok.AccountabilityDelta, ok.InnocenceWindow = 256, 5, 999
	if r := reason(ok); strings.Contains(r, "accountab") || strings.Contains(r, "innocence") || strings.Contains(r, "delta") {
		t.Fatalf("the limits are refused: %s", r)
	}
}
