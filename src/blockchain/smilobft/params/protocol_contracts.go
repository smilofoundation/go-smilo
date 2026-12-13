package params

import (
	"errors"
	"math/big"

	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/params/generated"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/common/math"
	"github.com/ethereum/go-ethereum/crypto"
)

var (
	// Global default protocol parameters
	GovernanceOperator = common.HexToAddress("0x1336000000000000000000000000000000000000")

	DefaultGenesisGasLimit          = uint64(20_000_000)
	DefaultBaseFeeChangeDenominator = uint64(8)
	DefaultElasticityMultiplier     = uint64(2)
	DefaultGasLimitBoundDivisor     = uint64(1024)
	DefaultClusteringThreshold      = uint64(64)

	NtnPrecision       = big.NewInt(1_000_000_000_000_000_000)
	ATNPrecision       = big.NewInt(1_000_000_000_000_000_000)
	DefaultEpochPeriod = uint64(30 * 60) // 30 mins

	DecimalPrecision = int64(18)
	SecondsInYear    = int64(365 * 24 * 60 * 60)
	SecondsInDay     = int64(24 * 60 * 60)
	DecimalFactor    = new(big.Int).Exp(big.NewInt(10), big.NewInt(DecimalPrecision), nil)

	//Oracle Contract defaults
	OracleVotePeriod           = uint64(30)
	OracleInitialSymbols       = []string{"AUD-USD", "CAD-USD", "EUR-USD", "GBP-USD", "JPY-USD", "SEK-USD", "ATN-USD", "NTN-USD", "NTN-ATN"}
	DefaultGenesisOracleConfig = &OracleContractGenesis{
		Bytecode:                  generated.OracleBytecode,
		ABI:                       &generated.OracleAbi,
		Symbols:                   OracleInitialSymbols,
		VotePeriod:                OracleVotePeriod,
		OutlierDetectionThreshold: 10,  // 10%
		OutlierSlashingThreshold:  225, // 15%
		BaseSlashingRate:          10,
		NonRevealThreshold:        3,
		RevealResetInterval:       10,
		SlashingRateCap:           1000, // 10%
	}

	DefaultNTNGenesisAllocation = new(big.Int).Mul(big.NewInt(60_000_000), DecimalFactor) // 60 mil NTN
	// TODO: update `DefautlGenesisBonding`
	DefaultGenesisBonding = new(big.Int).Mul(big.NewInt(0), DecimalFactor)

	// DefaultAcuContractGenesis contains the default values for the ASM ACU contract
	DefaultAcuContractGenesis = &AcuContractGenesis{
		Symbols:    []string{"AUD-USD", "CAD-USD", "EUR-USD", "GBP-USD", "JPY-USD", "SEK-USD", "USD-USD"},
		Quantities: []uint64{1_744_583, 1_598_986, 1_058_522, 886_091, 175_605_573, 12_318_802, 1_148_285},
		Scale:      uint64(7),
	}

	// DefaultStabilizationGenesis contains the default values for the ASM Stabilization contract
	DefaultStabilizationGenesis = &StabilizationContractGenesis{
		BorrowInterestRate:        (*math.HexOrDecimal256)(math.MustParseBig256("50000000000000000")),
		AnnouncementWindow:        (*math.HexOrDecimal256)(math.MustParseBig256("3600")), // 1 hour
		LiquidationRatio:          (*math.HexOrDecimal256)(math.MustParseBig256("1800000000000000000")),
		MinCollateralizationRatio: (*math.HexOrDecimal256)(math.MustParseBig256("2000000000000000000")),
		MinDebtRequirement:        (*math.HexOrDecimal256)(math.MustParseBig256("1000000")),
		TargetPrice:               (*math.HexOrDecimal256)(math.MustParseBig256("1618034000000000000")),
		DefaultNTNATNPrice:        (*math.HexOrDecimal256)(math.MustParseBig256("1000000000000000000")),
		DefaultNTNUSDPrice:        (*math.HexOrDecimal256)(math.MustParseBig256("1600000000000000000")),
		DefaultACUUSDPrice:        (*math.HexOrDecimal256)(math.MustParseBig256("0")),
	}

	// ToDo: Add the real default values for the Auctioneer contract
	DefaultAuctioneerGenesis = &AuctioneerContractGenesis{
		LiquidationAuctionDuration: big.NewInt(60),                                        // 60 blocks
		InterestAuctionDuration:    big.NewInt(60),                                        // 60 blocks
		InterestAuctionDiscount:    new(big.Int).Exp(big.NewInt(10), big.NewInt(17), nil), // 0.1
		InterestAuctionThreshold:   new(big.Int).Exp(big.NewInt(10), big.NewInt(18), nil), // 1 ATN
	}

	DefaultSupplyControlGenesis = &SupplyControlGenesis{
		InitialAllocation: (*math.HexOrDecimal256)(new(big.Int).Sub(new(big.Int).Exp(big.NewInt(2), big.NewInt(256), nil), common.Big1)),
	}

	DefaultInflationControllerGenesis = &InflationControllerGenesis{
		InflationRateInitial:      (*math.HexOrDecimal256)(new(big.Int).Div(new(big.Int).Mul(big.NewInt(75), DecimalFactor), big.NewInt(1000*SecondsInYear))),        // 7.5% AR
		InflationRateTransition:   (*math.HexOrDecimal256)(new(big.Int).Div(new(big.Int).Mul(big.NewInt(55), DecimalFactor), big.NewInt(1000*SecondsInYear))),        // 5.5% AR
		InflationReserveDecayRate: (*math.HexOrDecimal256)(new(big.Int).Div(new(big.Int).Mul(big.NewInt(17_317), DecimalFactor), big.NewInt(100_000*SecondsInYear))), // 17.3168186793% AR
		InflationTransitionPeriod: (*math.HexOrDecimal256)(new(big.Int).Mul(big.NewInt(4*SecondsInYear+SecondsInDay), DecimalFactor)),                                // (4+1/365) years
		InflationCurveConvexity:   (*SignedHexOrDecimal256)(new(big.Int).Div(new(big.Int).Mul(big.NewInt(-1_779), DecimalFactor), big.NewInt(1_000))),                // -1.7794797758
	}

	// all percentage parameters needs to be scaled according to SLASHING_RATE_PRECISION
	DefaultAccountabilityConfig = &AccountabilityGenesis{
		InnocenceProofSubmissionWindow: 120, // 120 blocks
		Delta:                          10,  // 10 blocks
		Range:                          128, // 256 blocks
		BaseSlashingRateLow:            50,  // 0.5%
		BaseSlashingRateMid:            100, // 1%
		BaseSlashingRateHigh:           200, // 2%
		CollusionFactor:                25,  // 0.25%
		HistoryFactor:                  150, // 1.5%
		JailFactor:                     48,  // 48 epochs, i.e. 1 day with 30 mins epoch
	}

	// TestMinBaseFee is the minimum base fee of the tests.
	TestMinBaseFee = uint64(1000000000)

	// TestOracleConfig is the oracle genesis of the tests (the values of Autonity's tests).
	TestOracleConfig = &OracleContractGenesis{
		Symbols:                   OracleInitialSymbols,
		VotePeriod:                10,
		OutlierDetectionThreshold: 15,
		OutlierSlashingThreshold:  20,
		BaseSlashingRate:          10,
		NonRevealThreshold:        DefaultGenesisOracleConfig.NonRevealThreshold,
		RevealResetInterval:       DefaultGenesisOracleConfig.RevealResetInterval,
		SlashingRateCap:           1000,
	}

	// TestAccountabilityConfig is the accountability genesis of the tests (the values of Autonity's tests): all
	// percentage parameters are scaled according to SLASHING_RATE_PRECISION.
	TestAccountabilityConfig = &AccountabilityGenesis{
		InnocenceProofSubmissionWindow: 30,  // 30 blocks, to shorten the tests
		Delta:                          10,  // 10 blocks
		Range:                          256, // 256 blocks
		BaseSlashingRateLow:            400, // 4%
		BaseSlashingRateMid:            600, // 6%
		BaseSlashingRateHigh:           800, // 8%
		CollusionFactor:                200, // 2%
		HistoryFactor:                  500, // 5%
		JailFactor:                     48,  // 48 epochs, i.e. 1 day with 30 mins epoch
	}

	/*
	* 1. InactivityThreshold and PastPerformanceWeight need to be scaled based on the OmissionAccountability.sol SCALE_FACTOR
	* 2. InitialSlashingRate needs to be scaled based on the Slasher.sol SLASHING_RATE_PRECISION
	* 3. the following equation needs to be respected: pastPerformanceWeight <= InactivityThreshold
	*    this ensures that a validator with 100% inactivity in epoch x and 0% inactivity in epoch x+n,
	*    will not be considered inactive again at epoch x+n
	* 4. lookbackWindow needs to be >= 1
	* 5. delta needs to be >= 2
	 */
	DefaultOmissionAccountabilityConfig = &OmissionAccountabilityGenesis{
		InactivityThreshold:    1000,   // 15%
		LookbackWindow:         40,     // 60 blocks
		PastPerformanceWeight:  1000,   // 10%
		InitialJailingPeriod:   10_000, // 10000 blocks
		InitialProbationPeriod: 24,     // 8 epochs
		InitialSlashingRate:    25,     // 0.05%
		Delta:                  5,      // 5 blocks
	}
	// same as the previous one, but with InactivityThreshold raised to 50%.
	// This is a very conservative threshold, and should be used for the first testnet we will run with omission enabled.
	// the idea is to avoid mass jailings at network startup. We can then lower down the threshold to 10% gradually at network runtime.
	ConservativeOmissionAccountabilityConfig = &OmissionAccountabilityGenesis{
		InactivityThreshold:    5000,   // 50%
		LookbackWindow:         40,     // 40 blocks
		PastPerformanceWeight:  1000,   // 10%
		InitialJailingPeriod:   10_000, // 10000 blocks
		InitialProbationPeriod: 24,     // 24 epochs
		InitialSlashingRate:    25,     // 0.25%
		Delta:                  5,      // 5 blocks
	}

	DeployerAddress                       = common.Address{}
	AutonityContractAddress               = crypto.CreateAddress(DeployerAddress, 0)
	// ZBFTStakingAddress is the reserved account which holds the stake of a ZBFT chain (consensus/zbft/staking). It is not a
	// precompile of the table: the EVM handles a call to it (core/vm/zbft_staking.go).
	ZBFTStakingAddress = common.HexToAddress("0x0000000000000000000000000000000000005a42")
	AccountabilityContractAddress         = crypto.CreateAddress(DeployerAddress, 1)
	OracleContractAddress                 = crypto.CreateAddress(DeployerAddress, 2)
	ACUContractAddress                    = crypto.CreateAddress(DeployerAddress, 3)
	SupplyControlContractAddress          = crypto.CreateAddress(DeployerAddress, 4)
	StabilizationContractAddress          = crypto.CreateAddress(DeployerAddress, 5)
	UpgradeManagerContractAddress         = crypto.CreateAddress(DeployerAddress, 6)
	InflationControllerContractAddress    = crypto.CreateAddress(DeployerAddress, 7)
	OmissionAccountabilityContractAddress = crypto.CreateAddress(DeployerAddress, 8)
	AuctioneerContractAddress             = crypto.CreateAddress(DeployerAddress, 9)

	ProtocolContracts = []common.Address{
		AutonityContractAddress,
		AccountabilityContractAddress,
		OracleContractAddress,
		ACUContractAddress,
		SupplyControlContractAddress,
		StabilizationContractAddress,
		UpgradeManagerContractAddress,
		InflationControllerContractAddress,
		OmissionAccountabilityContractAddress,
		AuctioneerContractAddress,
	}
)

