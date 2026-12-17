package params

import (
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// stageBKeyBlob reads the key of a circuit from the fixture of the stageb package (a real key of a real circuit, of gnark).
func stageBKeyBlob(t testing.TB, name string) hexutil.Bytes {
	raw, err := os.ReadFile("../consensus/zbft/stageb/testdata/" + name + ".json")
	require.NoError(t, err)
	var f struct {
		Alpha, Beta, Gamma, Delta string
		K                         []string
	}
	require.NoError(t, json.Unmarshal(raw, &f))
	var blob []byte
	for _, s := range append([]string{f.Alpha, f.Beta, f.Gamma, f.Delta}, f.K...) {
		b, err := hex.DecodeString(s)
		require.NoError(t, err)
		blob = append(blob, b...)
	}
	return blob
}

// StageBGoodConfig is a valid stage B config (a helper of the tests of this and other packages).
func stageBGood(t testing.TB) *ZBFTConfig {
	c := &ZBFTConfig{BlockPeriod: 1, EpochPeriod: 30, Transport: "engine", TermLength: 6000, TermFreeze: 60, UnbondingPeriod: 1000,
		SeatSize: big.NewInt(1_000_000), RewardShareBps: 10000, MinSample: 8}
	b := &ZBFTStageB{RelayFee: big.NewInt(1000), SeatFloorBps: 8000, RegMargin: 10}
	b.Keys = ZBFTStageBKeys{Register: stageBKeyBlob(t, "register"), Deposit: stageBKeyBlob(t, "deposit"), Exit: stageBKeyBlob(t, "exit"),
		Bond: stageBKeyBlob(t, "bond"), Unshield: stageBKeyBlob(t, "unshield")}
	for i := 0; i < 7; i++ {
		n := ZBFTStageBNote{Commit: common.BigToHash(big.NewInt(int64(100 + i))).Bytes()}
		if i < 4 {
			sk, err := blst.RandKey()
			require.NoError(t, err)
			n.Key = &ZBFTStageBKey{Seal: common.BigToAddress(big.NewInt(int64(1 + i))), BLS: sk.PublicKey().Marshal(), POP: make([]byte, 96)}
		}
		b.Notes = append(b.Notes, n)
	}
	c.StageB = b
	return c
}

func TestStageBConfigIsValid(t *testing.T) {
	c := stageBGood(t)
	require.NoError(t, c.Check())
	require.True(t, c.StageBOn())
	require.False(t, (&ZBFTConfig{}).StageBOn())
	require.False(t, (*ZBFTConfig)(nil).StageBOn())
	keys, err := c.StageB.VerifyingKeys()
	require.NoError(t, err)
	again, _ := c.StageB.VerifyingKeys()
	require.True(t, keys == again, "the keys are parsed once")
	require.Equal(t, uint64(7), c.StageB.MinSeatsOrDefault())
}

func TestStageBConfigCheck(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(c *ZBFTConfig)
		want   string
	}{
		"no terms":               {func(c *ZBFTConfig) { c.TermLength, c.TermFreeze = 0, 0 }, "need terms"},
		"stakers":                {func(c *ZBFTConfig) { c.Stakers = []ZBFTStaker{{}} }, "no stakers"},
		"oracle":                 {func(c *ZBFTConfig) { c.Oracle = &ZBFTOracleConfig{Symbols: []string{"A"}} }, "no oracle"},
		"rules without a bond":   {func(c *ZBFTConfig) { c.SlashRuleBps = 100 }, "report-bond"},
		"no sample":              {func(c *ZBFTConfig) { c.MinSample = 0 }, "min-sample"},
		"sample of 7":            {func(c *ZBFTConfig) { c.MinSample = 7 }, "min-sample"},
		"silent without sample":  {func(c *ZBFTConfig) { c.SilentBps, c.MinSample = 100, 0 }, "min-sample"},
		"report reward negative": {func(c *ZBFTConfig) { c.StageB.ReportReward = big.NewInt(-1) }, "report-reward"},
		"report reward 2^96":     {func(c *ZBFTConfig) { c.StageB.ReportReward = new(big.Int).Lsh(big.NewInt(1), 96) }, "report-reward"},
		// least penalty: 8000 bps of a seat of 1,000,000 at the default base rate of 1000 bps = 80,000
		"report reward at half the least":  {func(c *ZBFTConfig) { c.StageB.ReportReward = big.NewInt(40_000) }, "least penalty"},
		"report reward above a lower base": {func(c *ZBFTConfig) { c.SlashEquivocationBps = 500; c.StageB.ReportReward = big.NewInt(20_000) }, "least penalty"},
		"jail terms":                       {func(c *ZBFTConfig) { c.JailTerms = 2 }, "jail-terms"},
		"rotation below half":              {func(c *ZBFTConfig) { c.StageB.RotationBps = 4999 }, "rotation-bps"},
		"rotation above all":               {func(c *ZBFTConfig) { c.StageB.RotationBps = 10001 }, "rotation-bps"},
		"settle blocks above the default":  {func(c *ZBFTConfig) { c.StageB.SettleBlocks = 1025 }, "settle-blocks"},
		"register lane above 255":          {func(c *ZBFTConfig) { c.StageB.AnonRegisters = 256 }, "anon-registers-per-block"},
		"other lane above 255":             {func(c *ZBFTConfig) { c.StageB.AnonOther = 256 }, "anon-other-per-block"},
		"fork ejects": {func(c *ZBFTConfig) {
			f := stageBFork(t, 100, 4, 0)
			f.Eject = []common.Address{{1}}
			c.RecoveryForks = []ZBFTRecoveryFork{f}
		}, "ejects"},
		"fork at the end of a term, no keys": {func(c *ZBFTConfig) { c.RecoveryForks = []ZBFTRecoveryFork{stageBFork(t, 6000, 4, 0)} }, "needs keys"},
		"fork too many keys":                 {func(c *ZBFTConfig) { c.RecoveryForks = []ZBFTRecoveryFork{stageBFork(t, 6000, 4, StageBMaxForkKeys+1)} }, "more keys"},
		"fork keys of two":                   {func(c *ZBFTConfig) { c.RecoveryForks = []ZBFTRecoveryFork{stageBFork(t, 6000, 4, 2)} }, "keys, a BFT network"},
		"fork members above the committee": {func(c *ZBFTConfig) {
			c.MaxCommitteeSize = 4
			c.RecoveryForks = []ZBFTRecoveryFork{stageBFork(t, 100, 5, 0)}
		}, "more members"},
		"reporter share":              {func(c *ZBFTConfig) { c.ReporterShareBps = 10 }, "stage A"},
		"recovery fork of no members": {func(c *ZBFTConfig) { c.RecoveryForks = []ZBFTRecoveryFork{{Block: 5}} }, "members"},
		"reward share below all":      {func(c *ZBFTConfig) { c.RewardShareBps = 9999 }, "10000"},
		"no reward share":             {func(c *ZBFTConfig) { c.RewardShareBps = 0 }, "10000"},
		"seat size 2^96":              {func(c *ZBFTConfig) { c.SeatSize = new(big.Int).Lsh(big.NewInt(1), 96) }, "2^96"},
		"no fee":                      {func(c *ZBFTConfig) { c.StageB.RelayFee = nil }, "relay-fee"},
		"negative fee":                {func(c *ZBFTConfig) { c.StageB.RelayFee = big.NewInt(-1) }, "relay-fee"},
		"fee 2^64":                    {func(c *ZBFTConfig) { c.StageB.RelayFee = new(big.Int).Lsh(big.NewInt(1), 64) }, "relay-fee"},
		"fee as the seat":             {func(c *ZBFTConfig) { c.StageB.RelayFee = big.NewInt(1_000_000) }, "below seat-size"},
		"floor 0":                     {func(c *ZBFTConfig) { c.StageB.SeatFloorBps = 0 }, "seat-floor-bps"},
		"floor above 100%":            {func(c *ZBFTConfig) { c.StageB.SeatFloorBps = 10001 }, "seat-floor-bps"},
		"min seats 6":                 {func(c *ZBFTConfig) { c.StageB.MinSeats = 6 }, "min-seats"},
		"min seats above notes":       {func(c *ZBFTConfig) { c.StageB.MinSeats = 8 }, "at least min-seats"},
		"six notes":                   {func(c *ZBFTConfig) { c.StageB.Notes = c.StageB.Notes[:6] }, "at least min-seats"},
		"windows do not fit":          {func(c *ZBFTConfig) { c.UnbondingPeriod = 3500 }, "do not fit"},
		"margin 0":                    {func(c *ZBFTConfig) { c.StageB.RegMargin = 0 }, "reg-margin"},
		"margin above a quarter":      {func(c *ZBFTConfig) { c.StageB.RegMargin = 1501 }, "reg-margin"},
		"a commit above the mod": {func(c *ZBFTConfig) {
			c.StageB.Notes[5].Commit = common.HexToHash("0xffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff").Bytes()
		}, "genesis note 5"},
		"a short commit":        {func(c *ZBFTConfig) { c.StageB.Notes[5].Commit = []byte{1} }, "genesis note 5"},
		"a commit twice":        {func(c *ZBFTConfig) { c.StageB.Notes[5].Commit = c.StageB.Notes[4].Commit }, "earlier one"},
		"zero seal address":     {func(c *ZBFTConfig) { c.StageB.Notes[0].Key.Seal = common.Address{} }, "wrong size"},
		"short pop":             {func(c *ZBFTConfig) { c.StageB.Notes[0].Key.POP = []byte{1} }, "wrong size"},
		"seal twice":            {func(c *ZBFTConfig) { c.StageB.Notes[1].Key.Seal = c.StageB.Notes[0].Key.Seal }, "used twice"},
		"bls twice":             {func(c *ZBFTConfig) { c.StageB.Notes[1].Key.BLS = c.StageB.Notes[0].Key.BLS }, "used twice"},
		"bls not a key":         {func(c *ZBFTConfig) { c.StageB.Notes[1].Key.BLS = make([]byte, 48) }, "BLS public key"},
		"two keys of term 0":    {func(c *ZBFTConfig) { c.StageB.Notes[1].Key, c.StageB.Notes[2].Key = nil, nil }, "one or at least four"},
		"a key which is a blob": {func(c *ZBFTConfig) { c.StageB.Keys.Exit = c.StageB.Keys.Exit[:100] }, "stage B key 2"},
		"two circuits one key":  {func(c *ZBFTConfig) { c.StageB.Keys.Unshield = c.StageB.Keys.Exit }, "the same"},
		"the bond key as exit":  {func(c *ZBFTConfig) { c.StageB.Keys.Exit = c.StageB.Keys.Bond }, "public inputs"},
	} {
		c := stageBGood(t)
		tc.change(c)
		err := c.Check()
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: refused for another reason: %v (want %q)", name, err, tc.want)
		}
	}
	// the silent penalty and the report reward of stage B, just below their limits
	c := stageBGood(t)
	c.SilentBps = 100
	c.StageB.ReportReward = big.NewInt(39_999)
	require.NoError(t, c.Check())
	require.Equal(t, int64(80_000), c.StageB.LeastPenalty(c).Int64())
	c.SlashEquivocationBps = 500
	require.Equal(t, int64(40_000), c.StageB.LeastPenalty(c).Int64())
	c.StageB.ReportReward = big.NewInt(19_999)
	require.NoError(t, c.Check())
	rawc, err := json.Marshal(c)
	require.NoError(t, err)
	require.Contains(t, string(rawc), `"report-reward":19999`)
	// one key of the term 0 is a network of one: allowed (as stage A allows one staker)
	c = stageBGood(t)
	for i := 1; i < 4; i++ {
		c.StageB.Notes[i].Key = nil
	}
	require.NoError(t, c.Check())
	c.StageB.MinSeats = 7
	require.NoError(t, c.Check())
}

