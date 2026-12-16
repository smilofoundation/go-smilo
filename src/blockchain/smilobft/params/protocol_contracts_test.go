package params

import (
	"encoding/json"
	"math/big"
	"net"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

func TestPrepareAutonityContract(t *testing.T) {
	key1, _ := crypto.GenerateKey()
	addr1 := crypto.PubkeyToAddress(key1.PublicKey)
	node1 := enode.NewV4(&key1.PublicKey, net.ParseIP("127.0.0.1"), 30303, 0)

	key2, _ := crypto.GenerateKey()
	addr2 := crypto.PubkeyToAddress(key2.PublicKey)
	node2 := enode.NewV4(&key2.PublicKey, net.ParseIP("127.0.0.1"), 30303, 0)

	contractConfig := AutonityContractGenesis{
		Operator: common.HexToAddress("0xff"),
		Bytecode: "some code",
		ABI:      "some abi",
		Users: []User{
			{
				Enode:   node1.String(),
				Type:    UserStakeHolder,
				Address: &addr1,
			},
			{
				Enode:   node2.String(),
				Type:    UserValidator,
				Address: &addr2,
			},
		},
	}
	require.NoError(t, contractConfig.Prepare(""))
}

func TestPrepareAutonityContract_ParticipantHaveStake_Fail(t *testing.T) {
	contractConfig := AutonityContractGenesis{
		Bytecode: "some code",
		ABI:      "some abi",
		Operator: common.HexToAddress("0xff"),
		Users: []User{
			{
				Enode: "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303",
				Type:  UserParticipant,
				Stake: 10,
			},
		},
	}
	require.Error(t, contractConfig.Prepare(""), "Expecting Prepare to return error")
}

func TestPrepareAutonityContract_ByteCodeMissed_Fail(t *testing.T) {
	address := common.HexToAddress("0x123")
	contractConfig := AutonityContractGenesis{
		ABI:      "some abi",
		Operator: common.HexToAddress("0xff"),
		Users: []User{
			{
				Address: &address,
				Enode:   "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303",
				Type:    UserParticipant,
			},
		},
	}

	require.Error(t, contractConfig.Prepare(""), "Expecting Prepare to return error")
}

func TestPrepareAutonityContract_InvalidAddrOrEnode_Fail(t *testing.T) {
	address := common.HexToAddress("0x123")
	contractConfig := AutonityContractGenesis{
		Bytecode: "some code",
		ABI:      "some abi",
		Operator: common.HexToAddress("0xff"),

		Users: []User{
			{
				Address: &address,
				Enode:   "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303",
				Type:    UserParticipant,
			},
		},
	}
	require.Error(t, contractConfig.Prepare(""), "Expecting Prepare to return error")
}

func TestPrepareAutonityContract_GovernanceOperatorNotExisted_Fail(t *testing.T) {
	contractConfig := AutonityContractGenesis{
		Bytecode: "some code",
		ABI:      "some abi",
		Users:    []User{},
	}
	require.Error(t, contractConfig.Prepare(""), "Expecting Prepare to return error")
}
func TestPrepareAutonityContract_AddsUserAddress(t *testing.T) {
	contractConfig := &AutonityContractGenesis{
		Bytecode: "some code",
		ABI:      "some abi",
		Users: []User{
			{
				Enode: "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303",
				Type:  UserValidator,
				Stake: 1,
			},
		},
	}
	require.NoError(t, contractConfig.Prepare(""))
	require.NotNil(t, contractConfig.Users[0].Address, "Failed to add user address")
}

func TestAccountabilityGenesis(t *testing.T) {
	require.NoError(t, DefaultAccountabilityConfig.Validate(), "the default accountability genesis")

	for name, mutate := range map[string]func(*AccountabilityGenesis){
		"no innocence proof window": func(a *AccountabilityGenesis) { a.InnocenceProofSubmissionWindow = 0 },
	} {
		genesis := *DefaultAccountabilityConfig
		mutate(&genesis)
		require.Error(t, genesis.Validate(), name)
	}
}

// Autonity 0.12.1 writes the symbols of the oracle with a dash (NTN-USD), as the oracle servers do; 0.14.0 priced the
// coins in USDC (NTN-USDC), 1.1.1 is back to USD. The supply control contract has every coin which can exist.
func TestDefaultGenesisOfTheSystemContracts(t *testing.T) {
	for _, symbol := range append(append([]string{}, OracleInitialSymbols...), DefaultAcuContractGenesis.Symbols...) {
		require.Contains(t, symbol, "-", "symbol %q", symbol)
		require.NotContains(t, symbol, "/", "symbol %q", symbol)
	}
	require.Contains(t, OracleInitialSymbols, "NTN-USD")
	require.Contains(t, OracleInitialSymbols, "ATN-USD")
	max := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 256), big.NewInt(1))
	require.Equal(t, 0, max.Cmp((*big.Int)(DefaultSupplyControlGenesis.InitialAllocation)))
	require.NoError(t, DefaultAccountabilityConfig.Validate())
	require.NoError(t, TestAccountabilityConfig.Validate())
}