// OracleContractGenesis Autonity contract config. It is used for deployment.
type OracleContractGenesis struct {
	Bytecode                  hexutil.Bytes `json:"bytecode,omitempty" toml:",omitempty"`
	ABI                       *abi.ABI      `json:"abi,omitempty" toml:",omitempty"`
	Symbols                   []string      `json:"symbols"`
	VotePeriod                uint64        `json:"votePeriod"`
	OutlierDetectionThreshold uint64        `json:"outlierDetectionThreshold"`
	OutlierSlashingThreshold  uint64        `json:"outlierSlashingThreshold"`
	BaseSlashingRate          uint64        `json:"baseSlashingRate"`
	NonRevealThreshold        uint64        `json:"nonRevealThreshold"`
	RevealResetInterval       uint64        `json:"revealResetInterval"`
	SlashingRateCap           uint64        `json:"slashingRateCap"`
}

// SetDefaults prepares the AutonityContractGenesis by filling in missing fields.
// It returns an error if the configuration is invalid.
func (g *OracleContractGenesis) SetDefaults() error {
	if g.Bytecode == nil && g.ABI != nil || g.Bytecode != nil && g.ABI == nil {
		return errors.New("it is an error to set only of oracle contract abi or bytecode")
	}
	if g.Bytecode == nil && g.ABI == nil {
		g.ABI = &generated.OracleAbi
		g.Bytecode = generated.OracleBytecode
	}
	if len(g.Symbols) == 0 {
		g.Symbols = OracleInitialSymbols
	}
	if g.VotePeriod == 0 {
		g.VotePeriod = OracleVotePeriod
	}
	if g.OutlierSlashingThreshold == 0 {
		g.OutlierSlashingThreshold = DefaultGenesisOracleConfig.OutlierSlashingThreshold
	}
	if g.BaseSlashingRate == 0 {
		g.BaseSlashingRate = DefaultGenesisOracleConfig.BaseSlashingRate
	}
	if g.OutlierDetectionThreshold == 0 {
		g.OutlierDetectionThreshold = DefaultGenesisOracleConfig.OutlierDetectionThreshold
	}
	// at genesis, we allow some tolerance for missed reveal
	if g.NonRevealThreshold == 0 {
		g.NonRevealThreshold = DefaultGenesisOracleConfig.NonRevealThreshold
	}
	if g.RevealResetInterval == 0 {
		g.RevealResetInterval = DefaultGenesisOracleConfig.RevealResetInterval
	}
	if g.SlashingRateCap == 0 {
		g.SlashingRateCap = DefaultGenesisOracleConfig.SlashingRateCap
	}
	return nil
}

