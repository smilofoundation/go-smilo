package autonity_tendermint_0120

import (
	"fmt"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/math"
	"github.com/ethereum/go-ethereum/log"
	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/params/generated"
	"math/big"
	"reflect"
	"strings"
)

type raw []byte

// GenesisBonds is an intermediary struct used to pass genesis bondings.
// We cannot use autonity/core package here as it would cause import cycle
type GenesisBonds = map[common.Address]GenesisBond

type GenesisBond struct {
	NewtonBalance *big.Int
	Bonds         map[common.Address]*big.Int
}

// constructorValidator is the validator of the genesis with values only: go-smilo's abi package does not
// pack the pointers of params.Validator, and sets or reads the fields of a struct by position.
func constructorValidator(v *params.Validator) AutonityValidator {
	val := AutonityValidator{
		Treasury:            v.Treasury,
		OracleAddress:       v.OracleAddress,
		Enode:               v.Enode,
		CommissionRate:      orZero(v.CommissionRate),
		BondedStake:         orZero(v.BondedStake),
		UnbondingStake:      orZero(v.UnbondingStake),
		UnbondingShares:     orZero(v.UnbondingShares),
		SelfBondedStake:     orZero(v.SelfBondedStake),
		SelfUnbondingStake:  orZero(v.SelfUnbondingStake),
		SelfUnbondingShares: orZero(v.SelfUnbondingShares),
		LiquidSupply:        orZero(v.LiquidSupply),
		RegistrationBlock:   orZero(v.RegistrationBlock),
		TotalSlashed:        orZero(v.TotalSlashed),
		JailReleaseBlock:    orZero(v.JailReleaseBlock),
		ProvableFaultCount:  orZero(v.ProvableFaultCount),
	}
	if v.NodeAddress != nil {
		val.NodeAddress = *v.NodeAddress
	}
	if v.LiquidContract != nil {
		val.LiquidContract = *v.LiquidContract
	}
	if v.State != nil {
		val.State = *v.State
	}
	return val
}

func orZero(n *big.Int) *big.Int {
	if n == nil {
		return new(big.Int)
	}
	return n
}

func DeployContracts(genesisConfig *params.ChainConfig, genesisBonds GenesisBonds, evmContracts *GenesisEVMContracts) error {

	if err := DeployAutonityContract(genesisConfig.AutonityContractConfig, genesisBonds, evmContracts); err != nil {
		return fmt.Errorf("error when deploying the autonity contract: %w", err)
	}
	if err := DeployAccountabilityContract(genesisConfig.AccountabilityConfig, evmContracts); err != nil {
		return fmt.Errorf("error when deploying the accountability contract: %w", err)
	}
	if err := DeployOracleContract(genesisConfig, evmContracts); err != nil {
		return fmt.Errorf("error when deploying the oracle contract: %w", err)
	}
	if err := DeployACUContract(genesisConfig, evmContracts); err != nil {
		return fmt.Errorf("error when deploying the ACU contract: %w", err)
	}
	if err := DeploySupplyControlContract(genesisConfig, evmContracts); err != nil {
		return fmt.Errorf("error when deploying the supply control contract: %w", err)
	}
	if err := DeployStabilizationContract(genesisConfig, evmContracts); err != nil {
		return fmt.Errorf("error when deploying the stabilization contract: %w", err)
	}
	return nil
}