// stageBFork is a recovery fork of `members` members and `keys` keys (distinct keys, valid BLS keys).
var stageBForkAddr atomic.Uint32

func stageBFork(t testing.TB, block uint64, members, keys int) ZBFTRecoveryFork {
	f := ZBFTRecoveryFork{Block: block}
	add := func(n int) []ZBFTRecoveryMember {
		var out []ZBFTRecoveryMember
		for i := 0; i < n; i++ {
			sk, err := blst.RandKey()
			require.NoError(t, err)
			out = append(out, ZBFTRecoveryMember{Address: common.BigToAddress(big.NewInt(int64(0x1000 + stageBForkAddr.Add(1)))), ConsensusKey: sk.PublicKey().Marshal()})
		}
		return out
	}
	f.Members = add(members)
	f.Keys = add(keys)
	return f
}

// The stage B settings of the rotation, the windows with a shorter settlement, and the forks of a stage B chain.
func TestStageBRotationSettingsAndForks(t *testing.T) {
	c := stageBGood(t)
	require.Equal(t, uint64(6666), c.StageB.RotationBpsOrDefault())
	require.Equal(t, uint64(1024), c.StageB.SettleBlocksOrDefault())
	for _, bps := range []uint64{5000, 6666, 6667, 10000} {
		c.StageB.RotationBps = bps
		require.NoError(t, c.Check(), "%d", bps)
	}
	// the windows: U + S + F + T/4 <= T. With T 6000, F 60 and U 1000 the settlement may be 3440 at most, which is above the cap of 1024
	c.StageB.RotationBps = 0
	c.UnbondingPeriod = 3500
	require.Error(t, c.Check(), "3500 + 1024 + 60 + 1500 does not fit")
	c.StageB.SettleBlocks = 940
	require.NoError(t, c.Check(), "3500 + 940 + 60 + 1500 = 6000 fits")
	c.StageB.SettleBlocks = 941
	require.Error(t, c.Check())

	// a fork inside a term (the members are keys of that term), and one at the end of a term with its keys
	c = stageBGood(t)
	c.RecoveryForks = []ZBFTRecoveryFork{stageBFork(t, 100, 4, 0), stageBFork(t, 6000, 4, 4), stageBFork(t, 12000, 1, 1)}
	require.NoError(t, c.Check())
	c.RecoveryForks[0].Keys = stageBFork(t, 0, 0, 4).Keys // a fork inside a term may name keys too
	require.NoError(t, c.Check())
	// the same address or the same key in the members and the keys is refused (one key is not two)
	f := stageBFork(t, 6000, 4, 4)
	f.Keys[0] = f.Members[0]
	c.RecoveryForks = []ZBFTRecoveryFork{f}
	require.Error(t, c.Check())
	// a stage A chain has no keys in a fork
	a := &ZBFTConfig{BlockPeriod: 1, EpochPeriod: 30, Transport: "engine", TermLength: 6000, TermFreeze: 60, SeatSize: big.NewInt(1)}
	a.StageB = nil
	a.SeatSize = big.NewInt(1)
	a.RecoveryForks = []ZBFTRecoveryFork{stageBFork(t, 100, 4, 4)}
	a.Stakers = nil
	err := a.Check()
	require.Error(t, err)
	require.Contains(t, err.Error(), "stage B", "a fork of a stage A chain has no keys")
	require.Equal(t, uint64(0), a.TermOfBlock(0))
	require.Equal(t, uint64(0), a.TermOfBlock(6000))
	require.Equal(t, uint64(1), a.TermOfBlock(6001))
	require.Equal(t, uint64(0), (&ZBFTConfig{}).TermOfBlock(5))
}

