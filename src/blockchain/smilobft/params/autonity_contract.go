package params

import (
	"errors"
	"fmt"
	"go-smilo/src/blockchain/smilobft/cmn/acdefault"
	"math/big"
	"net"
	"reflect"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"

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
	Validators       []*Validator   `json:"validators,omitempty" toml:",omitempty"`
}

// AutonityVersionTendermint is the Autonity Contract version backing Tendermint.
const AutonityVersionTendermint = "0.10.1"

// Prepare prepares the AutonityContractGenesis by filling in missing fields.
// It returns an error if the configuration is invalid.
func (ac *AutonityContractGenesis) Prepare(autonityVersion string) error {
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
	for i, v := range ac.Validators {
		if err := v.Validate(); err != nil {
			return fmt.Errorf("error parsing validator %d, err: %v", i+1, err)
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
	LiquidContract           *common.Address `abi:"liquidContract"`
	LiquidSupply             *big.Int        `abi:"liquidSupply"`
	RegistrationBlock        *big.Int        `abi:"registrationBlock"`
	TotalSlashed             *big.Int        `abi:"totalSlashed"`
	JailReleaseBlock         *big.Int        `abi:"jailReleaseBlock"`
	ProvableFaultCount       *big.Int        `abi:"provableFaultCount"`
	State                    *uint8          `abi:"state"`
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
	if u.LiquidContract == nil {
		u.LiquidContract = new(common.Address)
	}
	if u.State == nil {
		u.State = new(uint8)
	}
	for _, field := range []**big.Int{&u.SelfBondedStake, &u.SelfUnbondingStake, &u.SelfUnbondingShares, &u.SelfUnbondingStakeLocked,
		&u.UnbondingShares, &u.UnbondingStake, &u.JailReleaseBlock, &u.ProvableFaultCount} {
		if *field == nil {
			*field = new(big.Int)
		}
	}
	if u.CommissionRate != nil && u.CommissionRate.Cmp(big.NewInt(0)) != 0 {
		return fmt.Errorf("commission rate for enode %q not allowed", a.String())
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