func DeployStabilizationContract(config *params.ChainConfig, evmContracts *GenesisEVMContracts) error {
	if config.ASM.StabilizationContractConfig == nil {
		log.Info("Config missing, using default parameters for the Stabilization contract")
		config.ASM.StabilizationContractConfig = params.DefaultStabilizationGenesis
	} else {
		config.ASM.StabilizationContractConfig.SetDefaults()
	}

	stabilizationConfig := StabilizationConfig{
		BorrowInterestRate:        (*big.Int)(config.ASM.StabilizationContractConfig.BorrowInterestRate),
		LiquidationRatio:          (*big.Int)(config.ASM.StabilizationContractConfig.LiquidationRatio),
		MinCollateralizationRatio: (*big.Int)(config.ASM.StabilizationContractConfig.MinCollateralizationRatio),
		MinDebtRequirement:        (*big.Int)(config.ASM.StabilizationContractConfig.MinDebtRequirement),
		TargetPrice:               (*big.Int)(config.ASM.StabilizationContractConfig.TargetPrice),
	}

	err := evmContracts.DeployStabilizationContract(stabilizationConfig,
		AutonityContractAddress,
		config.AutonityContractConfig.Operator,
		OracleContractAddress,
		SupplyControlContractAddress,
		AutonityContractAddress,
		generated.StabilizationBytecode)

	if err != nil {
		log.Error("DeployStabilizationContract failed", "err", err)
		return fmt.Errorf("failed to deploy Stabilization contract: %w", err)
	}

	log.Info("Deployed Stabilization contract", "address", StabilizationContractAddress.String())

	return nil
}

func DeploySupplyControlContract(config *params.ChainConfig, evmContracts *GenesisEVMContracts) error {
	if config.ASM.SupplyControlConfig == nil {
		log.Info("Config missing, using default parameters for the Supply Control contract")
		config.ASM.SupplyControlConfig = params.DefaultSupplyControlGenesis
	} else {
		config.ASM.SupplyControlConfig.SetDefaults()
	}

	value := (*big.Int)(config.ASM.SupplyControlConfig.InitialAllocation)

	evmContracts.AddBalance(DeployerAddress, value)
	err := evmContracts.DeploySupplyControlContract(
		AutonityContractAddress,
		config.AutonityContractConfig.Operator,
		StabilizationContractAddress,
		generated.SupplyControlBytecode,
		value)

	if err != nil {
		log.Error("DeploySupplyControlContract failed", "err", err)
		return fmt.Errorf("failed to deploy SupplyControl contract: %w", err)
	}

	log.Info("Deployed ASM supply control contract", "address", SupplyControlContractAddress.String())

	return nil
}

func DeployACUContract(config *params.ChainConfig, evmContracts *GenesisEVMContracts) error {
	if config.ASM.ACUContractConfig == nil {
		log.Info("Config missing, using default parameters for the ACU contract")
		config.ASM.ACUContractConfig = params.DefaultAcuContractGenesis
	} else {
		config.ASM.ACUContractConfig.SetDefaults()
	}

	bigQuantities := make([]*big.Int, len(config.ASM.ACUContractConfig.Quantities))
	for i := range config.ASM.ACUContractConfig.Quantities {
		bigQuantities[i] = new(big.Int).SetUint64(config.ASM.ACUContractConfig.Quantities[i])
	}

	err := evmContracts.DeployACUContract(config.ASM.ACUContractConfig.Symbols,
		bigQuantities,
		new(big.Int).SetUint64(config.ASM.ACUContractConfig.Scale),
		AutonityContractAddress,
		config.AutonityContractConfig.Operator,
		OracleContractAddress,
		generated.ACUBytecode)

	if err != nil {
		log.Error("DeployACUContract failed", "err", err)
		return fmt.Errorf("failed to deploy ACU contract: %w", err)
	}

	log.Info("Deployed ACU contract", "address", ACUContractAddress.String())

	return nil
}

func DeployAccountabilityContract(accountabilityGenesis *params.AccountabilityGenesis, evmContracts *GenesisEVMContracts) error {
	if accountabilityGenesis == nil {
		log.Info("Config missing, using default parameters for the Accountability contract")
		accountabilityGenesis = params.DefaultAccountabilityGenesis
	}
	if err := accountabilityGenesis.Validate(); err != nil {
		return err
	}

	accountabilityConfig := AccountabilityConfig{
		InnocenceProofSubmissionWindow:  new(big.Int).SetUint64(accountabilityGenesis.InnocenceProofSubmissionWindow),
		LatestAccountabilityEventsRange: new(big.Int).SetUint64(accountabilityGenesis.LatestAccountabilityEventsRange),
		BaseSlashingRateLow:             new(big.Int).SetUint64(accountabilityGenesis.BaseSlashingRateLow),
		BaseSlashingRateMid:             new(big.Int).SetUint64(accountabilityGenesis.BaseSlashingRateMid),
		CollusionFactor:                 new(big.Int).SetUint64(accountabilityGenesis.CollusionFactor),
		HistoryFactor:                   new(big.Int).SetUint64(accountabilityGenesis.HistoryFactor),
		JailFactor:                      new(big.Int).SetUint64(accountabilityGenesis.JailFactor),
		SlashingRatePrecision:           new(big.Int).SetUint64(accountabilityGenesis.SlashingRatePrecision),
	}

	err := evmContracts.DeployAccountabilityContract(AutonityContractAddress, accountabilityConfig, generated.AccountabilityBytecode)
	if err != nil {
		return fmt.Errorf("failed to deploy accountability contract: %w", err)
	}

	log.Info("Deployed Accountability contract", "address", AccountabilityContractAddress.String())

	return nil
}