type AcuContractGenesis struct {
	Symbols    []string
	Quantities []uint64
	Scale      uint64
}

func (acu *AcuContractGenesis) SetDefaults() {
	if acu.Symbols == nil {
		acu.Symbols = DefaultAcuContractGenesis.Symbols
	}
	if acu.Quantities == nil {
		acu.Quantities = DefaultAcuContractGenesis.Quantities
	}
}

type StabilizationContractGenesis struct {
	BorrowInterestRate        *math.HexOrDecimal256
	AnnouncementWindow        *math.HexOrDecimal256
	LiquidationRatio          *math.HexOrDecimal256
	MinCollateralizationRatio *math.HexOrDecimal256
	MinDebtRequirement        *math.HexOrDecimal256
	TargetPrice               *math.HexOrDecimal256
	DefaultNTNATNPrice        *math.HexOrDecimal256
	DefaultNTNUSDPrice        *math.HexOrDecimal256
	DefaultACUUSDPrice        *math.HexOrDecimal256
}

func (s *StabilizationContractGenesis) SetDefaults() {
	if s.BorrowInterestRate == nil {
		s.BorrowInterestRate = DefaultStabilizationGenesis.BorrowInterestRate
	}
	if s.AnnouncementWindow == nil {
		s.AnnouncementWindow = DefaultStabilizationGenesis.AnnouncementWindow
	}
	if s.LiquidationRatio == nil {
		s.LiquidationRatio = DefaultStabilizationGenesis.LiquidationRatio
	}
	if s.MinCollateralizationRatio == nil {
		s.MinCollateralizationRatio = DefaultStabilizationGenesis.MinCollateralizationRatio
	}
	if s.MinDebtRequirement == nil {
		s.MinDebtRequirement = DefaultStabilizationGenesis.MinDebtRequirement
	}
	if s.TargetPrice == nil {
		s.TargetPrice = DefaultStabilizationGenesis.TargetPrice
	}
	if s.DefaultNTNATNPrice == nil {
		s.DefaultNTNATNPrice = DefaultStabilizationGenesis.DefaultNTNATNPrice
	}
	if s.DefaultNTNUSDPrice == nil {
		s.DefaultNTNUSDPrice = DefaultStabilizationGenesis.DefaultNTNUSDPrice
	}
	if s.DefaultACUUSDPrice == nil {
		s.DefaultACUUSDPrice = DefaultStabilizationGenesis.DefaultACUUSDPrice
	}
}