// A stage B config with the defaults written out is the same parameters as one which leaves them out (a chain with blocks must not
// refuse the file because the operator wrote the default), and the forks are compared with their keys.
func TestStageBChangeIgnoresDefaultsAndSeesForkKeys(t *testing.T) {
	a := stageBGood(t)
	raw, err := json.Marshal(a)
	require.NoError(t, err)
	b := new(ZBFTConfig)
	require.NoError(t, json.Unmarshal(raw, b))
	b.StageB.RotationBps, b.StageB.SettleBlocks, b.StageB.MinSeats = 6666, 1024, 7
	require.NoError(t, a.CheckChange(b))
	require.Equal(t, uint64(0), a.StageB.RotationBps, "the config of the caller is not changed")
	b.StageB.RotationBps = 7000
	require.Error(t, a.CheckChange(b)) // (the message holds the whole config: not printed)

	fa := stageBFork(t, 6000, 4, 4)
	fb := fa
	fb.Keys = append([]ZBFTRecoveryMember(nil), fa.Keys...)
	require.Equal(t, zbftForkKey(fa), zbftForkKey(fb))
	fb.Keys[1].ConsensusKey = fa.Keys[2].ConsensusKey
	require.NotEqual(t, zbftForkKey(fa), zbftForkKey(fb), "a fork with other keys is another fork")
	fc := fa
	fc.Keys = nil
	require.NotEqual(t, zbftForkKey(fa), zbftForkKey(fc))
}