func DeployAutonityContract(genesisConfig *params.AutonityContractGenesis, genesisBonds GenesisBonds, evmContracts *GenesisEVMContracts) error {
	contractConfig := AutonityConfig{
		Policy: AutonityPolicy{
			TreasuryFee:     new(big.Int).SetUint64(genesisConfig.TreasuryFee),
			MinBaseFee:      new(big.Int).SetUint64(genesisConfig.MinBaseFee),
			DelegationRate:  new(big.Int).SetUint64(genesisConfig.DelegationRate),
			UnbondingPeriod: new(big.Int).SetUint64(genesisConfig.UnbondingPeriod),
			TreasuryAccount: genesisConfig.Operator,
		},
		Contracts: AutonityContracts{
			AccountabilityContract: AccountabilityContractAddress,
			OracleContract:         OracleContractAddress,
			AcuContract:            ACUContractAddress,
			SupplyControlContract:  SupplyControlContractAddress,
			StabilizationContract:  StabilizationContractAddress,
		},
		Protocol: AutonityProtocol{
			OperatorAccount: genesisConfig.Operator,
			EpochPeriod:     new(big.Int).SetUint64(genesisConfig.EpochPeriod),
			BlockPeriod:     new(big.Int).SetUint64(genesisConfig.BlockPeriod),
			CommitteeSize:   new(big.Int).SetUint64(genesisConfig.MaxCommitteeSize),
		},
		ContractVersion: big.NewInt(1),
	}

	validators := make([]AutonityValidator, 0, len(genesisConfig.Validators))
	for _, v := range genesisConfig.Validators {
		validators = append(validators, constructorValidator(v))
	}

	err := evmContracts.DeployAutonityContract(common.FromHex(genesisConfig.Bytecode), validators, contractConfig)
	if err != nil {
		log.Error("DeployAutonityContract failed", "err", err)
		return fmt.Errorf("failed to deploy Autonity contract: %w", err)
	}

	for addr, account := range genesisBonds {

		balanceToMint := new(big.Int)

		if account.NewtonBalance != nil {
			balanceToMint.Add(balanceToMint, account.NewtonBalance)
		}

		for _, amount := range account.Bonds {
			balanceToMint.Add(balanceToMint, amount)
		}

		if balanceToMint.Int64() > 0 {
			err := evmContracts.Mint(addr, balanceToMint)
			if err != nil {
				return fmt.Errorf("error while minting Newton: %w", err)
			}

			for validatorAddress, amount := range account.Bonds {
				err = evmContracts.Bond(addr, validatorAddress, amount)
				if err != nil {
					return fmt.Errorf("error while bonding: %w", err)
				}
			}
		}

	}

	err = evmContracts.FinalizeInitialization()
	if err != nil {
		return fmt.Errorf("error while calling finalizeInitialization: %w", err)
	}

	log.Info("Deployed Autonity contract", "Address", AutonityContractAddress.String())

	return nil
}