type AuctioneerContractGenesis struct {
	LiquidationAuctionDuration *big.Int
	InterestAuctionDuration    *big.Int
	InterestAuctionDiscount    *big.Int // value between [0,1) with SCALE_FACTOR precision
	InterestAuctionThreshold   *big.Int // in ATN
}

func (a *AuctioneerContractGenesis) SetDefaults() {
	if a.LiquidationAuctionDuration == nil {
		a.LiquidationAuctionDuration = DefaultAuctioneerGenesis.LiquidationAuctionDuration
	}
	if a.InterestAuctionDuration == nil {
		a.InterestAuctionDuration = DefaultAuctioneerGenesis.InterestAuctionDuration
	}
	if a.InterestAuctionDiscount == nil {
		a.InterestAuctionDiscount = DefaultAuctioneerGenesis.InterestAuctionDiscount
	}
	if a.InterestAuctionThreshold == nil {
		a.InterestAuctionThreshold = DefaultAuctioneerGenesis.InterestAuctionThreshold
	}
}

type SupplyControlGenesis struct {
	InitialAllocation *math.HexOrDecimal256
}

func (s *SupplyControlGenesis) SetDefaults() {
	if s.InitialAllocation == nil {
		s.InitialAllocation = DefaultSupplyControlGenesis.InitialAllocation
	}
}

