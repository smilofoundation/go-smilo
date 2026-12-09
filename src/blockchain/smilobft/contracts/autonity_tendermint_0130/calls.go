package autonity_tendermint_0130

import (
	"errors"
	"fmt"
	stdmath "math"
	"math/big"
	"reflect"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/metrics"
	"github.com/holiman/uint256"
	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0130/bindings"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/params/generated"
)

var (
	// Autonity's instant gauges, which go-smilo's metrics package does not have: no-ops.
	finalizeGas      gauge
	epochFinalizeGas gauge
)

type gauge struct{}

func (gauge) Add(int64) {}

type raw []byte

func (c *evmContract) replaceAutonityBytecode(header *types.Header, statedb vm.StateDB, bytecode []byte) error {
	evm := c.evmProvider(header, params.DeployerAddress, statedb)
	_, _, _, vmerr := evm.Replace(vm.AccountRef(params.DeployerAddress), bytecode, params.AutonityContractAddress)
	if vmerr != nil {
		log.Error("replaceAutonityBytecode evm.Create", "err", vmerr)
		return vmerr
	}
	return nil
}

type errorWithRevertReason struct {
	error
	reason string
}

func (e *errorWithRevertReason) Error() string {
	return e.error.Error() + ": " + e.reason
}

func newErrorWithRevertReason(err error, ret []byte) error {
	if err == nil || !errors.Is(err, vm.ErrExecutionReverted) {
		return err
	}
	reason, unpackErr := abi.UnpackRevert(ret)
	if unpackErr != nil {
		return err // if we cannot unpack the revert reason, return the original error unmodified
	}
	return &errorWithRevertReason{err, reason}
}

// *
// Exposed package functions
// *

// AutonityContractCall calls the specified function of the autonity contract
// with the given args, and returns the output unpacked into the result
// interface.
// It returns the gas used for the call
//
//revive:disable:exported - Autonity is one of the contracts, so repetitive naming here is justified
func AutonityContractCall(autonityAbi *abi.ABI, evm *vm.EVM, function string, result interface{}, args ...interface{}) (uint64, error) {
	packedArgs, err := autonityAbi.Pack(function, args...)
	if err != nil {
		return 0, err
	}
	ret, usedGas, err := evm.Call(
		vm.AccountRef(params.DeployerAddress),
		params.AutonityContractAddress,
		packedArgs,
		stdmath.MaxUint64,
		new(uint256.Int),
		false,
	)
	if err != nil {
		return usedGas, newErrorWithRevertReason(err, ret)
	}
	// if result's type is "raw" then bypass unpacking
	if reflect.TypeOf(result) == reflect.TypeOf(&raw{}) {
		rawPtr := result.(*raw)
		*rawPtr = ret
		return usedGas, nil
	}
	if err := autonityAbi.Unpack(result, function, ret); err != nil {
		log.Error("Could not unpack returned value, try the raw value method", "function", function)
		return usedGas, err
	}

	return usedGas, nil
}

func CallGetCommittee(evm *vm.EVM) (*types.Committee, error) {
	var committeeMembers []types.CommitteeMember
	if _, err := AutonityContractCall(&generated.AutonityAbi, evm, "getCommittee", &committeeMembers); err != nil {
		return nil, err
	}
	committee := &types.Committee{}
	committee.Members = committeeMembers
	if err := committee.Enrich(); err != nil {
		panic("Committee member has invalid consensus key: " + err.Error()) //nolint
	}
	return committee, nil
}

func (c *AutonityContract) CallGetCommitteeEnodes(state vm.StateDB, header *types.Header, asACN bool) (*types.Nodes, error) {
	var returnedEnodes []string
	_, err := AutonityContractCall(c.contractABI, c.evmProvider(header, params.DeployerAddress, state), "getCommitteeEnodes", &returnedEnodes)
	if err != nil {
		return nil, err
	}
	// go-smilo: the second parameter of types.NewNodes is the network permissioning, the endpoint of the consensus
	// network (ACN) has its own parser
	if asACN {
		return types.NewACNNodes(returnedEnodes), nil
	}
	return types.NewNodes(returnedEnodes, false), nil
}

func (c *AutonityContract) CallGetConfig(state vm.StateDB, header *types.Header) (*bindings.IAutonityConfig, error) {
	var config bindings.IAutonityConfig
	_, err := AutonityContractCall(
		c.contractABI,
		c.evmProvider(header, params.DeployerAddress, state),
		"getConfig",
		&config,
	)
	return &config, err
}