func DeployOracleContract(genesisConfig *params.ChainConfig, evmContracts *GenesisEVMContracts) error {
	if genesisConfig.OracleContractConfig == nil {
		log.Info("Using default genesis parameters for the Oracle Contract")
		genesisConfig.OracleContractConfig = params.DefaultGenesisOracleConfig
	}
	if err := genesisConfig.OracleContractConfig.SetDefaults(); err != nil {
		log.Crit("Error with Oracle Contract configuration", "err", err)
	}

	voters := make([]common.Address, 0, len(genesisConfig.AutonityContractConfig.Validators))
	for _, val := range genesisConfig.AutonityContractConfig.Validators {
		voters = append(voters, val.OracleAddress)
	}

	err := evmContracts.DeployOracleContract(
		voters,
		AutonityContractAddress,
		genesisConfig.AutonityContractConfig.Operator,
		genesisConfig.OracleContractConfig.Symbols,
		new(big.Int).SetUint64(genesisConfig.OracleContractConfig.VotePeriod),
		genesisConfig.OracleContractConfig.Bytecode,
	)
	if err != nil {
		return fmt.Errorf("failed to deploy Oracle contract: %w", err)
	}

	log.Info("Deployed Oracle Contract", "address", OracleContractAddress)
	return nil
}

func (c *EVMContract) replaceAutonityBytecode(header *types.Header, statedb *state.StateDB, bytecode []byte) error {
	evm := c.evmProvider(header, DeployerAddress, statedb)
	_, _, _, vmerr := evm.Replace(vm.AccountRef(DeployerAddress), bytecode, AutonityContractAddress)
	if vmerr != nil {
		log.Error("replaceAutonityBytecode evm.Create", "err", vmerr)
		return vmerr
	}
	return nil
}

// AutonityContractCall calls the specified function of the autonity contract
// with the given args, and returns the output unpacked into the result
// interface.
func (c *AutonityContract) AutonityContractCall(statedb *state.StateDB, header *types.Header, function string, result interface{}, args ...interface{}) error {
	packedArgs, err := c.contractABI.Pack(function, args...)
	if err != nil {
		return err
	}
	ret, err := c.CallContractFunc(statedb, header, packedArgs)
	if err != nil {
		return err
	}
	// if result's type is "raw" then bypass unpacking
	if reflect.TypeOf(result) == reflect.TypeOf(&raw{}) {
		rawPtr := result.(*raw)
		*rawPtr = ret
		return nil
	}
	if err := c.contractABI.Unpack(result, function, ret); err != nil {
		log.Error("Could not unpack returned value", "function", function)
		return err
	}

	return nil
}

func (c *AutonityContract) Mint(header *types.Header, statedb *state.StateDB, address common.Address, amount *big.Int) error {
	packedArgs, err := c.contractABI.Pack("mint", address, amount)
	if err != nil {
		return fmt.Errorf("error while generating call data for mint: %w", err)
	}

	_, err = c.CallContractFuncAs(statedb, header, c.EVMContract.chainConfig.AutonityContractConfig.Operator, packedArgs)
	if err != nil {
		return fmt.Errorf("error while calling mint: %w", err)
	}
	return nil
}

func (c *AutonityContract) Bond(header *types.Header, statedb *state.StateDB, from common.Address, validatorAddress common.Address, amount *big.Int) error {

	packedArgs, err := c.contractABI.Pack("bond", validatorAddress, amount)
	if err != nil {
		return fmt.Errorf("error while generating call data for bond: %w", err)
	}
	_, err = c.CallContractFuncAs(statedb, header, from, packedArgs)

	if err != nil {
		return fmt.Errorf("error while calling bond: %w", err)
	}
	return nil
}

func (c *AutonityContract) FinalizeInitialization(header *types.Header, statedb *state.StateDB) error {
	packedArgs, err := c.contractABI.Pack("finalizeInitialization")
	if err != nil {
		return fmt.Errorf("error while generating call data for finalizeInitialization: %w", err)
	}

	_, err = c.CallContractFunc(statedb, header, packedArgs)
	if err != nil {
		return fmt.Errorf("error while calling finalizeInitialization: %w", err)
	}

	return nil
}