// A stage A config is not changed by stage B: no key in its JSON, and a stage B config round trips.
func TestStageBConfigJSON(t *testing.T) {
	a := &ZBFTConfig{BlockPeriod: 1, EpochPeriod: 30, SeatSize: big.NewInt(1), Stakers: []ZBFTStaker{}}
	raw, err := json.Marshal(a)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "stage-b")

	c := stageBGood(t)
	raw, err = json.Marshal(c)
	require.NoError(t, err)
	var back ZBFTConfig
	require.NoError(t, json.Unmarshal(raw, &back))
	require.NoError(t, back.Check())
	require.Equal(t, c.StageB.Notes[0].Commit, back.StageB.Notes[0].Commit)
	require.Equal(t, c.StageB.Keys.Bond, back.StageB.Keys.Bond)
	require.Equal(t, c.StageB.RelayFee, back.StageB.RelayFee)
	require.Nil(t, back.StageB.Notes[6].Key)
	require.NotNil(t, back.StageB.Notes[0].Key)
}

func TestStageBDomain(t *testing.T) {
	d, err := StageBDomain(big.NewInt(1337))
	require.NoError(t, err)
	d2, _ := StageBDomain(big.NewInt(1338))
	require.NotEqual(t, d, d2)
	_, err = StageBDomain(new(big.Int).Lsh(big.NewInt(1), 255))
	require.Error(t, err)
}

