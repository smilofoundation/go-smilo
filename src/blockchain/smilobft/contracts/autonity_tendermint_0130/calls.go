package autonity_tendermint_0130

import (
	"fmt"
	"math/big"
	"reflect"
	"strings"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/math"
	"github.com/ethereum/go-ethereum/log"
	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/params/generated"
)

type raw []byte

// GenesisBonds is an intermediary struct used to pass genesis bondings.
// We cannot use autonity/core package here as it would cause import cycle
type GenesisBonds = []GenesisBond
type Delegation = struct {
	Validator common.Address
	Amount    *big.Int
}
type GenesisBond struct {
	Staker        common.Address
	NewtonBalance *big.Int
	Bonds         []Delegation
}

// constructorValidator is the validator of the genesis with values only: go-smilo's abi package does not
// pack the pointers of params.Validator, and sets or reads the fields of a struct by position.
func constructorValidator(v *params.Validator) AutonityValidator {
	val := AutonityValidator{
		Treasury:                 v.Treasury,
		OracleAddress:            v.OracleAddress,
		Enode:                    v.Enode,
		CommissionRate:           orZero(v.CommissionRate),
		BondedStake:              orZero(v.BondedStake),
		UnbondingStake:           orZero(v.UnbondingStake),
		UnbondingShares:          orZero(v.UnbondingShares),
		SelfBondedStake:          orZero(v.SelfBondedStake),
		SelfUnbondingStake:       orZero(v.SelfUnbondingStake),
		SelfUnbondingShares:      orZero(v.SelfUnbondingShares),
		SelfUnbondingStakeLocked: orZero(v.SelfUnbondingStakeLocked),
		LiquidSupply:             orZero(v.LiquidSupply),
		RegistrationBlock:        orZero(v.RegistrationBlock),
		TotalSlashed:             orZero(v.TotalSlashed),
		JailReleaseBlock:         orZero(v.JailReleaseBlock),
		ProvableFaultCount:       orZero(v.ProvableFaultCount),
		ConsensusKey:             v.ConsensusKey,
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
	if err := DeployUpgradeManagerContract(genesisConfig, evmContracts); err != nil {
		return fmt.Errorf("error when deploying the upgrade manager contract: %w", err)
	}
	if err := DeployInflationControllerContract(genesisConfig, evmContracts); err != nil {
		return fmt.Errorf("error when deploying the inflation controller contract: %w", err)
	}
	if err := DeployStakableVestingContract(genesisConfig, evmContracts); err != nil {
		return fmt.Errorf("error when deploying the stakable vesting contract: %w", err)
	}
	if err := DeployNonStakableVestingContract(genesisConfig, evmContracts); err != nil {
		return fmt.Errorf("error when deploying the non-stakable vesting contract: %w", err)
	}
	return nil
}

func DeployUpgradeManagerContract(config *params.ChainConfig, evmContracts *GenesisEVMContracts) error {
	err := evmContracts.DeployUpgradeManagerContract(
		params.AutonityContractAddress,
		config.AutonityContractConfig.Operator,
		generated.UpgradeManagerBytecode)
	if err != nil {
		log.Error("DeployUpgradeManagerContract failed", "err", err)
		return fmt.Errorf("failed to deploy Upgrade Manager contract: %w", err)
	}
	log.Info("Deployed Upgrade Manager contract", "address", params.UpgradeManagerContractAddress)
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
		params.AutonityContractAddress,
		config.AutonityContractConfig.Operator,
		params.OracleContractAddress,
		params.SupplyControlContractAddress,
		params.AutonityContractAddress,
		generated.StabilizationBytecode)

	if err != nil {
		log.Error("DeployStabilizationContract failed", "err", err)
		return fmt.Errorf("failed to deploy Stabilization contract: %w", err)
	}

	log.Info("Deployed Stabilization contract", "address", params.StabilizationContractAddress)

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

	evmContracts.AddBalance(params.DeployerAddress, value)
	err := evmContracts.DeploySupplyControlContract(
		params.AutonityContractAddress,
		config.AutonityContractConfig.Operator,
		params.StabilizationContractAddress,
		generated.SupplyControlBytecode,
		value)

	if err != nil {
		log.Error("DeploySupplyControlContract failed", "err", err)
		return fmt.Errorf("failed to deploy SupplyControl contract: %w", err)
	}

	log.Info("Deployed ASM supply control contract", "address", params.SupplyControlContractAddress)

	return nil
}