func (c *AutonityContract) CallGetClientConfig(state vm.StateDB, header *types.Header) (*types.ContractsConfig, error) {
	var output raw
	if _, err := AutonityContractCall(
		c.contractABI,
		c.evmProvider(header, params.DeployerAddress, state),
		"getClientConfig",
		&output,
	); err != nil {
		return nil, err
	}

	data, err := unpackValues(c.contractABI, "getClientConfig", output)
	if err != nil {
		return nil, err
	}

	result := abi.ConvertType(data[0], new(bindings.IAutonityClientAwareConfig)).(*bindings.IAutonityClientAwareConfig)

	return &types.ContractsConfig{
		EpochPeriod:         result.EpochPeriod,
		BlockPeriod:         result.BlockPeriod,
		GasLimit:            result.GasLimit,
		ClusteringThreshold: result.ClusteringThreshold,
		Accountability: types.AccountabilityParams{
			Range:       result.Accountability.Range,
			Delta:       result.Accountability.Delta,
			GracePeriod: result.Accountability.GracePeriod,
		},
		Eip1559: types.Eip1559Params{
			MinBaseFee:               result.Eip1559.MinBaseFee,
			BaseFeeChangeDenominator: result.Eip1559.BaseFeeChangeDenominator,
			ElasticityMultiplier:     result.Eip1559.ElasticityMultiplier,
			GasLimitBoundDivisor:     result.Eip1559.GasLimitBoundDivisor,
		},
	}, nil
}

func (c *AutonityContract) CallGetEpochID(state vm.StateDB, header *types.Header) (*big.Int, error) {
	epochID := new(big.Int)
	_, err := AutonityContractCall(
		c.contractABI,
		c.evmProvider(header, params.DeployerAddress, state),
		"getEpochID",
		&epochID,
	)
	if err != nil {
		return nil, err
	}
	return epochID, nil
}

// CallEpochByHeight get the epoch by height.
func (c *AutonityContract) CallEpochByHeight(state vm.StateDB, header *types.Header, height *big.Int) (*types.EpochInfo, error) {
	var output raw
	if _, err := AutonityContractCall(
		c.contractABI,
		c.evmProvider(header, params.DeployerAddress, state),
		"getEpochByHeight",
		&output,
		height,
	); err != nil {
		return nil, err
	}

	data, err := unpackValues(c.contractABI, "getEpochByHeight", output)
	if err != nil {
		return nil, err
	}

	info := *abi.ConvertType(data[0], new(bindings.IAutonityEpochInfo)).(*bindings.IAutonityEpochInfo)

	committee := &types.Committee{}
	for _, member := range info.Committee {
		committee.Members = append(committee.Members, types.CommitteeMember{
			Address:           member.Addr,
			VotingPower:       member.VotingPower,
			ConsensusKeyBytes: member.ConsensusKey,
		})
	}
	if err := committee.Enrich(); err != nil {
		panic("Committee member has invalid consensus key: " + err.Error()) //nolint
	}

	epochInfo := &types.EpochInfo{
		Epoch: types.Epoch{
			Committee:          committee,
			PreviousEpochBlock: info.PreviousEpochBlock,
			NextEpochBlock:     info.NextEpochBlock,
			OmissionDelta:      info.OmissionDelta,
			Eip1559: &types.Eip1559Params{
				MinBaseFee:               info.Eip1559.MinBaseFee,
				BaseFeeChangeDenominator: info.Eip1559.BaseFeeChangeDenominator,
				ElasticityMultiplier:     info.Eip1559.ElasticityMultiplier,
				GasLimitBoundDivisor:     info.Eip1559.GasLimitBoundDivisor,
			},
		},
		EpochBlock: info.EpochBlock,
	}

	return epochInfo, nil
}

// *
// Internal package functions
// *

