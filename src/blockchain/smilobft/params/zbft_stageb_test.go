package params

import (
	"encoding/hex"
	"encoding/json"
	"math/big"
	"os"
	"strings"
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
		SeatSize: big.NewInt(1_000_000), RewardShareBps: 10000}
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
		"rules":                  {func(c *ZBFTConfig) { c.SlashRuleBps = 100 }, "rules of the paper"},
		"silent penalty":         {func(c *ZBFTConfig) { c.SilentBps, c.MinSample = 100, 8 }, "stage A"},
		"reporter share":         {func(c *ZBFTConfig) { c.ReporterShareBps = 10 }, "stage A"},
		"recovery fork":          {func(c *ZBFTConfig) { c.RecoveryForks = []ZBFTRecoveryFork{{Block: 5}} }, "recovery"},
		"reward share below all": {func(c *ZBFTConfig) { c.RewardShareBps = 9999 }, "10000"},
		"no reward share":        {func(c *ZBFTConfig) { c.RewardShareBps = 0 }, "10000"},
		"seat size 2^96":         {func(c *ZBFTConfig) { c.SeatSize = new(big.Int).Lsh(big.NewInt(1), 96) }, "2^96"},
		"no fee":                 {func(c *ZBFTConfig) { c.StageB.RelayFee = nil }, "relay-fee"},
		"negative fee":           {func(c *ZBFTConfig) { c.StageB.RelayFee = big.NewInt(-1) }, "relay-fee"},
		"fee 2^64":               {func(c *ZBFTConfig) { c.StageB.RelayFee = new(big.Int).Lsh(big.NewInt(1), 64) }, "relay-fee"},
		"fee as the seat":        {func(c *ZBFTConfig) { c.StageB.RelayFee = big.NewInt(1_000_000) }, "below seat-size"},
		"floor 0":                {func(c *ZBFTConfig) { c.StageB.SeatFloorBps = 0 }, "seat-floor-bps"},
		"floor above 100%":       {func(c *ZBFTConfig) { c.StageB.SeatFloorBps = 10001 }, "seat-floor-bps"},
		"min seats 6":            {func(c *ZBFTConfig) { c.StageB.MinSeats = 6 }, "min-seats"},
		"min seats above notes":  {func(c *ZBFTConfig) { c.StageB.MinSeats = 8 }, "at least min-seats"},
		"six notes":              {func(c *ZBFTConfig) { c.StageB.Notes = c.StageB.Notes[:6] }, "at least min-seats"},
		"windows do not fit":     {func(c *ZBFTConfig) { c.UnbondingPeriod = 3500 }, "do not fit"},
		"margin 0":               {func(c *ZBFTConfig) { c.StageB.RegMargin = 0 }, "reg-margin"},
		"margin above a quarter": {func(c *ZBFTConfig) { c.StageB.RegMargin = 1501 }, "reg-margin"},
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
	// one key of the term 0 is a network of one: allowed (as stage A allows one staker)
	c := stageBGood(t)
	for i := 1; i < 4; i++ {
		c.StageB.Notes[i].Key = nil
	}
	require.NoError(t, c.Check())
	c.StageB.MinSeats = 7
	require.NoError(t, c.Check())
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