func DeployInflationControllerContract(config *params.ChainConfig, evmContracts *GenesisEVMContracts) error {
	if config.InflationContractConfig == nil {
		log.Info("Config missing, using default parameters for the Inflation Controller contract")
		config.InflationContractConfig = params.DefaultInflationControllerGenesis
	} else {
		config.InflationContractConfig.SetDefaults()
	}
	param := InflationControllerParams{
		InflationRateInitial:      (*big.Int)(config.InflationContractConfig.InflationRateInitial),
		InflationRateTransition:   (*big.Int)(config.InflationContractConfig.InflationRateTransition),
		InflationCurveConvexity:   (*big.Int)(config.InflationContractConfig.InflationCurveConvexity),
		InflationTransitionPeriod: (*big.Int)(config.InflationContractConfig.InflationTransitionPeriod),
		InflationReserveDecayRate: (*big.Int)(config.InflationContractConfig.InflationReserveDecayRate),
	}
	if err := evmContracts.DeployInflationControllerContract(generated.InflationControllerBytecode, param); err != nil {
		log.Error("DeployInflationControllerContract failed", "err", err)
		return fmt.Errorf("failed to deploy inflation controller contract: %w", err)
	}
	log.Info("Deployed Inflation Controller contract", "address", params.InflationControllerContractAddress)
	return nil
}

func DeployStakableVestingContract(config *params.ChainConfig, evmContracts *GenesisEVMContracts) error {
	if config.StakableVestingConfig == nil {
		log.Info("Config missing, using default parameters for the Stakeable Vesting contract")
		config.StakableVestingConfig = params.DefaultStakableVestingGenesis
	} else {
		config.StakableVestingConfig.SetDefaults()
	}
	if err := evmContracts.DeployStakableVestingContract(
		generated.StakableVestingBytecode, params.AutonityContractAddress, config.AutonityContractConfig.Operator,
	); err != nil {
		log.Error("DeployStakableVestingContract failed", "err", err)
		return fmt.Errorf("failed to deploy stakeable vesting contract: %w", err)
	}
	log.Info("Deployed Stakeable Vesting contract", "address", params.StakableVestingContractAddress)
	if err := evmContracts.Mint(params.StakableVestingContractAddress, config.StakableVestingConfig.TotalNominal); err != nil {
		return fmt.Errorf("error while minting total nominal to stakeable vesting contract: %w", err)
	}
	if err := evmContracts.SetStakableTotalNominal(config.StakableVestingConfig.TotalNominal); err != nil {
		return fmt.Errorf("error while setting total nominal in stakeable vesting contract: %w", err)
	}
	for _, vesting := range config.StakableVestingConfig.StakableContracts {
		if err := evmContracts.NewStakableContract(vesting); err != nil {
			return fmt.Errorf("failed to create new stakeable vesting contract: %w", err)
		}
	}
	return nil
}