func (c *AutonityContract) callFinalize(state vm.StateDB, header *types.Header) (bool, *types.Epoch, *types.ContractsConfig, error) {
	var output raw

	usedGas, err := AutonityContractCall(
		c.contractABI,
		c.evmProvider(header, params.DeployerAddress, state),
		"finalize",
		&output,
	)
	if err != nil {
		return false, nil, nil, fmt.Errorf("call finalize failed: %w", err)
	}

	unpackedOutput, err := unpackValues(c.contractABI, "finalize", output)
	if err != nil {
		return false, nil, nil, fmt.Errorf("unpacking raw finalize output failed: %w", err)
	}

	result := *abi.ConvertType(unpackedOutput[0], new(bindings.AutonityFinalizeResult)).(*bindings.AutonityFinalizeResult)

	recordFinalizeGasUsage(result.EpochEnded, header.Number.Uint64(), int64(usedGas))

	contractsConfig := &types.ContractsConfig{
		EpochPeriod:         result.Config.EpochPeriod,
		BlockPeriod:         result.Config.BlockPeriod,
		GasLimit:            result.Config.GasLimit,
		ClusteringThreshold: result.Config.ClusteringThreshold,
		Accountability: types.AccountabilityParams{
			Range:       result.Config.Accountability.Range,
			Delta:       result.Config.Accountability.Delta,
			GracePeriod: result.Config.Accountability.GracePeriod,
		},
		Eip1559: types.Eip1559Params{
			MinBaseFee:               result.Config.Eip1559.MinBaseFee,
			BaseFeeChangeDenominator: result.Config.Eip1559.BaseFeeChangeDenominator,
			ElasticityMultiplier:     result.Config.Eip1559.ElasticityMultiplier,
			GasLimitBoundDivisor:     result.Config.Eip1559.GasLimitBoundDivisor,
		},
	}

	if !result.EpochEnded {
		return result.ContractUpgradeReady, nil, contractsConfig, nil
	}

	// convert committee from bindings type to internal type
	committee := &types.Committee{}
	committee.Members = make([]types.CommitteeMember, len(result.Epoch.Committee))
	for i, member := range result.Epoch.Committee {
		committee.Members[i] = types.CommitteeMember{
			Address:           member.Addr,
			VotingPower:       member.VotingPower,
			ConsensusKeyBytes: member.ConsensusKey,
		}
	}
	if err := committee.Enrich(); err != nil {
		panic("Committee member has invalid consensus key: " + err.Error())
	}

	epoch := &types.Epoch{
		PreviousEpochBlock: result.Epoch.PreviousEpochBlock,
		NextEpochBlock:     result.Epoch.NextEpochBlock,
		Committee:          committee,
		OmissionDelta:      result.Epoch.OmissionDelta,
		Eip1559: &types.Eip1559Params{
			MinBaseFee:               result.Epoch.Eip1559.MinBaseFee,
			BaseFeeChangeDenominator: result.Epoch.Eip1559.BaseFeeChangeDenominator,
			ElasticityMultiplier:     result.Epoch.Eip1559.ElasticityMultiplier,
			GasLimitBoundDivisor:     result.Epoch.Eip1559.GasLimitBoundDivisor,
		},
	}

	return result.ContractUpgradeReady, epoch, contractsConfig, nil
}

func (c *AutonityContract) callRetrieveContract(state vm.StateDB, header *types.Header) ([]byte, string, error) {
	var bytecode []byte
	var updateAbi string
	if _, err := AutonityContractCall(
		c.contractABI,
		c.evmProvider(header, params.DeployerAddress, state),
		"getNewContract",
		&[]interface{}{&bytecode, &updateAbi},
	); err != nil {
		return nil, "", err
	}
	return bytecode, updateAbi, nil
}

func recordFinalizeGasUsage(isEpochHeader bool, number uint64, usedGas int64) {
	if isEpochHeader {
		log.Debug("gas used to finalize epoch block", "number", number, "usedGas", usedGas)
		if metrics.Enabled() {
			epochFinalizeGas.Add(usedGas)
		}
	} else {
		log.Debug("gas used to finalize block", "number", number, "usedGas", usedGas)
		if metrics.Enabled() {
			finalizeGas.Add(usedGas)
		}
	}
}

// unpackValues unpacks the output of a function into its values (upstream's abi.Unpack(name, data)).
func unpackValues(contractABI *abi.ABI, name string, data []byte) ([]interface{}, error) {
	method, ok := contractABI.Methods[name]
	if !ok {
		return nil, fmt.Errorf("abi: no method with name %q", name)
	}
	return method.Outputs.UnpackValues(data)
}

// ValidatorEnodes gives the enodes of the validators (the whole set, not only the committee: a validator outside of
// the committee has to stay connected to follow the chain). go-smilo's network permissioning (--permissioned) takes
// them as its whitelist; Autonity 0.10.1 removed the permissioning, go-smilo keeps it.
func (c *AutonityContract) ValidatorEnodes(db vm.StateDB, header *types.Header) (*types.Nodes, error) {
	var addresses []common.Address
	if err := c.autonityCall(db, header, "getValidators", &addresses); err != nil {
		return nil, err
	}
	enodes := make([]string, 0, len(addresses))
	for _, address := range addresses {
		var validator bindings.IAutonityValidator
		if err := c.autonityCall(db, header, "getValidator", &validator, address); err != nil {
			return nil, err
		}
		if validator.Enode != "" {
			enodes = append(enodes, validator.Enode)
		}
	}
	return types.NewNodes(enodes, false), nil
}

// autonityCall calls a view function of the Autonity contract of the chain at the state of a header.
func (c *AutonityContract) autonityCall(state vm.StateDB, header *types.Header, function string, result interface{}, args ...interface{}) error {
	_, err := AutonityContractCall(c.contractABI, c.evmProvider(header, params.DeployerAddress, state), function, result, args...)
	return err
}