type InflationControllerGenesis struct {
	// Those parameters need to be compatible with the solidity SD59x18 format
	InflationRateInitial      *math.HexOrDecimal256  `json:"inflationRateInitial"`
	InflationRateTransition   *math.HexOrDecimal256  `json:"inflationRateTransition"`
	InflationReserveDecayRate *math.HexOrDecimal256  `json:"inflationReserveDecayRate"`
	InflationTransitionPeriod *math.HexOrDecimal256  `json:"inflationTransitionPeriod"`
	InflationCurveConvexity   *SignedHexOrDecimal256 `json:"inflationCurveConvexity"`
}

func (s *InflationControllerGenesis) SetDefaults() {
	if s.InflationRateInitial == nil {
		s.InflationRateInitial = DefaultInflationControllerGenesis.InflationRateInitial
	}
	if s.InflationRateTransition == nil {
		s.InflationRateTransition = DefaultInflationControllerGenesis.InflationRateTransition
	}
	if s.InflationReserveDecayRate == nil {
		s.InflationReserveDecayRate = DefaultInflationControllerGenesis.InflationReserveDecayRate
	}
	if s.InflationTransitionPeriod == nil {
		s.InflationTransitionPeriod = DefaultInflationControllerGenesis.InflationTransitionPeriod
	}
	if s.InflationCurveConvexity == nil {
		s.InflationCurveConvexity = DefaultInflationControllerGenesis.InflationCurveConvexity
	}
}

type Schedule struct {
	Start         *big.Int       `json:"startTime"`
	TotalDuration *big.Int       `json:"totalDuration"`
	Amount        *big.Int       `json:"amount"`
	VaultAddress  common.Address `json:"vaultAddress"`
}

func (s *Schedule) Validate() error {
	if s.Start == nil {
		return errors.New("start time must be specified")
	}
	if s.TotalDuration == nil {
		return errors.New("total duration must be specified")
	}
	if s.Amount == nil {
		return errors.New("amount must be specified")
	}
	if s.VaultAddress == (common.Address{}) {
		return errors.New("vault address must be specified")
	}
	return nil
}

type AccountabilityGenesis struct {
	InnocenceProofSubmissionWindow uint64 `json:"innocenceProofSubmissionWindow"`
	Delta                          uint64 `json:"delta"`
	Range                          uint64 `json:"range"`

	// Slashing parameters
	BaseSlashingRateLow  uint64 `json:"baseSlashingRateLow"`
	BaseSlashingRateMid  uint64 `json:"baseSlashingRateMid"`
	BaseSlashingRateHigh uint64 `json:"baseSlashingRateHigh"`

	// Factors
	CollusionFactor uint64 `json:"collusionFactor"`
	HistoryFactor   uint64 `json:"historyFactor"`
	JailFactor      uint64 `json:"jailFactor"`
}

// Validate refuses the accountability genesis which would never accept a proof of innocence.
func (a *AccountabilityGenesis) Validate() error {
	if a.InnocenceProofSubmissionWindow == 0 {
		return errors.New("accountability: the innocence proof submission window must not be 0")
	}
	return nil
}

// OmissionAccountabilityGenesis defines the omission fault detection parameters
type OmissionAccountabilityGenesis struct {
	InactivityThreshold    uint64 `json:"inactivityThreshold"`
	LookbackWindow         uint64 `json:"LookbackWindow"`
	PastPerformanceWeight  uint64 `json:"pastPerformanceWeight"` // k belong to [0, 1), after scaling in the contract
	InitialJailingPeriod   uint64 `json:"initialJailingPeriod"`
	InitialProbationPeriod uint64 `json:"initialProbationPeriod"`
	InitialSlashingRate    uint64 `json:"initialSlashingRate"`
	Delta                  uint64 `json:"delta"`
}
