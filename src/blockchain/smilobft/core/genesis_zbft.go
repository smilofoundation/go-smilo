package core

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// usesZBFT reports whether the genesis block has the staking and the committee of a ZBFT chain: the stakers of the config,
// with no contract in the state.
func (g *Genesis) usesZBFT() bool {
	return g.Config != nil && g.Config.ZBFT != nil
}

// ZBFTStakingParams are the parameters of the native staking of a chain.
func ZBFTStakingParams(config *params.ChainConfig) *staking.Params {
	return &staking.Params{ChainID: config.ChainID, SeatSize: config.ZBFT.SeatSize, UnbondingPeriod: config.ZBFT.UnbondingPeriod, MaxCommitteeSize: config.ZBFT.MaxCommittee(), NoEnode: config.ZBFT.EngineTransport()}
}

// initZBFTStaking writes the stakers of the genesis into the state of the staking account and gives the account the coin of
// their seats (the initial stake: it is not taken from an account). The alloc of the genesis must not give coin to the account.
func (g *Genesis) initZBFTStaking(statedb *state.StateDB) error {
	cfg := g.Config.ZBFT
	if acct, ok := g.Alloc[staking.Address]; ok && (acct.Balance != nil && acct.Balance.Sign() != 0 || len(acct.Storage) != 0 || len(acct.Code) != 0) {
		return errors.New("zbft: the alloc of the genesis gives something to the staking account: its coin is the seats of the stakers")
	}
	p := ZBFTStakingParams(g.Config)
	regs := make([]staking.Register, len(cfg.Stakers))
	total := new(big.Int)
	for i, s := range cfg.Stakers {
		regs[i] = staking.Register{Address: s.Address, Seats: s.Seats, Key: s.ConsensusKey, POP: s.POP, Enode: s.Enode}
		total.Add(total, new(big.Int).Mul(new(big.Int).SetUint64(s.Seats), cfg.SeatSize))
	}
	if err := staking.InitGenesis(statedb, p, regs); err != nil {
		return err
	}
	coin, overflow := uint256.FromBig(total)
	if overflow {
		return errors.New("zbft: the stake of the genesis does not fit 256 bits")
	}
	statedb.AddBalance(staking.Address, coin, big.NewInt(0), tracing.BalanceIncreaseGenesisBalance)
	return nil
}

// ZBFTCommitteeFromMembers is the committee of an epoch from the stakers: one vote for each seat, in the order of the
// staking. It fails if a key is not a BLS key.
func ZBFTCommitteeFromMembers(members []staking.Member) (*types.Committee, error) {
	list := make([]types.CommitteeMember, len(members))
	for i, m := range members {
		list[i] = types.CommitteeMember{Address: m.Address, VotingPower: new(big.Int).SetUint64(m.Seats), ConsensusKeyBytes: append([]byte(nil), m.Key...)}
	}
	committee := &types.Committee{Members: list}
	if err := committee.Enrich(); err != nil {
		return nil, fmt.Errorf("zbft: the committee is not valid: %w", err)
	}
	return committee, nil
}

// ZBFTEpoch is the epoch of the genesis block of a ZBFT chain: the committee of the stakers, the first epoch ending after
// the epoch period, and the parameters of the fees.
func ZBFTEpoch(cfg *params.ZBFTConfig, committee *types.Committee) *types.Epoch {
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
	}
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
