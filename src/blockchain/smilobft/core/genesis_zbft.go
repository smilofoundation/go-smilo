package core

import (
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// usesZBFT reports whether the genesis block has the committee of a ZBFT chain: the members of the config, with no
// contract in the state.
func (g *Genesis) usesZBFT() bool {
	return g.Config != nil && g.Config.ZBFT != nil
}

// ZBFTEpoch is the epoch of the genesis block of a ZBFT chain: the committee of the config (each member has one
// seat, so one vote), the first epoch ending after the epoch period, and the parameters of the fees.
func ZBFTEpoch(cfg *params.ZBFTConfig) (*types.Epoch, error) {
	if err := cfg.Check(); err != nil {
		return nil, err
	}
	members := make([]types.CommitteeMember, len(cfg.Committee))
	for i, m := range cfg.Committee {
		members[i] = types.CommitteeMember{
			Address:           m.Address,
			VotingPower:       big.NewInt(1),
			ConsensusKeyBytes: append([]byte(nil), m.ConsensusKey...),
		}
	}
	types.SortCommitteeMembers(members)
	committee := &types.Committee{Members: members}
	if err := committee.Enrich(); err != nil {
		return nil, fmt.Errorf("zbft: the committee of the genesis is not valid: %w", err)
	}
	period := cfg.EpochPeriod
	if period == 0 {
		period = DefaultZBFTEpochPeriod
	}
	return &types.Epoch{
		Committee:          committee,
		PreviousEpochBlock: common.Big0,
		NextEpochBlock:     new(big.Int).SetUint64(period),
		OmissionDelta:      new(big.Int).SetUint64(params.DefaultOmissionAccountabilityConfig.Delta),
		Eip1559:            zbftEip1559(),
	}, nil
}

// DefaultZBFTEpochPeriod is the number of blocks of an epoch when the config has none.
const DefaultZBFTEpochPeriod = 1800

func zbftEip1559() *types.Eip1559Params {
	return &types.Eip1559Params{
		MinBaseFee:               new(big.Int),
		BaseFeeChangeDenominator: new(big.Int).SetUint64(params.DefaultBaseFeeChangeDenominator),
		ElasticityMultiplier:     new(big.Int).SetUint64(params.DefaultElasticityMultiplier),
		GasLimitBoundDivisor:     new(big.Int).SetUint64(params.DefaultGasLimitBoundDivisor),
	}
}

// ZBFTContractsConfig is what the Autonity contract answers to getClientConfig on a Tendermint chain, written by the node
// for a ZBFT chain: the epoch and block periods, the gas limit, the parameters of the fees and of the accountability.
func ZBFTContractsConfig(cfg *params.ZBFTConfig, gasLimit uint64) *types.ContractsConfig {
	period, block := cfg.EpochPeriod, cfg.BlockPeriod
	if period == 0 {
		period = DefaultZBFTEpochPeriod
	}
	if block == 0 {
		block = 1
	}
	acc := params.DefaultAccountabilityConfig
	return &types.ContractsConfig{
		EpochPeriod:         new(big.Int).SetUint64(period),
		BlockPeriod:         new(big.Int).SetUint64(block),
		GasLimit:            new(big.Int).SetUint64(gasLimit),
		ClusteringThreshold: new(big.Int).SetUint64(params.DefaultClusteringThreshold),
		Accountability: types.AccountabilityParams{
			Range:       new(big.Int).SetUint64(acc.Range),
			Delta:       new(big.Int).SetUint64(acc.Delta),
			GracePeriod: new(big.Int),
		},
		Eip1559: *zbftEip1559(),
	}
}
