package params

import (
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ethereum/go-ethereum/common/math"
	"go-smilo/src/blockchain/smilobft/cmn/acdefault"
	"math/big"
	"net"
	"reflect"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

const (
	//participant: Authorized to operate a full node, is able to join the network, is not authorized to own stake.
	UserParticipant = "participant"
	//member: Authorized to operate a full node, is able to join the network, authorized to own stake.
	UserStakeHolder = "stakeholder"
	//validator: Authorized to operate a full node, is able to join the network, authorized to own stake, participate in consensus.
	UserValidator = "validator"
)

var userTypeID = map[UserType]int{
	UserParticipant: 0,
	UserStakeHolder: 1,
	UserValidator:   2,
}

type UserType string

func (ut UserType) IsValid() bool {
	if ut == UserStakeHolder || ut == UserValidator || ut == UserParticipant {
		return true
	}
	return false
}

func (ut UserType) GetID() int {
	return userTypeID[ut]
}

// Autonity contract config. It'is used for deployment.
//
// go-smilo has two generations of the contract. The legacy one (the other BFT engines, see
// contracts/autonity) takes Users and MinGasPrice. The delegated proof of stake contract of
// Autonity 0.10.1 (Tendermint) takes the fields from MinBaseFee on and Validators.
type AutonityContractGenesis struct {
	// Address of the validator who deploys contract stored in bytecode
	Deployer common.Address `json:"deployer" toml:",omitempty"`
	// Bytecode of validators contract
	// would like this type to be []byte but the unmarshalling is not working
	Bytecode string `json:"bytecode,omitempty" toml:",omitempty"`
	// Json ABI of the contract
	ABI         string         `json:"abi,omitempty" toml:",omitempty"`
	MinGasPrice uint64         `json:"minGasPrice" toml:",omitempty"`
	Operator    common.Address `json:"operator" toml:",omitempty"`
	Users       []User         `json:"users" toml:",omitempty"`

	// The delegated proof of stake contract (Tendermint). MinBaseFee is the lowest gas price of a
	// block of a go-smilo chain, which has no base fee (London is off).
	MinBaseFee       uint64         `json:"minBaseFee,omitempty" toml:",omitempty"`
	EpochPeriod      uint64         `json:"epochPeriod,omitempty" toml:",omitempty"`
	UnbondingPeriod  uint64         `json:"unbondingPeriod,omitempty" toml:",omitempty"`
	BlockPeriod      uint64         `json:"blockPeriod,omitempty" toml:",omitempty"`
	MaxCommitteeSize uint64         `json:"maxCommitteeSize,omitempty" toml:",omitempty"`
	Treasury         common.Address `json:"treasury,omitempty" toml:",omitempty"`
	TreasuryFee      uint64         `json:"treasuryFee,omitempty" toml:",omitempty"`
	DelegationRate   uint64         `json:"delegationRate,omitempty" toml:",omitempty"`
	// InitialInflationReserve is the NTN the inflation controller can mint over time (Autonity 0.14.0).
	InitialInflationReserve *math.HexOrDecimal256 `json:"initialInflationReserve,omitempty" toml:",omitempty"`
	Validators              []*Validator          `json:"validators,omitempty" toml:",omitempty"`

	// Autonity 1.1.1. The parameters of the epoch (the eip1559 ones and the gas limit are kept in the epoch of the
	// header), of the rewards and of the vesting schedules, which the Autonity contract has now.
	MaxScheduleDuration      uint64                `json:"maxScheduleDuration,omitempty" toml:",omitempty"`
	GasLimit                 uint64                `json:"gasLimit,omitempty" toml:",omitempty"`
	GasLimitBoundDivisor     uint64                `json:"gasLimitBoundDivisor,omitempty" toml:",omitempty"`
	BaseFeeChangeDenominator uint64                `json:"baseFeeChangeDenominator,omitempty" toml:",omitempty"`
	ElasticityMultiplier     uint64                `json:"elasticityMultiplier,omitempty" toml:",omitempty"`
	ClusteringThreshold      uint64                `json:"clusteringThreshold,omitempty" toml:",omitempty"`
	WithheldRewardsPool      common.Address        `json:"withheldRewardsPool,omitempty" toml:",omitempty"`
	WithholdingThreshold     uint64                `json:"withholdingThreshold,omitempty" toml:",omitempty"`
	ProposerRewardRate       uint64                `json:"proposerRewardRate,omitempty" toml:",omitempty"`
	OracleRewardRate         uint64                `json:"oracleRewardRate,omitempty" toml:",omitempty"`
	Schedules                []Schedule            `json:"schedules,omitempty" toml:",omitempty"`
	SkipGenesisVerification  bool                  `json:"skipGenesisVerification,omitempty" toml:",omitempty"`
	TokenMint                *math.HexOrDecimal256 `json:"tokenMint,omitempty" toml:",omitempty"`
	TokenBond                *math.HexOrDecimal256 `json:"tokenBond,omitempty" toml:",omitempty"`
}

// AutonityVersionTendermint is the Autonity Contract version backing Tendermint.
const AutonityVersionTendermint = "0.10.1"

// prepareMu serializes Prepare, for the same reason as setDefaultsMu: the nodes of one process share the genesis and Prepare writes the
// ABI and then the bytecode, so a second call in between read "only one of them is set" and refused the genesis.
var prepareMu sync.Mutex

// Prepare prepares the AutonityContractGenesis by filling in missing fields.
// It returns an error if the configuration is invalid. It is safe to call from several goroutines on the same genesis.
func (ac *AutonityContractGenesis) Prepare(autonityVersion string) error {
	prepareMu.Lock()
	defer prepareMu.Unlock()
	if len(ac.Bytecode) == 0 && len(ac.ABI) > 0 ||
		len(ac.Bytecode) > 0 && len(ac.ABI) == 0 {
		return errors.New("it is an error to set only of autonity contract abi or bytecode")
	}
	if autonityVersion == AutonityVersionTendermint {
		return ac.prepareDPoS()
	}
	if len(ac.Bytecode) == 0 && len(ac.ABI) == 0 {
		log.Info("Default Validator smart contract set")
		ac.ABI = DefaultABI
		ac.Bytecode = DefaultBytecode
	} else {
		log.Info("User specified Validator smart contract set")
	}
	if reflect.DeepEqual(ac.Operator, common.Address{}) {
		ac.Operator = DefaultGovernance
	}

	for i := range ac.Users {
		if ac.Users[i].Address == nil {
			addr, err := ac.Users[i].getAddressFromEnode()
			if err != nil {
				return fmt.Errorf("error parsing enode %q, err: %v", ac.Users[i].Enode, err)
			}
			ac.Users[i].Address = &addr
			err = ac.Users[i].Validate()
			if err != nil {
				return err
			}
		}
	}

	if len(ac.GetValidatorUsers()) == 0 {
		return errors.New("validators list is empty")
	}
	return nil
}

// prepareDPoS prepares the genesis of the delegated proof of stake contract (Autonity 0.10.1).
func (ac *AutonityContractGenesis) prepareDPoS() error {
	if len(ac.Bytecode) == 0 && len(ac.ABI) == 0 {
		log.Info("Setting up Autonity default dPoS contract")
		ac.ABI = acdefault.ABI()
		ac.Bytecode = acdefault.Bytecode()
	} else {
		log.Info("Setting up custom Autonity protocol contract")
	}
	if reflect.DeepEqual(ac.Operator, common.Address{}) {
		ac.Operator = acdefault.Governance()
	}
	if ac.MaxCommitteeSize == 0 {
		return errors.New("invalid max committee size")
	}
	if len(ac.GetValidators()) == 0 {
		return errors.New("no initial validators")
	}
	// a genesis of an earlier release has none of the parameters of 1.1.1: the defaults of the contract
	if ac.MaxScheduleDuration == 0 {
		ac.MaxScheduleDuration = uint64(3 * SecondsInYear)
	}
	if ac.GasLimit == 0 {
		ac.GasLimit = DefaultGenesisGasLimit
	}
	if ac.GasLimitBoundDivisor == 0 {
		ac.GasLimitBoundDivisor = DefaultGasLimitBoundDivisor
	}
	if ac.BaseFeeChangeDenominator == 0 {
		ac.BaseFeeChangeDenominator = DefaultBaseFeeChangeDenominator
	}
	if ac.ElasticityMultiplier == 0 {
		ac.ElasticityMultiplier = DefaultElasticityMultiplier
	}
	if ac.ClusteringThreshold == 0 {
		ac.ClusteringThreshold = DefaultClusteringThreshold
	}
	if ac.WithheldRewardsPool == (common.Address{}) {
		ac.WithheldRewardsPool = ac.Treasury
	}
	// TokenMint and TokenBond are what the genesis sequence checks the allocations of the genesis against: a genesis
	// of an earlier release has neither, nothing is checked then.
	if ac.InitialInflationReserve == nil {
		// a genesis of an earlier release has none: the inflation controller has nothing to mint (Autonity 0.14.0)
		ac.InitialInflationReserve = (*math.HexOrDecimal256)(new(big.Int))
	}
	for i, v := range ac.Validators {
		if err := v.Validate(); err != nil {
			return fmt.Errorf("error parsing validator %d, err: %v", i+1, err)
		}
	}
	for i, sc := range ac.Schedules {
		if err := sc.Validate(); err != nil {
			return fmt.Errorf("error parsing schedule %d, err: %v", i+1, err)
		}
	}
	return nil
}

func (ac *AutonityContractGenesis) GetContractAddress() (common.Address, error) {
	if reflect.DeepEqual(ac.Deployer, common.Address{}) {
		return common.Address{}, errors.New("deployer must be not nil")
	}
	return crypto.CreateAddress(ac.Deployer, 0), nil
}

// User - is used to put predefined accounts to genesis
type User struct {
	Address *common.Address `json:"address,omitempty"`
	Enode   string          `json:"enode"`
	Type    UserType        `json:"type"`
	Stake   uint64          `json:"stake"`
}

// getAddressFromEnode gets the account address from the user enode.
func (u *User) getAddressFromEnode() (common.Address, error) {
	n, err := enode.ParseV4(u.Enode)
	if err != nil {
		return common.Address{}, fmt.Errorf("failed to parse enode %q, error:%v", u.Enode, err)
	}
	return crypto.PubkeyToAddress(*n.Pubkey()), nil
}

func (u *User) Validate() error {
	switch {
	case !u.Type.IsValid():
		return errors.New("incorrect user type")

	case u.Type == UserParticipant && u.Stake > 0:
		return errors.New("user.stake must be nil or equal to 0 for users of type participant")

	case u.Type == UserValidator && len(u.Enode) == 0:
		return errors.New("if user.type is validator then user.enode must be defined")

	case u.Address == nil && len(u.Enode) == 0:
		return errors.New("user.enode or user.address must be defined")

	case len(u.Enode) > 0:
		a, err := u.getAddressFromEnode()
		if err != nil {
			return err
		}
		// If address is set check it matches the address from the enode
		if u.Address != nil && *u.Address != a {
			return fmt.Errorf("mismatching address %q and address from enode %q", u.Address.String(), a.String())
		}
	}
	return nil
}

// GetValidatorUsers - returns list of validators
func (ac *AutonityContractGenesis) GetValidatorUsers() []User {
	var users []User
	for i := range ac.Users {
		if ac.Users[i].Type == UserValidator {
			users = append(users, ac.Users[i])
		}
	}
	return users
}

// GetStakeHolderUsers - returns list of stakeholders
func (ac *AutonityContractGenesis) GetStakeHolderUsers() []User {
	var users []User
	for i := range ac.Users {
		if ac.Users[i].Type == UserStakeHolder { //TODO: Validators are also stakeholders -> Fix this!
			users = append(users, ac.Users[i])
		}
	}
	return users
}

// Validator is an initial validator of the delegated proof of stake contract.
// The fields are in the order of the Validator struct of the contract (the abi package of go-smilo
// sets and reads a struct by position).
type Validator struct {
	Treasury                 common.Address  `abi:"treasury"`
	NodeAddress              *common.Address `abi:"nodeAddress"`
	OracleAddress            common.Address  `abi:"oracleAddress"`
	Enode                    string          `abi:"enode"`
	CommissionRate           *big.Int        `abi:"commissionRate"`
	BondedStake              *big.Int        `abi:"bondedStake"`
	UnbondingStake           *big.Int        `abi:"unbondingStake"`
	UnbondingShares          *big.Int        `abi:"unbondingShares"`
	SelfBondedStake          *big.Int        `abi:"selfBondedStake"`
	SelfUnbondingStake       *big.Int        `abi:"selfUnbondingStake"`
	SelfUnbondingShares      *big.Int        `abi:"selfUnbondingShares"`
	SelfUnbondingStakeLocked *big.Int        `abi:"selfUnbondingStakeLocked"`
	LiquidStateContract      *common.Address `abi:"liquidStateContract"`
	LiquidSupply             *big.Int        `abi:"liquidSupply"`
	RegistrationBlock        *big.Int        `abi:"registrationBlock"`
	TotalSlashed             *big.Int        `abi:"totalSlashed"`
	JailReleaseBlock         *big.Int        `abi:"jailReleaseBlock"`
	ConsensusKey             []byte          `abi:"consensusKey"` // the BLS public key; ABI packing does not support hexutil.Bytes, hence the JSON methods below
	State                    *uint8          `abi:"state"`
	ConversionRatio          *big.Int        `abi:"conversionRatio"`
}

// validatorJSON is the JSON form of a Validator: the consensus key is a hex string.
type validatorJSON struct {
	Treasury                 common.Address  `json:"treasury"`
	NodeAddress              *common.Address `json:"nodeAddress"`
	OracleAddress            common.Address  `json:"oracleAddress"`
	Enode                    string          `json:"enode"`
	CommissionRate           *big.Int        `json:"commissionRate"`
	BondedStake              *big.Int        `json:"bondedStake"`
	UnbondingStake           *big.Int        `json:"unbondingStake"`
	UnbondingShares          *big.Int        `json:"unbondingShares"`
	SelfBondedStake          *big.Int        `json:"selfBondedStake"`
	SelfUnbondingStake       *big.Int        `json:"selfUnbondingStake"`
	SelfUnbondingShares      *big.Int        `json:"selfUnbondingShares"`
	SelfUnbondingStakeLocked *big.Int        `json:"selfUnbondingStakeLocked"`
	LiquidStateContract      *common.Address `json:"liquidStateContract"`
	LiquidSupply             *big.Int        `json:"liquidSupply"`
	RegistrationBlock        *big.Int        `json:"registrationBlock"`
	TotalSlashed             *big.Int        `json:"totalSlashed"`
	JailReleaseBlock         *big.Int        `json:"jailReleaseBlock"`
	ConsensusKey             hexutil.Bytes   `json:"consensusKey"`
	State                    *uint8          `json:"state"`
	ConversionRatio          *big.Int        `json:"conversionRatio"`
}

// UnmarshalJSON reads a validator of a genesis file: the consensus key is a hex string.
func (u *Validator) UnmarshalJSON(input []byte) error {
	var dec validatorJSON
	if err := json.Unmarshal(input, &dec); err != nil {
		return err
	}
	u.Treasury = dec.Treasury
	u.NodeAddress = dec.NodeAddress
	u.OracleAddress = dec.OracleAddress
	u.Enode = dec.Enode
	u.CommissionRate = dec.CommissionRate
	u.BondedStake = dec.BondedStake
	u.UnbondingStake = dec.UnbondingStake
	u.UnbondingShares = dec.UnbondingShares
	u.SelfBondedStake = dec.SelfBondedStake
	u.SelfUnbondingStake = dec.SelfUnbondingStake
	u.SelfUnbondingShares = dec.SelfUnbondingShares
	u.SelfUnbondingStakeLocked = dec.SelfUnbondingStakeLocked
	u.LiquidStateContract = dec.LiquidStateContract
	u.LiquidSupply = dec.LiquidSupply
	u.RegistrationBlock = dec.RegistrationBlock
	u.TotalSlashed = dec.TotalSlashed
	u.JailReleaseBlock = dec.JailReleaseBlock
	u.ConsensusKey = dec.ConsensusKey
	u.State = dec.State
	u.ConversionRatio = dec.ConversionRatio
	return nil
}

// MarshalJSON writes a validator as the genesis file reads it.
func (u *Validator) MarshalJSON() ([]byte, error) {
	return json.Marshal(&validatorJSON{
		Treasury:                 u.Treasury,
		NodeAddress:              u.NodeAddress,
		OracleAddress:            u.OracleAddress,
		Enode:                    u.Enode,
		CommissionRate:           u.CommissionRate,
		BondedStake:              u.BondedStake,
		UnbondingStake:           u.UnbondingStake,
		UnbondingShares:          u.UnbondingShares,
		SelfBondedStake:          u.SelfBondedStake,
		SelfUnbondingStake:       u.SelfUnbondingStake,
		SelfUnbondingShares:      u.SelfUnbondingShares,
		SelfUnbondingStakeLocked: u.SelfUnbondingStakeLocked,
		LiquidStateContract:      u.LiquidStateContract,
		LiquidSupply:             u.LiquidSupply,
		RegistrationBlock:        u.RegistrationBlock,
		TotalSlashed:             u.TotalSlashed,
		JailReleaseBlock:         u.JailReleaseBlock,
		ConsensusKey:             u.ConsensusKey,
		State:                    u.State,
		ConversionRatio:          u.ConversionRatio,
	})
}

// getAddressFromEnode gets the account address from the validator's enode.
func (u *Validator) getAddressFromEnode() (common.Address, error) {
	// Only the key of the enode is needed: a host name is accepted without being resolved, as the
	// enode check of the contract does.
	n, err := enode.ParseV4CustomResolve(u.Enode, func(string) ([]net.IP, error) { return []net.IP{{127, 0, 0, 1}}, nil })
	if err != nil {
		return common.Address{}, fmt.Errorf("failed to parse enode %q, error:%v", u.Enode, err)
	}
	return crypto.PubkeyToAddress(*n.Pubkey()), nil
}

func (u *Validator) Validate() error {
	if len(u.Enode) == 0 {
		return errors.New("enode must be specified")
	}
	if u.BondedStake == nil || u.BondedStake.Cmp(new(big.Int)) == 0 {
		return errors.New("bonded stake must be specified")
	}
	a, err := u.getAddressFromEnode()
	if err != nil {
		return err
	}
	// If address is set check it matches the address from the enode
	if u.NodeAddress != nil && *u.NodeAddress != a {
		return fmt.Errorf("mismatching address %q and address from enode %q", u.NodeAddress.String(), a.String())
	}
	u.NodeAddress = &a
	if u.OracleAddress == (common.Address{}) {
		return fmt.Errorf("missing oracle address from genesis for node %q", a.String())
	}
	if u.TotalSlashed == nil {
		u.TotalSlashed = new(big.Int)
	}
	if u.LiquidSupply == nil {
		u.LiquidSupply = new(big.Int)
	}
	if u.CommissionRate == nil {
		u.CommissionRate = new(big.Int)
	}
	if u.RegistrationBlock == nil {
		u.RegistrationBlock = new(big.Int)
	}
	if u.LiquidStateContract == nil {
		u.LiquidStateContract = new(common.Address)
	}
	if u.State == nil {
		u.State = new(uint8)
	}
	for _, field := range []**big.Int{&u.SelfBondedStake, &u.SelfUnbondingStake, &u.SelfUnbondingShares, &u.SelfUnbondingStakeLocked,
		&u.UnbondingShares, &u.UnbondingStake, &u.JailReleaseBlock} {
		if *field == nil {
			*field = new(big.Int)
		}
	}
	if u.CommissionRate != nil && u.CommissionRate.Cmp(big.NewInt(0)) != 0 {
		return fmt.Errorf("commission rate for enode %q not allowed", a.String())
	}
	if _, err = blst.PublicKeyFromBytes(u.ConsensusKey); err != nil {
		return errors.New("cant decode bls public key")
	}
	// the conversion ratio starts at CONVERSION_RATIO_SCALE_FACTOR (10 ^ 18): everyone starts at 1:1 at genesis
	if u.ConversionRatio == nil || u.ConversionRatio.Cmp(big.NewInt(1e18)) != 0 {
		u.ConversionRatio = new(big.Int).SetUint64(1e18)
	}
	return nil
}

func (ac *AutonityContractGenesis) GetValidators() []*Validator {
	return ac.Validators
}

func (ac *AutonityContractGenesis) GetValidatorsCopy() []Validator {
	validators := make([]Validator, len(ac.Validators))
	for i := range ac.Validators {
		validators[i] = *ac.Validators[i]
	}
	return validators
}