func DeployNonStakableVestingContract(config *params.ChainConfig, evmContracts *GenesisEVMContracts) error {
	if config.NonStakableVestingConfig == nil {
		log.Info("Config missing, using default parameters for the Non-Stakable Vesting contract")
		config.NonStakableVestingConfig = params.DefaultNonStakableVestingGenesis
	} else {
		config.NonStakableVestingConfig.SetDefaults()
	}
	if err := evmContracts.DeployNonStakableVestingContract(
		generated.NonStakableVestingBytecode, params.AutonityContractAddress, config.AutonityContractConfig.Operator,
	); err != nil {
		log.Error("DeployNonStakableVestingContract failed", "err", err)
		return fmt.Errorf("failed to deploy non-stakeable vesting contract: %w", err)
	}
	log.Info("Deployed Non-Stakeable Vesting contract", "address", params.NonStakableVestingContractAddress)
	if err := evmContracts.SetNonStakableTotalNominal(config.NonStakableVestingConfig.TotalNominal); err != nil {
		return fmt.Errorf("error while seting total nominal in non-stakable vesting contract: %w", err)
	}
	if err := evmContracts.SetMaxAllowedDuration(config.NonStakableVestingConfig.MaxAllowedDuration); err != nil {
		return fmt.Errorf("error while seting max allowed duration in non-stakable vesting contract: %w", err)
	}
	for _, schedule := range config.NonStakableVestingConfig.NonStakableSchedules {
		if err := evmContracts.CreateNonStakableSchedule(schedule); err != nil {
			return fmt.Errorf("error while creating new non-stakable schedule: %w", err)
		}
	}
	for _, vesting := range config.NonStakableVestingConfig.NonStakableContracts {
		if err := evmContracts.NewNonStakableContract(vesting); err != nil {
			return fmt.Errorf("failed to create new non-stakable vesting contract: %w", err)
		}
	}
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
		params.AutonityContractAddress,
		config.AutonityContractConfig.Operator,
		params.OracleContractAddress,
		generated.ACUBytecode)

	if err != nil {
		log.Error("DeployACUContract failed", "err", err)
		return fmt.Errorf("failed to deploy ACU contract: %w", err)
	}

	log.Info("Deployed ACU contract", "address", params.ACUContractAddress)

	return nil
}

func DeployAccountabilityContract(config *params.AccountabilityGenesis, evmContracts *GenesisEVMContracts) error {
	if config == nil {
		log.Info("Config missing, using default parameters for the Accountability contract")
		config = params.DefaultAccountabilityConfig
	}
	if err := config.Validate(); err != nil {
		return err
	}
	accountabilityConfig := AccountabilityConfig{
		InnocenceProofSubmissionWindow: new(big.Int).SetUint64(config.InnocenceProofSubmissionWindow),
		BaseSlashingRateLow:            new(big.Int).SetUint64(config.BaseSlashingRateLow),
		BaseSlashingRateMid:            new(big.Int).SetUint64(config.BaseSlashingRateMid),
		CollusionFactor:                new(big.Int).SetUint64(config.CollusionFactor),
		HistoryFactor:                  new(big.Int).SetUint64(config.HistoryFactor),
		JailFactor:                     new(big.Int).SetUint64(config.JailFactor),
		SlashingRatePrecision:          new(big.Int).SetUint64(config.SlashingRatePrecision),
	}
	err := evmContracts.DeployAccountabilityContract(params.AutonityContractAddress, accountabilityConfig, generated.AccountabilityBytecode)
	if err != nil {
		return fmt.Errorf("failed to deploy accountability contract: %w", err)
	}

	log.Info("Deployed Accountability contract", "address", params.AccountabilityContractAddress)

	return nil
}

