package params

import (
	"math/big"

	"errors"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/common/math"
	"github.com/ethereum/go-ethereum/crypto"
	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/params/generated"
)

var (
	//Global default protocol parameters
	GovernanceOperator = common.HexToAddress("0x1336000000000000000000000000000000000000")

	DecimalPrecision = int64(18)
	SecondsInYear    = int64(365 * 24 * 60 * 60)
	SecondsInDay     = int64(24 * 60 * 60)
	DecimalFactor    = new(big.Int).Exp(big.NewInt(10), big.NewInt(DecimalPrecision), nil)
	NTNDecimalFactor = new(big.Int).SetUint64(Ether)

	//Oracle Contract defaults
	OracleVotePeriod           = uint64(30)
	OracleInitialSymbols       = []string{"AUD-USD", "CAD-USD", "EUR-USD", "GBP-USD", "JPY-USD", "SEK-USD", "ATN-USDC", "NTN-USDC", "NTN-ATN"}
	DefaultGenesisOracleConfig = &OracleContractGenesis{
		Bytecode:   generated.OracleBytecode,
		ABI:        &generated.OracleAbi,
		Symbols:    OracleInitialSymbols,
		VotePeriod: OracleVotePeriod,
	}

	// DefaultAcuContractGenesis contains the default values for the ASM ACU contract
	DefaultAcuContractGenesis = &AcuContractGenesis{
		Symbols:    []string{"AUD-USD", "CAD-USD", "EUR-USD", "GBP-USD", "JPY-USD", "USD-USD", "SEK-USD"},
		Quantities: []uint64{21_300, 18_700, 14_300, 10_400, 1_760_000, 18_000, 141_000},
		Scale:      uint64(5),
	}

	// DefaultStabilizationGenesis contains the default values for the ASM Stabilization contract
	DefaultStabilizationGenesis = &StabilizationContractGenesis{
		BorrowInterestRate:        (*math.HexOrDecimal256)(math.MustParseBig256("50000000000000000")),
		LiquidationRatio:          (*math.HexOrDecimal256)(math.MustParseBig256("1800000000000000000")),
		MinCollateralizationRatio: (*math.HexOrDecimal256)(math.MustParseBig256("2000000000000000000")),
		MinDebtRequirement:        (*math.HexOrDecimal256)(math.MustParseBig256("1000000")),
		TargetPrice:               (*math.HexOrDecimal256)(math.MustParseBig256("1000000000000000000")),
	}

	DefaultSupplyControlGenesis = &SupplyControlGenesis{
		InitialAllocation: (*math.HexOrDecimal256)(new(big.Int).Sub(new(big.Int).Exp(big.NewInt(2), big.NewInt(256), nil), common.Big1)),
	}

	DefaultInflationControllerGenesis = &InflationControllerGenesis{
		InflationRateInitial:      (*math.HexOrDecimal256)(new(big.Int).Div(new(big.Int).Mul(big.NewInt(75), DecimalFactor), big.NewInt(1000*SecondsInYear))),        // 7.5% AR
		InflationRateTransition:   (*math.HexOrDecimal256)(new(big.Int).Div(new(big.Int).Mul(big.NewInt(55), DecimalFactor), big.NewInt(1000*SecondsInYear))),        // 5.5% AR
		InflationReserveDecayRate: (*math.HexOrDecimal256)(new(big.Int).Div(new(big.Int).Mul(big.NewInt(17_328), DecimalFactor), big.NewInt(100_000*SecondsInYear))), // 17.328% AR
		InflationTransitionPeriod: (*math.HexOrDecimal256)(new(big.Int).Mul(big.NewInt(4*SecondsInYear), DecimalFactor)),
		InflationCurveConvexity:   (*SignedHexOrDecimal256)(new(big.Int).Div(new(big.Int).Mul(big.NewInt(-1_900), DecimalFactor), big.NewInt(1_000))), // -1.429
	}

	DefaultAccountabilityConfig = &AccountabilityGenesis{
		InnocenceProofSubmissionWindow: 100,
		BaseSlashingRateLow:            1000, // 10%
		BaseSlashingRateMid:            2000, // 20%
		CollusionFactor:                500,  // 5%
		HistoryFactor:                  750,  // 7.5%
		JailFactor:                     48,   // 1 day with 30 mins epoch
		SlashingRatePrecision:          10_000,
	}

	// the protocol contracts are deployed at genesis by the zero address, one after the other
	DefaultNonStakableVestingGenesis = &NonStakableVestingGenesis{
		TotalNominal:       new(big.Int).Mul(big.NewInt(10_000_000), DecimalFactor), // 10 million NTN
		MaxAllowedDuration: big.NewInt(3 * SecondsInYear),                           // 3 years
	}

	DefaultStakableVestingGenesis = &StakableVestingGenesis{
		TotalNominal: new(big.Int).Mul(big.NewInt(26_500_000), DecimalFactor), // 26.5 million NTN
	}

	DeployerAddress                    = common.Address{}
	AutonityContractAddress            = crypto.CreateAddress(DeployerAddress, 0)
	AccountabilityContractAddress      = crypto.CreateAddress(DeployerAddress, 1)
	OracleContractAddress              = crypto.CreateAddress(DeployerAddress, 2)
	ACUContractAddress                 = crypto.CreateAddress(DeployerAddress, 3)
	SupplyControlContractAddress       = crypto.CreateAddress(DeployerAddress, 4)
	StabilizationContractAddress       = crypto.CreateAddress(DeployerAddress, 5)
	UpgradeManagerContractAddress      = crypto.CreateAddress(DeployerAddress, 6)
	InflationControllerContractAddress = crypto.CreateAddress(DeployerAddress, 7)
	StakableVestingContractAddress     = crypto.CreateAddress(DeployerAddress, 8)
	NonStakableVestingContractAddress  = crypto.CreateAddress(DeployerAddress, 9)
)