// The bound on the report reward holds against the worst holder: a note which has two keys, both reported, whatever the rates of the two
// (each at least the base rate, the first and second slot of the circuit: the second penalty is taken on the balance after the first), at
// the least balance of a note which registers. The reward is paid for each report; the penalties together must exceed both.
func TestStageBReportRewardBoundHoldsForTwoKeys(t *testing.T) {
	c := stageBGood(t)
	least := c.StageB.LeastPenalty(c)
	reward := new(big.Int).Rsh(least, 1)
	reward.Sub(reward, big.NewInt(1)) // the largest reward the config accepts
	c.StageB.ReportReward = reward
	require.NoError(t, c.Check())
	floor := new(big.Int).Mul(c.SeatSize, big.NewInt(int64(c.StageB.SeatFloorBps)))
	floor.Quo(floor, big.NewInt(10000))
	pay := func(bal *big.Int, rate int64) *big.Int {
		p := new(big.Int).Mul(bal, big.NewInt(rate))
		return p.Quo(p, big.NewInt(10000))
	}
	for _, bal := range []*big.Int{floor, new(big.Int).Add(floor, big.NewInt(1)), c.SeatSize, new(big.Int).Mul(c.SeatSize, big.NewInt(1000))} {
		for r0 := int64(1000); r0 <= 10000; r0 += 700 {
			for r1 := int64(1000); r1 <= 10000; r1 += 700 {
				p0 := pay(bal, r0)
				p1 := pay(new(big.Int).Sub(bal, p0), r1)
				both := new(big.Int).Add(p0, p1)
				twice := new(big.Int).Lsh(reward, 1)
				if both.Cmp(twice) <= 0 {
					t.Fatalf("balance %s, rates %d and %d: the penalties %s do not exceed two rewards %s", bal, r0, r1, both, twice)
				}
			}
		}
		// a note whose first key was silent (a rate of silent-bps, up to a hundred percent) and whose second is guilty: the guilty one
		// is what is reported, and the penalties together are still above one reward
		for s := int64(0); s <= 10000; s += 500 {
			p0 := pay(bal, s)
			p1 := pay(new(big.Int).Sub(bal, p0), 1000)
			if both := new(big.Int).Add(p0, p1); both.Cmp(reward) <= 0 {
				t.Fatalf("balance %s, silent rate %d then guilty at the base: %s does not exceed the reward %s", bal, s, both, reward)
			}
		}
	}
}