func DeployAutonityContract(genesisConfig *params.AutonityContractGenesis, genesisBonds GenesisBonds, evmContracts *GenesisEVMContracts) error {
	contractConfig := AutonityConfig{
		Policy: AutonityPolicy{
			TreasuryFee:             new(big.Int).SetUint64(genesisConfig.TreasuryFee),
			MinBaseFee:              new(big.Int).SetUint64(genesisConfig.MinBaseFee),
			DelegationRate:          new(big.Int).SetUint64(genesisConfig.DelegationRate),
			UnbondingPeriod:         new(big.Int).SetUint64(genesisConfig.UnbondingPeriod),
			InitialInflationReserve: (*big.Int)(genesisConfig.InitialInflationReserve),
			TreasuryAccount:         genesisConfig.Treasury,
		},
		Contracts: AutonityContracts{
			AccountabilityContract:      params.AccountabilityContractAddress,
			OracleContract:              params.OracleContractAddress,
			AcuContract:                 params.ACUContractAddress,
			SupplyControlContract:       params.SupplyControlContractAddress,
			StabilizationContract:       params.StabilizationContractAddress,
			UpgradeManagerContract:      params.UpgradeManagerContractAddress,
			InflationControllerContract: params.InflationControllerContractAddress,
			NonStakableVestingContract:  params.NonStakableVestingContractAddress,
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

	for _, alloc := range genesisBonds {
		balanceToMint := new(big.Int)
		if alloc.NewtonBalance != nil {
			balanceToMint.Add(balanceToMint, alloc.NewtonBalance)
		}
		for _, delegation := range alloc.Bonds {
			balanceToMint.Add(balanceToMint, delegation.Amount)
		}
		if balanceToMint.Cmp(common.Big0) > 0 {
			err := evmContracts.Mint(alloc.Staker, balanceToMint)
			if err != nil {
				return fmt.Errorf("error while minting Newton: %w", err)
			}
			for _, delegation := range alloc.Bonds {
				err = evmContracts.Bond(alloc.Staker, delegation.Validator, delegation.Amount)
				if err != nil {
					return fmt.Errorf("error while bonding: %w", err)
				}
			}
		}
	}

	if err := evmContracts.FinalizeInitialization(); err != nil {
		return fmt.Errorf("error while calling finalizeInitialization: %w", err)
	}

	log.Info("Deployed Autonity contract", "address", params.AutonityContractAddress)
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
		params.AutonityContractAddress,
		genesisConfig.AutonityContractConfig.Operator,
		genesisConfig.OracleContractConfig.Symbols,
		new(big.Int).SetUint64(genesisConfig.OracleContractConfig.VotePeriod),
		genesisConfig.OracleContractConfig.Bytecode,
	)
	if err != nil {
		return fmt.Errorf("failed to deploy Oracle contract: %w", err)
	}

	log.Info("Deployed Oracle Contract", "address", params.OracleContractAddress)
	return nil
}

func (c *EVMContract) replaceAutonityBytecode(header *types.Header, statedb vm.StateDB, bytecode []byte) error {
	evm := c.evmProvider(header, params.DeployerAddress, statedb)
	_, _, _, vmerr := evm.Replace(vm.AccountRef(params.DeployerAddress), bytecode, params.AutonityContractAddress)
	if vmerr != nil {
		log.Error("replaceAutonityBytecode evm.Create", "err", vmerr)
		return vmerr
	}
	return nil
}

// AutonityContractCall calls the specified function of the autonity contract
// with the given args, and returns the output unpacked into the result
// interface.
func (c *AutonityContract) AutonityContractCall(statedb vm.StateDB, header *types.Header, function string, result interface{}, args ...interface{}) error {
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

func (c *AutonityContract) Mint(header *types.Header, statedb vm.StateDB, address common.Address, amount *big.Int) error {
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

func (c *AutonityContract) Bond(header *types.Header, statedb vm.StateDB, from common.Address, validatorAddress common.Address, amount *big.Int) error {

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

func (c *AutonityContract) FinalizeInitialization(header *types.Header, statedb vm.StateDB) error {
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

func (c *NonStakableVestingContract) SetTotalNominal(header *types.Header, statedb vm.StateDB, totalNominal *big.Int) error {
	packedArgs, err := c.contractABI.Pack("setTotalNominal", totalNominal)
	if err != nil {
		return fmt.Errorf("error while generating call data for setTotalNominal: %w", err)
	}

	_, err = c.CallContractFuncAs(statedb, header, c.chainConfig.AutonityContractConfig.Operator, packedArgs)
	if err != nil {
		return fmt.Errorf("error while calling setTotalNominal: %w", err)
	}

	return nil
}

func (c *NonStakableVestingContract) SetMaxAllowedDuration(header *types.Header, statedb vm.StateDB, maxAllowedDuration *big.Int) error {
	packedArgs, err := c.contractABI.Pack("setMaxAllowedDuration", maxAllowedDuration)
	if err != nil {
		return fmt.Errorf("error while generating call data for setMaxAllowedDuration: %w", err)
	}

	_, err = c.CallContractFuncAs(statedb, header, c.chainConfig.AutonityContractConfig.Operator, packedArgs)
	if err != nil {
		return fmt.Errorf("error while calling setMaxAllowedDuration: %w", err)
	}

	return nil
}

func (c *NonStakableVestingContract) CreateSchedule(header *types.Header, statedb vm.StateDB, schedule params.NonStakableSchedule) error {
	packedArgs, err := c.contractABI.Pack("createSchedule", schedule.Amount, schedule.Start, schedule.CliffDuration, schedule.TotalDuration)
	if err != nil {
		return fmt.Errorf("error while generating call data for createSchedule: %w", err)
	}

	_, err = c.CallContractFuncAs(statedb, header, c.chainConfig.AutonityContractConfig.Operator, packedArgs)
	if err != nil {
		return fmt.Errorf("error while calling createSchedule: %w", err)
	}

	return nil
}

func (c *NonStakableVestingContract) NewContract(header *types.Header, statedb vm.StateDB, contract params.NonStakableVestingData) error {
	packedArgs, err := c.contractABI.Pack("newContract", contract.Beneficiary, contract.Amount, contract.ScheduleID)
	if err != nil {
		return fmt.Errorf("error while generating call data for newContract: %w", err)
	}

	ret, err := c.CallContractFuncAs(statedb, header, c.chainConfig.AutonityContractConfig.Operator, packedArgs)
	if err != nil {
		return fmt.Errorf("error while calling newContract: %w, returned %s", err, string(ret))
	}

	return nil
}

func (c *StakableVestingContract) SetTotalNominal(header *types.Header, statedb vm.StateDB, totalNominal *big.Int) error {
	packedArgs, err := c.contractABI.Pack("setTotalNominal", totalNominal)
	if err != nil {
		return fmt.Errorf("error while generating call data for setTotalNominal: %w", err)
	}

	_, err = c.CallContractFuncAs(statedb, header, c.chainConfig.AutonityContractConfig.Operator, packedArgs)
	if err != nil {
		return fmt.Errorf("error while calling setTotalNominal: %w", err)
	}

	return nil
}

func (c *StakableVestingContract) NewContract(header *types.Header, statedb vm.StateDB, contract params.StakableVestingData) error {
	packedArgs, err := c.contractABI.Pack("newContract", contract.Beneficiary, contract.Amount, contract.Start, contract.CliffDuration, contract.TotalDuration)
	if err != nil {
		return fmt.Errorf("error while generating call data for newContract: %w", err)
	}

	ret, err := c.CallContractFuncAs(statedb, header, c.chainConfig.AutonityContractConfig.Operator, packedArgs)
	if err != nil {
		return fmt.Errorf("error while calling newContract: %w, %s", err, string(ret))
	}

	return nil
}

// CallContractFunc creates an evm object, uses it to call the
// specified function of the autonity contract with packedArgs and returns the
// packed result. If there is an error making the evm call it will be returned.
// Callers should use the autonity contract ABI to pack and unpack the args and
// result.
func (c *EVMContract) CallContractFunc(statedb vm.StateDB, header *types.Header, contractAddress common.Address, packedArgs []byte) ([]byte, uint64, error) {
	gas := uint64(math.MaxUint64)
	evm := c.evmProvider(header, params.DeployerAddress, statedb)
	packedResult, leftOverGas, err := evm.Call(vm.AccountRef(params.DeployerAddress), contractAddress, packedArgs, gas, new(big.Int), false)
	return packedResult, leftOverGas, err
}

func (c *EVMContract) CallContractFuncAs(statedb vm.StateDB, header *types.Header, contractAddress common.Address, origin common.Address, packedArgs []byte) ([]byte, error) {
	gas := uint64(math.MaxUint64)
	evm := c.evmProvider(header, origin, statedb)
	packedResult, _, err := evm.Call(vm.AccountRef(origin), contractAddress, packedArgs, gas, new(big.Int), false)
	return packedResult, err
}

func (c *AutonityContract) callGetCommitteeEnodes(state vm.StateDB, header *types.Header, asACN bool) (*types.Nodes, error) {
	var returnedEnodes []string
	err := c.AutonityContractCall(state, header, "getCommitteeEnodes", &returnedEnodes)
	if err != nil {
		return nil, err
	}
	if asACN {
		return types.NewACNNodes(returnedEnodes), nil
	}
	return types.NewNodes(returnedEnodes, false), nil
}

func (c *AutonityContract) callGetCommittee(state vm.StateDB, header *types.Header) ([]types.CommitteeMember, error) {
	var committee types.Committee
	if err := c.AutonityContractCall(state, header, "getCommittee", &committee); err != nil {
		return nil, err
	}

	if err := committee.Enrich(); err != nil {
		panic("Committee member has invalid consensus key: " + err.Error()) //nolint
	}

	return committee, nil
}

func (c *AutonityContract) callGetMinimumBaseFee(state vm.StateDB, header *types.Header) (uint64, error) {
	minBaseFee := new(big.Int)
	err := c.AutonityContractCall(state, header, "getMinimumBaseFee", &minBaseFee)
	if err != nil {
		return 0, err
	}
	return minBaseFee.Uint64(), nil
}

func (c *AutonityContract) callGetEpochPeriod(state vm.StateDB, header *types.Header) (*big.Int, error) {
	epochPeriod := new(big.Int)
	err := c.AutonityContractCall(state, header, "getEpochPeriod", &epochPeriod)
	if err != nil {
		return nil, err
	}
	return epochPeriod, nil
}

func (c *AutonityContract) callFinalize(state vm.StateDB, header *types.Header) (bool, types.Committee, error) {
	var updateReady bool
	var committee types.Committee
	if err := c.AutonityContractCall(state, header, "finalize", &[]interface{}{&updateReady, &committee}); err != nil {
		return false, nil, err
	}

	if err := committee.Enrich(); err != nil {
		panic("Committee member has invalid consensus key: " + err.Error())
	}

	return updateReady, committee, nil
}

func (c *AutonityContract) callRetrieveContract(state vm.StateDB, header *types.Header) ([]byte, string, error) {
	var bytecode []byte
	var abi string
	if err := c.AutonityContractCall(state, header, "getNewContract", &[]interface{}{&bytecode, &abi}); err != nil {
		return nil, "", err
	}
	return bytecode, abi, nil
}

// callGetValidatorEnodes returns the enodes of all the validators of the contract, in the committee or not.
func (c *AutonityContract) callGetValidatorEnodes(state vm.StateDB, header *types.Header) (*types.Nodes, error) {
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
func (c *AutonityContract) callComputeCommittee(statedb vm.StateDB, header *types.Header, contractABI string) error {
	newABI, err := abi.JSON(strings.NewReader(contractABI))
	if err != nil {
		return err
	}
	input, err := newABI.Pack("computeCommittee")
	if err != nil {
		return err
	}
	evm := c.evmProvider(header, params.DeployerAddress, statedb)
	if _, _, vmerr := evm.Call(vm.AccountRef(params.DeployerAddress), params.AutonityContractAddress, input, uint64(math.MaxUint64), new(big.Int), false); vmerr != nil {
		log.Error("Error Autonity Contract", "function", "computeCommittee", "err", vmerr)
		return vmerr
	}
	return nil
}

// Validator reads a validator of the contract at the state of a header.
func (c *AutonityContract) Validator(state vm.StateDB, header *types.Header, address common.Address) (AutonityValidator, error) {
	var validator AutonityValidator
	err := c.AutonityContractCall(state, header, "getValidator", &validator, address)
	return validator, err
}
