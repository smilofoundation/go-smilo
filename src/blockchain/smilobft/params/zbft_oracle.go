package params

import (
	"fmt"
	"math"
)

// ZBFTOracleConfig is the price oracle of a ZBFT chain: stakers vote prices with commit and reveal (staking operation 0x07), the block
// aggregates them at the end of each round (a seat-weighted median, the outliers are fined) and the price is in the state (operation 0x08,
// RPC zbft_getPrice). It is the oracle contract of Autonity as native code (docs/zbft.md, "The oracle"). A zero field takes the default
// of Resolved. No `oracle` key in the config: the chain has no oracle and is what it was without it.
type ZBFTOracleConfig struct {
	// Symbols are the prices which are voted (at most MaxOracleSymbols, each 1..MaxOracleSymbolLen bytes, all different).
	Symbols []string `json:"symbols"`
	// VotePeriod is the blocks of a round (default 30, at least MinOracleVotePeriod). A round closes in its last block.
	VotePeriod uint64 `json:"vote-period,omitempty"`
	// OutlierPercent: a report which differs from the median by more than this whole percent is an outlier (default 10).
	OutlierPercent uint64 `json:"outlier-percent,omitempty"`
	// SlashThreshold is in percent squared (default 225: 15%): an outlier whose squared difference is above it is fined
	// ((diff^2 - threshold) * confidence * SlashBaseBps / 10000 basis points of its stake, at most SlashCapBps).
	SlashThreshold uint64 `json:"slash-threshold,omitempty"`
	SlashBaseBps   uint64 `json:"slash-base-bps,omitempty"`
	SlashCapBps    uint64 `json:"slash-cap-bps,omitempty"`
	// RevealThreshold: more missed reveals than this in RevealReset rounds are fined with SlashCapBps (defaults 3 and 10).
	RevealThreshold uint64 `json:"reveal-threshold,omitempty"`
	RevealReset     uint64 `json:"reveal-reset,omitempty"`
	// QuorumBps: a symbol gets a new price only if the reports come from this share of the bonded seats (default 3334). MinReporters is
	// the least number of voters for a price and for a fine (default 3).
	QuorumBps    uint64 `json:"quorum-bps,omitempty"`
	MinReporters uint64 `json:"min-reporters,omitempty"`
	// MinSeats a staker needs to vote (default 1). MaxVoters is the voters of a round (default 128, at most MaxOracleVoters).
	MinSeats  uint64 `json:"min-seats,omitempty"`
	MaxVoters uint64 `json:"max-voters,omitempty"`
	// ShareBps is the part of the reward pool of a term which pays the voters by their score (0: no oracle reward). It needs reward-share-bps.
	ShareBps uint64 `json:"share-bps,omitempty"`
}

// Limits of the oracle.
const (
	MaxOracleSymbols        = 8
	MaxOracleSymbolLen      = 32
	MinOracleVotePeriod     = 10
	MaxOracleVoters         = 256
	DefaultOracleVotePeriod = 30
	// OracleHistory is how many closed rounds keep their price in the state.
	OracleHistory = 16
)

// Resolved is the config with the defaults of the zero fields.
func (o ZBFTOracleConfig) Resolved() ZBFTOracleConfig {
	def := func(v *uint64, d uint64) {
		if *v == 0 {
			*v = d
		}
	}
	def(&o.VotePeriod, DefaultOracleVotePeriod)
	def(&o.OutlierPercent, 10)
	def(&o.SlashThreshold, 225)
	def(&o.SlashBaseBps, 10)
	def(&o.SlashCapBps, 1000)
	def(&o.RevealThreshold, 3)
	def(&o.RevealReset, 10)
	def(&o.QuorumBps, 3334)
	def(&o.MinReporters, 3)
	def(&o.MinSeats, 1)
	def(&o.MaxVoters, 128)
	o.Symbols = append([]string(nil), o.Symbols...)
	return o
}

// OracleOn says whether the chain has an oracle.
func (c *ZBFTConfig) OracleOn() bool { return c != nil && c.Oracle != nil && len(c.Oracle.Symbols) > 0 }

// Check is the rule of the oracle config against the config of the chain it is in.
func (o *ZBFTOracleConfig) Check(c *ZBFTConfig) error {
	if len(o.Symbols) == 0 {
		return fmt.Errorf("zbft: the oracle has no symbols (leave the oracle out of the config for none)")
	}
	if len(o.Symbols) > MaxOracleSymbols {
		return fmt.Errorf("zbft: the oracle has %d symbols, at most %d", len(o.Symbols), MaxOracleSymbols)
	}
	seen := map[string]bool{}
	for _, s := range o.Symbols {
		if len(s) == 0 || len(s) > MaxOracleSymbolLen {
			return fmt.Errorf("zbft: the oracle symbol %q is not 1 to %d bytes", s, MaxOracleSymbolLen)
		}
		if seen[s] {
			return fmt.Errorf("zbft: the oracle symbol %q is twice in the list", s)
		}
		seen[s] = true
	}
	r := o.Resolved()
	if r.VotePeriod < MinOracleVotePeriod {
		return fmt.Errorf("zbft: the oracle vote-period %d is below %d blocks", r.VotePeriod, MinOracleVotePeriod)
	}
	if r.OutlierPercent > 100 {
		return fmt.Errorf("zbft: the oracle outlier-percent is above 100")
	}
	if r.SlashBaseBps > 10000 || r.SlashCapBps > 10000 || r.QuorumBps > 10000 || o.ShareBps > 5000 {
		return fmt.Errorf("zbft: an oracle basis point value is above 10000 (share-bps above 5000)")
	}
	if r.RevealThreshold >= r.RevealReset {
		return fmt.Errorf("zbft: the oracle reveal-threshold %d must be below reveal-reset %d", r.RevealThreshold, r.RevealReset)
	}
	if r.MaxVoters > MaxOracleVoters {
		return fmt.Errorf("zbft: the oracle max-voters %d is above %d", r.MaxVoters, MaxOracleVoters)
	}
	if r.MinReporters > r.MaxVoters {
		return fmt.Errorf("zbft: the oracle min-reporters %d is above max-voters %d", r.MinReporters, r.MaxVoters)
	}
	if r.VotePeriod > math.MaxInt32 {
		return fmt.Errorf("zbft: the oracle vote-period is too long")
	}
	// the stake which a fine is taken from must still be held when the round closes: a seat in the queue is burned too, but only until
	// it is released
	if c.UnbondingPeriod <= 2*r.VotePeriod {
		return fmt.Errorf("zbft: unbonding-period %d is not longer than two oracle rounds (%d): the stake of a voter must be held until its round closes", c.UnbondingPeriod, 2*r.VotePeriod)
	}
	if o.ShareBps > 0 && (c.RewardShareBps == 0 || c.TermLength == 0) {
		return fmt.Errorf("zbft: the oracle share-bps pays from the pool of the terms: it needs term-length and reward-share-bps")
	}
	return nil
}