// The chain config is stored in the database as JSON and read again when the node starts. The inflation curve
// convexity is negative by default (an int256 of the contract): go-ethereum's math.HexOrDecimal256 writes "-0x..." and
// does not read it, the node then found no chain config and started as another chain (the e2e tests found it).
func TestInflationCurveConvexityIsReadBack(t *testing.T) {
	config := &ChainConfig{InflationContractConfig: &InflationControllerGenesis{}}
	config.InflationContractConfig.SetDefaults()
	require.Equal(t, -1, (*big.Int)(config.InflationContractConfig.InflationCurveConvexity).Sign(), "the default is negative")

	data, err := json.Marshal(config)
	require.NoError(t, err)
	var read ChainConfig
	require.NoError(t, json.Unmarshal(data, &read), string(data))
	require.Equal(t, 0, (*big.Int)(config.InflationContractConfig.InflationCurveConvexity).Cmp((*big.Int)(read.InflationContractConfig.InflationCurveConvexity)))

	for text, want := range map[string]int64{`"-1900"`: -1900, `"-0x76c"`: -1900, `"1900"`: 1900, `"0x76c"`: 1900, `"0"`: 0, `""`: 0} {
		var value SignedHexOrDecimal256
		require.NoError(t, json.Unmarshal([]byte(text), &value), text)
		require.Equal(t, want, (*big.Int)(&value).Int64(), text)
	}
	var tooBig SignedHexOrDecimal256
	require.Error(t, json.Unmarshal([]byte(`"0x8000000000000000000000000000000000000000000000000000000000000000"`), &tooBig))
	require.Error(t, json.Unmarshal([]byte(`"-12x"`), &tooBig))
}

// SetDefaults fills every protocol contract which the genesis leaves out (Autonity 1.1.1: the omission accountability
// and the auctioneer are new), and what it fills is valid.
func TestSetDefaultsOfTheProtocolContracts(t *testing.T) {
	config := &ChainConfig{AutonityContractConfig: &AutonityContractGenesis{EpochPeriod: DefaultEpochPeriod}}
	config.SetDefaults()

	require.NotNil(t, config.AccountabilityConfig)
	require.NotNil(t, config.OracleContractConfig)
	require.NotNil(t, config.ASM.ACUContractConfig)
	require.NotNil(t, config.ASM.SupplyControlConfig)
	require.NotNil(t, config.ASM.StabilizationContractConfig)
	require.NotNil(t, config.ASM.AuctioneerContractConfig)
	require.NotNil(t, config.InflationContractConfig)
	require.NotNil(t, config.OmissionAccountabilityConfig)
	require.NotNil(t, config.ASM.AuctioneerContractConfig.LiquidationAuctionDuration)
	require.NoError(t, config.AccountabilityConfig.Validate())
}

// The provable fault accountability and the omission accountability depend on each other and on the epoch period: a
// genesis which breaks one of the rules makes the contract divide by zero or never find a fault.
func TestPrepareProtocolContracts(t *testing.T) {
	valid := func() *ChainConfig {
		config := &ChainConfig{AutonityContractConfig: &AutonityContractGenesis{EpochPeriod: 100, ClusteringThreshold: 64}}
		config.SetDefaults()
		config.AccountabilityConfig = &AccountabilityGenesis{}
		*config.AccountabilityConfig = *DefaultAccountabilityConfig
		config.OmissionAccountabilityConfig = &OmissionAccountabilityGenesis{}
		*config.OmissionAccountabilityConfig = *DefaultOmissionAccountabilityConfig
		return config
	}
	require.NoError(t, valid().PrepareProtocolContracts())

	for name, mutate := range map[string]func(*ChainConfig){
		"no clustering threshold": func(c *ChainConfig) { c.AutonityContractConfig.ClusteringThreshold = 0 },
		"no autonity config":      func(c *ChainConfig) { c.AutonityContractConfig = nil },
		"past performance weight above the threshold": func(c *ChainConfig) {
			c.OmissionAccountabilityConfig.PastPerformanceWeight = c.OmissionAccountabilityConfig.InactivityThreshold + 1
		},
		"no look back window": func(c *ChainConfig) { c.OmissionAccountabilityConfig.LookbackWindow = 0 },
		"delta below 2":       func(c *ChainConfig) { c.OmissionAccountabilityConfig.Delta = 1 },
		"epoch shorter than delta and look back": func(c *ChainConfig) {
			c.AutonityContractConfig.EpochPeriod = c.OmissionAccountabilityConfig.Delta + c.OmissionAccountabilityConfig.LookbackWindow - 1
		},
		"accountability range not above its delta":      func(c *ChainConfig) { c.AccountabilityConfig.Range = c.AccountabilityConfig.Delta },
		"accountability range not above omission delta": func(c *ChainConfig) { c.AccountabilityConfig.Range = c.OmissionAccountabilityConfig.Delta },
		"accountability range not a multiple of 4":      func(c *ChainConfig) { c.AccountabilityConfig.Range++ },
	} {
		config := valid()
		mutate(config)
		require.Error(t, config.PrepareProtocolContracts(), name)
	}
}