// TestAccountabilityConfig is the accountability genesis of the tests (the values of Autonity's tests).
var TestAccountabilityConfig = AccountabilityGenesis{
	InnocenceProofSubmissionWindow: 30,
	BaseSlashingRateLow:            500,  // 5%
	BaseSlashingRateMid:            1000, // 10%
	CollusionFactor:                550,  // 5.5%
	HistoryFactor:                  750,  // 7.5%
	JailFactor:                     60,   // two epochs
	SlashingRatePrecision:          10000,
}

// Validate refuses the accountability genesis which would make the contract divide by zero or never
// accept a proof of innocence.
func (a *AccountabilityGenesis) Validate() error {
	if a.SlashingRatePrecision == 0 {
		return errors.New("accountability: the slashing rate precision must not be 0")
	}
	if a.InnocenceProofSubmissionWindow == 0 {
		return errors.New("accountability: the innocence proof submission window must not be 0")
	}
	return nil
}

type AccountabilityGenesis struct {
	InnocenceProofSubmissionWindow uint64 `json:"innocenceProofSubmissionWindow"`
	// Slashing parameters
	BaseSlashingRateLow   uint64 `json:"baseSlashingRateLow"`
	BaseSlashingRateMid   uint64 `json:"baseSlashingRateMid"`
	CollusionFactor       uint64 `json:"collusionFactor"`
	HistoryFactor         uint64 `json:"historyFactor"`
	JailFactor            uint64 `json:"jailFactor"`
	SlashingRatePrecision uint64 `json:"slashingRatePrecision"`
}

// OracleContractGenesis Autonity contract config. It'is used for deployment.
type OracleContractGenesis struct {
	Bytecode   hexutil.Bytes `json:"bytecode,omitempty" toml:",omitempty"`
	ABI        *abi.ABI      `json:"abi,omitempty" toml:",omitempty"`
	Symbols    []string      `json:"symbols"`
	VotePeriod uint64        `json:"votePeriod"`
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
	LiquidationRatio          *math.HexOrDecimal256
	MinCollateralizationRatio *math.HexOrDecimal256
	MinDebtRequirement        *math.HexOrDecimal256
	TargetPrice               *math.HexOrDecimal256
}

func (s *StabilizationContractGenesis) SetDefaults() {
	if s.BorrowInterestRate == nil {
		s.BorrowInterestRate = DefaultStabilizationGenesis.BorrowInterestRate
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

type NonStakableVestingGenesis struct {
	TotalNominal         *big.Int                 `json:"totalNominal"`
	MaxAllowedDuration   *big.Int                 `json:"maxAllowedDuration"`
	NonStakableSchedules []NonStakableSchedule    `json:"nonStakableSchedules"`
	NonStakableContracts []NonStakableVestingData `json:"nonStakableVestingContracts"`
}

type NonStakableSchedule struct {
	Start         *big.Int `json:"startTime"`
	CliffDuration *big.Int `json:"cliffDuration"`
	TotalDuration *big.Int `json:"totalDuration"`
	Amount        *big.Int `json:"amount"`
}

type NonStakableVestingData struct {
	Beneficiary common.Address `json:"beneficiary"`
	Amount      *big.Int       `json:"amount"`
	ScheduleID  *big.Int       `json:"scheduleID"`
}

func (s *NonStakableVestingGenesis) SetDefaults() {
	if s.TotalNominal == nil {
		s.TotalNominal = DefaultNonStakableVestingGenesis.TotalNominal
	}
	if s.MaxAllowedDuration == nil {
		s.MaxAllowedDuration = DefaultNonStakableVestingGenesis.MaxAllowedDuration
	}
}

type StakableVestingGenesis struct {
	TotalNominal      *big.Int              `json:"totalNominal"`
	StakableContracts []StakableVestingData `json:"stakableVestingContracts"`
}

type StakableVestingData struct {
	Beneficiary   common.Address `json:"beneficiary"`
	Amount        *big.Int       `json:"amount"`
	Start         *big.Int       `json:"startTime"`
	CliffDuration *big.Int       `json:"cliffDuration"`
	TotalDuration *big.Int       `json:"totalDuration"`
}

func (s *StakableVestingGenesis) SetDefaults() {
	if s.TotalNominal == nil {
		s.TotalNominal = DefaultStakableVestingGenesis.TotalNominal
	}
}
