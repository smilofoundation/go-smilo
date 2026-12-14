package params

import (
	"encoding/json"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
)

func forkOf(block uint64, member byte, eject ...common.Address) ZBFTRecoveryFork {
	return ZBFTRecoveryFork{Block: block, Members: []ZBFTRecoveryMember{{Address: common.Address{member}, ConsensusKey: []byte{member}}}, Eject: eject}
}

func chainWith(forks ...ZBFTRecoveryFork) *ChainConfig {
	return &ChainConfig{ChainID: big.NewInt(1), ZBFT: &ZBFTConfig{BlockPeriod: 1, EpochPeriod: 30, RecoveryForks: forks}}
}

// The recovery forks of a chain which has blocks: one above the head is free (it is how the operators agree on a recovery); one the chain
// has reached can not be added, removed or changed, and the chain is rewound to the block before it.
func TestZBFTRecoveryForkCompatibility(t *testing.T) {
	none := chainWith()
	at40 := chainWith(forkOf(40, 1))
	for name, tc := range map[string]struct {
		stored, new *ChainConfig
		head        uint64
		rewind      uint64 // 0 = compatible
	}{
		"fork added above the head":      {none, at40, 35, 0},
		"fork added at the head":         {none, at40, 40, 39},
		"fork added below the head":      {none, at40, 90, 39},
		"fork removed above the head":    {at40, none, 35, 0},
		"fork removed once reached":      {at40, none, 41, 39},
		"fork changed above the head":    {at40, chainWith(forkOf(40, 2)), 35, 0},
		"fork changed once reached":      {at40, chainWith(forkOf(40, 2)), 40, 39},
		"fork ejects another staker":     {at40, chainWith(forkOf(40, 1, common.Address{9})), 50, 39},
		"same fork":                      {at40, chainWith(forkOf(40, 1)), 90, 0},
		"fork moved, old one reached":    {at40, chainWith(forkOf(45, 1)), 42, 39},
		"fork moved, both above":         {at40, chainWith(forkOf(45, 1)), 35, 0},
		"a second fork, the first same":  {at40, chainWith(forkOf(40, 1), forkOf(70, 3)), 50, 0},
		"a second fork below the head":   {at40, chainWith(forkOf(40, 1), forkOf(70, 3)), 80, 69},
		"no engine config on either end": {&ChainConfig{ChainID: big.NewInt(1)}, &ChainConfig{ChainID: big.NewInt(1)}, 80, 0},
	} {
		err := tc.stored.CheckCompatible(tc.new, tc.head, 0, true)
		switch {
		case tc.rewind == 0 && err != nil:
			t.Errorf("%s: refused: %v", name, err)
		case tc.rewind != 0 && err == nil:
			t.Errorf("%s: accepted", name)
		case tc.rewind != 0 && err.RewindToBlock != tc.rewind:
			t.Errorf("%s: rewinds to %d, want %d", name, err.RewindToBlock, tc.rewind)
		}
	}
}

// The parameters of a chain with blocks can not change, the recovery forks can.
func TestZBFTParametersCanNotChange(t *testing.T) {
	a := chainWith().ZBFT
	if err := a.CheckChange(chainWith(forkOf(40, 1)).ZBFT); err != nil {
		t.Fatalf("a recovery fork is not a change of the parameters: %v", err)
	}
	if err := a.CheckChange(chainWith().ZBFT); err != nil {
		t.Fatalf("the same: %v", err)
	}
	for name, change := range map[string]func(z *ZBFTConfig){
		"epoch period": func(z *ZBFTConfig) { z.EpochPeriod = 31 },
		"seat size":    func(z *ZBFTConfig) { z.SeatSize = big.NewInt(5) },
		"stakers":      func(z *ZBFTConfig) { z.Stakers = []ZBFTStaker{{Address: common.Address{1}, Seats: 1}} },
		"lottery":      func(z *ZBFTConfig) { z.Lottery = true },
		// the rewards change what a block does to the state: a chain with blocks can not take them up
		"reward share": func(z *ZBFTConfig) { z.RewardShareBps = 100 },
		"silent bps":   func(z *ZBFTConfig) { z.SilentBps = 100 },
		"min sample":   func(z *ZBFTConfig) { z.MinSample = 3 },
		// the rules of the paper punish keys: the same
		"slash rule": func(z *ZBFTConfig) { z.SlashRuleBps = 100 },
		"innocence":  func(z *ZBFTConfig) { z.InnocenceWindow = 10 },
		"acc range":  func(z *ZBFTConfig) { z.AccountabilityRange = 10 },
		"acc delta":  func(z *ZBFTConfig) { z.AccountabilityDelta = 10 },
	} {
		changed := chainWith().ZBFT
		change(changed)
		if err := a.CheckChange(changed); err == nil {
			t.Errorf("%s: a change of the parameters was accepted", name)
		}
	}
	var none *ZBFTConfig
	if err := none.CheckChange(nil); err != nil {
		t.Fatalf("no engine on either side: %v", err)
	}
	if err := none.CheckChange(a); err == nil {
		t.Fatal("an engine added to a chain with blocks")
	}
	if err := a.CheckChange(none); err == nil {
		t.Fatal("an engine taken from a chain with blocks")
	}
}