// A genesis of an earlier release has no omission accountability section and an epoch which can be shorter than the
// default look-back window: the look-back window is shortened, and the genesis stays valid.
func TestOmissionLookbackWindowFollowsAShortEpoch(t *testing.T) {
	for _, epoch := range []uint64{30, 44, 45, 50, 100} {
		config := &ChainConfig{AutonityContractConfig: &AutonityContractGenesis{EpochPeriod: epoch, ClusteringThreshold: 64}}
		config.SetDefaults()
		omission := config.OmissionAccountabilityConfig
		require.Greater(t, epoch, omission.Delta+omission.LookbackWindow-1, "epoch %d", epoch)
		require.NoError(t, config.PrepareProtocolContracts(), "epoch %d", epoch)
		if epoch >= DefaultOmissionAccountabilityConfig.Delta+DefaultOmissionAccountabilityConfig.LookbackWindow {
			require.Equal(t, DefaultOmissionAccountabilityConfig.LookbackWindow, omission.LookbackWindow, "the default is kept when the epoch allows it")
		}
	}
	// an epoch which cannot hold the delta is not repaired: the genesis stays invalid
	config := &ChainConfig{AutonityContractConfig: &AutonityContractGenesis{EpochPeriod: 4, ClusteringThreshold: 64}}
	config.SetDefaults()
	require.Error(t, config.PrepareProtocolContracts())
	// the default config is not changed by it
	require.Equal(t, uint64(40), DefaultOmissionAccountabilityConfig.LookbackWindow)
}

// The oracle contract refuses a vote period which does not fit twice in the epoch ("vote period is too big"): a genesis
// of an earlier release with a short epoch and no oracle section gets a vote period which fits.
func TestOracleVotePeriodFollowsAShortEpoch(t *testing.T) {
	for epoch, want := range map[uint64]uint64{30: 15, 59: 29, 60: 30, 61: 30, 1800: 30} {
		config := &ChainConfig{AutonityContractConfig: &AutonityContractGenesis{EpochPeriod: epoch}}
		config.SetDefaults()
		require.Equal(t, want, config.OracleContractConfig.VotePeriod, "epoch %d", epoch)
		require.LessOrEqual(t, config.OracleContractConfig.VotePeriod*2, epoch)
	}
	// an oracle section of the genesis is not touched, the contract judges it
	config := &ChainConfig{AutonityContractConfig: &AutonityContractGenesis{EpochPeriod: 30}, OracleContractConfig: &OracleContractGenesis{VotePeriod: 30}}
	config.SetDefaults()
	require.Equal(t, uint64(30), config.OracleContractConfig.VotePeriod)
	// and the default is not changed by the others
	require.Equal(t, OracleVotePeriod, DefaultGenesisOracleConfig.VotePeriod)
}

// Nodes of a test (and of a process which starts several) share the one genesis config and call SetDefaults at the same time. It
// wrote the ABI of the oracle, and then the bytecode, with another call in between reading "only one of them is set" and
// ending the process with log.Crit ("it is an error to set only of oracle contract abi or bytecode": TestBusTopology, one run of
// the live consensus tests of the round 18).
func TestSetDefaultsOfASharedConfigIsSafe(t *testing.T) {
	for round := 0; round < 200; round++ {
		config := &ChainConfig{AutonityContractConfig: &AutonityContractGenesis{EpochPeriod: DefaultEpochPeriod}}
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make(chan error, 16)
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if err := config.setDefaults(); err != nil {
					errs <- err
				}
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("round %d: %v", round, err)
		}
		require.NotNil(t, config.OracleContractConfig.ABI)
		require.NotNil(t, config.OracleContractConfig.Bytecode)
	}
}

// The same for the genesis of the Autonity contract: Prepare wrote the ABI and then the bytecode, and a second call between the two
// writes refused the genesis ("it is an error to set only of autonity contract abi or bytecode"). Without the lock this fails by
// itself, without the race detector (41,441 refusals in 3,000 rounds of 16 goroutines in the review).
func TestPrepareOfASharedAutonityGenesisIsSafe(t *testing.T) {
	for round := 0; round < 100; round++ {
		cfg := *TestAutonityContractConfig
		cfg.ABI = ""
		cfg.Bytecode = ""
		start := make(chan struct{})
		var wg sync.WaitGroup
		errs := make(chan error, 16)
		for i := 0; i < 16; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if err := cfg.Prepare(AutonityVersionTendermint); err != nil {
					errs <- err
				}
			}()
		}
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("round %d: %v", round, err)
		}
		require.NotEmpty(t, cfg.ABI)
		require.NotEmpty(t, cfg.Bytecode)
	}
}
