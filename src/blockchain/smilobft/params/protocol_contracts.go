package params

import (
	"errors"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/common/math"
	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/params/generated"
	"math/big"
)

var (
	//Global default protocol parameters
	GovernanceOperator = common.HexToAddress("0x1336000000000000000000000000000000000000")

	//Oracle Contract defaults
	OracleVotePeriod           = uint64(30)
	OracleInitialSymbols       = []string{"NTN/USD", "NTN/AUD", "NTN/CAD", "NTN/EUR", "NTN/GBP", "NTN/JPY", "NTN/SEK"}
	DefaultGenesisOracleConfig = &OracleContractGenesis{
		Bytecode:   generated.OracleBytecode,
		ABI:        &generated.OracleAbi,
		Symbols:    OracleInitialSymbols,
		VotePeriod: OracleVotePeriod,
	}

	// DefaultAcuContractGenesis contains the default values for the ASM ACU contract
	DefaultAcuContractGenesis = &AcuContractGenesis{
		Symbols:    []string{"AUD/USD", "CAD/USD", "EUR/USD", "GBP/USD", "JPY/USD", "USD/USD", "SEK/USD"},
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
		InitialAllocation: (*math.HexOrDecimal256)(new(big.Int).Exp(big.NewInt(2), big.NewInt(255), nil)),
	}
)

// DefaultAccountabilityGenesis is the genesis of the accountability contract of a chain which does not have one:
// the values of the tests of Autonity 0.12.0 (a fault is slashed by 5% to 10% of the stake, 60 blocks of jail).
var DefaultAccountabilityGenesis = &AccountabilityGenesis{
	InnocenceProofSubmissionWindow:  30,
	LatestAccountabilityEventsRange: 256,
	BaseSlashingRateLow:             500,  // 5%
	BaseSlashingRateMid:             1000, // 10%
	CollusionFactor:                 550,  // 5.5%
	HistoryFactor:                   750,  // 7.5%
	JailFactor:                      60,   // two epochs
	SlashingRatePrecision:           10000,
}

// TestAccountabilityConfig is the accountability genesis of the tests.
var TestAccountabilityConfig = *DefaultAccountabilityGenesis

// Validate refuses the accountability genesis which would make the contract divide by zero or never
// accept a proof of innocence.
func (a *AccountabilityGenesis) Validate() error {
	if a.SlashingRatePrecision == 0 {
		return errors.New("accountability: the slashing rate precision must not be 0")
	}
	if a.InnocenceProofSubmissionWindow == 0 {
		return errors.New("accountability: the innocence proof submission window must not be 0")
	}
	if a.LatestAccountabilityEventsRange == 0 {
		return errors.New("accountability: the range of the latest events must not be 0")
	}
	return nil
}

type AccountabilityGenesis struct {
	InnocenceProofSubmissionWindow  uint64 `json:"innocenceProofSubmissionWindow"`
	LatestAccountabilityEventsRange uint64 `json:"latestAccountabilityEventsRange"`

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