// The same fork written with "eject": [] in a genesis file and read back from the stored config (which leaves the empty field out) is
// the same fork: `geth init` of the same file must not be refused.
func TestZBFTForkCompatibilityIgnoresAnEmptyEject(t *testing.T) {
	var fromFile ZBFTConfig
	if err := json.Unmarshal([]byte(`{"block-period":1,"epoch-period":30,"recovery-forks":[{"block":4,"members":[{"address":"0x0100000000000000000000000000000000000000","consensusKey":"0x01"}],"eject":[]}]}`), &fromFile); err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(&fromFile)
	if err != nil {
		t.Fatal(err)
	}
	var stored ZBFTConfig
	if err := json.Unmarshal(raw, &stored); err != nil {
		t.Fatal(err)
	}
	a := &ChainConfig{ChainID: big.NewInt(1), ZBFT: &stored}
	b := &ChainConfig{ChainID: big.NewInt(1), ZBFT: &fromFile}
	if err := a.CheckCompatible(b, 10, 0, true); err != nil {
		t.Fatalf("the same fork is refused: %v", err)
	}
	if err := a.ZBFT.CheckChange(b.ZBFT); err != nil {
		t.Fatalf("the same parameters are refused: %v", err)
	}
}

// A key which is left out and the same key with its default are the same config for `geth init`.
func TestZBFTCheckChangeTreatsDefaultsAsTheSame(t *testing.T) {
	left := &ZBFTConfig{BlockPeriod: 1, EpochPeriod: 30, SeatSize: big.NewInt(1000)}
	explicit := &ZBFTConfig{BlockPeriod: 1, EpochPeriod: 30, SeatSize: big.NewInt(1000), Transport: "engine", SlashCorrelationBps: 100,
		SlashEquivocationBps: 1000, SlashRevealBps: 10, ReporterShareBps: 1000, JailTerms: 2, LotteryWinners: 2, LotteryWindowMS: 200,
		TermFreeze: 60, MaxCommitteeSize: 100}
	if err := left.CheckChange(explicit); err != nil {
		t.Fatalf("defaults written out are refused: %v", err)
	}
	if err := explicit.CheckChange(left); err != nil {
		t.Fatalf("defaults left out are refused: %v", err)
	}
	changed := *explicit
	changed.SlashCorrelationBps = 200
	if err := left.CheckChange(&changed); err == nil {
		t.Fatalf("a real change is accepted")
	}
}

// A min-sample which is left out and the default of one block are the same parameter: a chain which writes it is not refused.
func TestZBFTMinSampleDefaultIsNotAChange(t *testing.T) {
	stored := chainWith().ZBFT
	explicit := chainWith().ZBFT
	explicit.MinSample = 1
	if err := stored.CheckChange(explicit); err != nil {
		t.Fatalf("min-sample 1 is the default: %v", err)
	}
	if err := explicit.CheckChange(stored); err != nil {
		t.Fatalf("min-sample left out is the default: %v", err)
	}
}

// The defaults of the accountability of the rules are not a change: written out or left out, the same chain.
func TestZBFTAccountabilityDefaultsAreNotAChange(t *testing.T) {
	stored := chainWith().ZBFT
	stored.SlashRuleBps = 500
	explicit := chainWith().ZBFT
	explicit.SlashRuleBps = 500
	explicit.InnocenceWindow, explicit.AccountabilityRange, explicit.AccountabilityDelta = DefaultInnocenceWindow, DefaultAccountabilityRange, DefaultAccountabilityDelta
	if err := stored.CheckChange(explicit); err != nil {
		t.Fatalf("the defaults written out: %v", err)
	}
	if err := explicit.CheckChange(stored); err != nil {
		t.Fatalf("the defaults left out: %v", err)
	}
	explicit.InnocenceWindow = 7
	if err := stored.CheckChange(explicit); err == nil {
		t.Fatalf("another window is a change")
	}
}