// The lanes of a block: defaults, bounds, the JSON names, and a config which writes the default is the config which does not.
func TestStageBLanes(t *testing.T) {
	c := stageBGood(t)
	require.Equal(t, uint64(24), c.StageB.AnonRegistersOrDefault())
	require.Equal(t, uint64(8), c.StageB.AnonOtherOrDefault())
	c.StageB.AnonRegisters, c.StageB.AnonOther = 255, 1
	require.NoError(t, c.Check())
	require.Equal(t, uint64(255), c.StageB.AnonRegistersOrDefault())
	require.Equal(t, uint64(1), c.StageB.AnonOtherOrDefault())
	raw, err := json.Marshal(c)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"anon-registers-per-block":255`)
	require.Contains(t, string(raw), `"anon-other-per-block":1`)
	var back ZBFTConfig
	require.NoError(t, json.Unmarshal(raw, &back))
	require.Equal(t, uint64(255), back.StageB.AnonRegisters)
	require.Equal(t, uint64(1), back.StageB.AnonOther)
	// the default is not written when it is not set
	raw, err = json.Marshal(stageBGood(t))
	require.NoError(t, err)
	require.NotContains(t, string(raw), "anon-")

	// the default written out is no change; another value is one (it decides which blocks are valid)
	a := stageBGood(t)
	raw, err = json.Marshal(a)
	require.NoError(t, err)
	b := new(ZBFTConfig)
	require.NoError(t, json.Unmarshal(raw, b))
	b.StageB.AnonRegisters, b.StageB.AnonOther = StageBAnonRegisters, StageBAnonOther
	require.NoError(t, a.CheckChange(b))
	require.Equal(t, uint64(0), a.StageB.AnonRegisters)
	b.StageB.AnonOther = 9
	require.Error(t, a.CheckChange(b))
}

// The rules of the paper on stage B (operation 0x16): slash-rule-bps needs a bond, and the windows of an accusation fit the unbonding period.
func TestStageBRulesConfig(t *testing.T) {
	rules := func(c *ZBFTConfig) {
		c.SlashRuleBps, c.InnocenceWindow, c.AccountabilityRange, c.AccountabilityDelta = 2000, 60, 128, 10
		c.StageB.ReportBond = big.NewInt(1000)
	}
	good := stageBGood(t)
	rules(good)
	require.NoError(t, good.Check())

	for name, tc := range map[string]struct {
		change func(c *ZBFTConfig)
		want   string
	}{
		"no bond":             {func(c *ZBFTConfig) { c.StageB.ReportBond = nil }, "report-bond"},
		"a bond of 0":         {func(c *ZBFTConfig) { c.StageB.ReportBond = new(big.Int) }, "report-bond"},
		"a negative bond":     {func(c *ZBFTConfig) { c.StageB.ReportBond = big.NewInt(-1) }, "report-bond"},
		"a bond of 2^96":      {func(c *ZBFTConfig) { c.StageB.ReportBond = new(big.Int).Lsh(big.NewInt(1), 96) }, "report-bond"},
		"a bond below reward": {func(c *ZBFTConfig) { c.StageB.ReportReward = big.NewInt(1001) }, "below stage-b.report-reward"},
		"a bond without rules": {func(c *ZBFTConfig) {
			c.SlashRuleBps, c.InnocenceWindow, c.AccountabilityRange, c.AccountabilityDelta = 0, 0, 0, 0
		}, "slash-rule-bps"},
		// 128 accusations a block, the window and the age of a message: 60 + 128 + 10 = 198 must be below the unbonding period
		"a window which leaves no accusable tail": {func(c *ZBFTConfig) { c.UnbondingPeriod = 198 }, "last blocks of a term"},
		"a window as long as the unbonding":       {func(c *ZBFTConfig) { c.InnocenceWindow = 1000 }, "innocence-window"},
		"a window which wraps the sum":            {func(c *ZBFTConfig) { c.InnocenceWindow = ^uint64(0) - 100 }, "innocence-window"},
		"a range above the hashes":                {func(c *ZBFTConfig) { c.AccountabilityRange = 257 }, "accountability-range"},
		"rules above a hundred percent":           {func(c *ZBFTConfig) { c.SlashRuleBps = 10001 }, "slash-rule-bps"},
		// the least penalty is at the least rate of the two bases: 8000 bps of a seat of 1,000,000 at 500 bps is 40,000, twice the reward must be below it
		"a reward above half the rule penalty": {func(c *ZBFTConfig) { c.SlashRuleBps = 500; c.StageB.ReportReward = big.NewInt(20_000) }, "least penalty"},
	} {
		c := stageBGood(t)
		rules(c)
		tc.change(c)
		err := c.Check()
		if err == nil {
			t.Errorf("%s: accepted", name)
		} else if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: refused for another reason: %v (want %q)", name, err, tc.want)
		}
	}
	// just inside the limits
	c := stageBGood(t)
	rules(c)
	c.UnbondingPeriod = 199
	c.StageB.ReportReward = big.NewInt(1000) // the bond is the reward
	require.NoError(t, c.Check())
	c.SlashRuleBps = 500
	c.StageB.ReportReward, c.StageB.ReportBond = big.NewInt(19_999), big.NewInt(30_000)
	require.NoError(t, c.Check())
	require.Equal(t, int64(40_000), c.StageB.LeastPenalty(c).Int64(), "the rule rate is the lower base")
	c.SlashRuleBps = 5000
	require.Equal(t, int64(80_000), c.StageB.LeastPenalty(c).Int64(), "the equivocation rate is the lower base")
	raw, err := json.Marshal(c)
	require.NoError(t, err)
	require.Contains(t, string(raw), `"report-bond":30000`)
	// the bond is part of the config a node reads back
	var back ZBFTConfig
	require.NoError(t, json.Unmarshal(raw, &back))
	require.Equal(t, int64(30000), back.StageB.ReportBond.Int64())
}