// CallContractFunc creates an evm object, uses it to call the
// specified function of the autonity contract with packedArgs and returns the
// packed result. If there is an error making the evm call it will be returned.
// Callers should use the autonity contract ABI to pack and unpack the args and
// result.
func (c *EVMContract) CallContractFunc(statedb *state.StateDB, header *types.Header, contractAddress common.Address, packedArgs []byte) ([]byte, error) {
	gas := uint64(math.MaxUint64)
	evm := c.evmProvider(header, DeployerAddress, statedb)
	packedResult, _, err := evm.Call(vm.AccountRef(DeployerAddress), contractAddress, packedArgs, gas, new(big.Int), false)
	return packedResult, err
}

func (c *EVMContract) CallContractFuncAs(statedb *state.StateDB, header *types.Header, contractAddress common.Address, origin common.Address, packedArgs []byte) ([]byte, error) {
	gas := uint64(math.MaxUint64)
	evm := c.evmProvider(header, origin, statedb)
	packedResult, _, err := evm.Call(vm.AccountRef(origin), contractAddress, packedArgs, gas, new(big.Int), false)
	return packedResult, err
}

func (c *AutonityContract) callGetCommitteeEnodes(state *state.StateDB, header *types.Header) (*types.Nodes, error) {
	var returnedEnodes []string
	err := c.AutonityContractCall(state, header, "getCommitteeEnodes", &returnedEnodes)
	if err != nil {
		return nil, err
	}
	return types.NewNodes(returnedEnodes, false), nil
}

func (c *AutonityContract) callGetMinimumBaseFee(state *state.StateDB, header *types.Header) (uint64, error) {
	minBaseFee := new(big.Int)
	err := c.AutonityContractCall(state, header, "getMinimumBaseFee", &minBaseFee)
	if err != nil {
		return 0, err
	}
	return minBaseFee.Uint64(), nil
}

func (c *AutonityContract) callFinalize(state *state.StateDB, header *types.Header) (bool, types.Committee, error) {
	var updateReady bool
	var committee types.Committee
	if err := c.AutonityContractCall(state, header, "finalize", &[]interface{}{&updateReady, &committee}); err != nil {
		return false, nil, err
	}
	return updateReady, committee, nil
}

func (c *AutonityContract) callRetrieveContract(state *state.StateDB, header *types.Header) ([]byte, string, error) {
	var bytecode []byte
	var abi string
	if err := c.AutonityContractCall(state, header, "getNewContract", &[]interface{}{&bytecode, &abi}); err != nil {
		return nil, "", err
	}
	return bytecode, abi, nil
}

// callGetValidatorEnodes returns the enodes of all the validators of the contract, in the committee or not.
func (c *AutonityContract) callGetValidatorEnodes(state *state.StateDB, header *types.Header) (*types.Nodes, error) {
	var addresses []common.Address
	if err := c.AutonityContractCall(state, header, "getValidators", &addresses); err != nil {
		return nil, err
	}
	enodes := make([]string, 0, len(addresses))
	for _, address := range addresses {
		var validator AutonityValidator
		if err := c.AutonityContractCall(state, header, "getValidator", &validator, address); err != nil {
			return nil, err
		}
		if validator.Enode != "" {
			enodes = append(enodes, validator.Enode)
		}
	}
	return types.NewNodes(enodes, false), nil
}

// callComputeCommittee makes the contract, described by contractABI, select its committee.
func (c *AutonityContract) callComputeCommittee(statedb *state.StateDB, header *types.Header, contractABI string) error {
	newABI, err := abi.JSON(strings.NewReader(contractABI))
	if err != nil {
		return err
	}
	input, err := newABI.Pack("computeCommittee")
	if err != nil {
		return err
	}
	evm := c.evmProvider(header, DeployerAddress, statedb)
	if _, _, vmerr := evm.Call(vm.AccountRef(DeployerAddress), AutonityContractAddress, input, uint64(math.MaxUint64), new(big.Int), false); vmerr != nil {
		log.Error("Error Autonity Contract", "function", "computeCommittee", "err", vmerr)
		return vmerr
	}
	return nil
}

// Validator reads a validator of the contract at the state of a header.
func (c *AutonityContract) Validator(state *state.StateDB, header *types.Header, address common.Address) (AutonityValidator, error) {
	var validator AutonityValidator
	err := c.AutonityContractCall(state, header, "getValidator", &validator, address)
	return validator, err
}
