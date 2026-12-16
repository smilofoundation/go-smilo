package core

import (
	"errors"
	"fmt"
	"math/big"
	"sync"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/draw"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb/ledger"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// usesZBFT reports whether the genesis block has the staking and the committee of a ZBFT chain: the stakers of the config,
// with no contract in the state.
func (g *Genesis) usesZBFT() bool {
	return g.Config != nil && g.Config.ZBFT != nil
}

// ZBFTStakingParams are the parameters of the native staking of a chain.
func ZBFTStakingParams(config *params.ChainConfig) *staking.Params {
	return staking.ParamsOf(config.ChainID, config.ZBFT)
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
		regs[i] = staking.Register{Address: s.Address, Seats: s.Seats, Key: s.ConsensusKey, POP: s.POP}
		total.Add(total, new(big.Int).Mul(new(big.Int).SetUint64(s.Seats), cfg.SeatSize))
	}
	if err := staking.InitGenesis(statedb, p, regs); err != nil {
		return err
	}
	if cfg.Terms() {
		staking.InitSeeds(statedb, p)
		for _, s := range cfg.Stakers {
			keys := make([]staking.TermKeyInput, len(s.TermKeys))
			for i, k := range s.TermKeys {
				keys[i] = staking.TermKeyInput{Seal: k.Seal, BLS: k.BLS, POP: k.POP, SealSig: k.SealSig}
			}
			if err := staking.InitGenesisTermKeys(statedb, p, s.Address, keys); err != nil {
				return fmt.Errorf("the term keys of %s: %w", s.Address.Hex(), err)
			}
		}
	}
	if cfg.StageBOn() {
		// a block must be able to hold an anonymous operation: with a gas limit below the dearest one the chain could never include a
		// registration (the lanes of the config are caps, the gas limit is what bounds a block: docs/zbft-stage-b.md, the carrier)
		limit := g.GasLimit
		if limit == 0 {
			limit = params.GenesisGasLimit
		}
		if need := vm.StageBMinBlockGas(); limit < need {
			return fmt.Errorf("zbft: the gas limit of the genesis (%d) cannot hold one anonymous operation of stage B (%d)", limit, need)
		}
		// stage B: the seats are notes (and the keys of the term 0 their keys): the ledger writes them and says how much coin they hold
		notes, err := ledger.InitGenesis(statedb, p)
		if err != nil {
			return fmt.Errorf("zbft: the notes of the genesis: %w", err)
		}
		total.Add(total, notes)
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

// ZBFTCommitteeOf is the committee of the epoch which starts at `nextBlock`, from the staking state: the stakers (one vote for each
// seat) on a chain without terms, the keys registered for the term of that block on a chain with terms (one vote each, in the order of
// their registration, the first MaxCommitteeSize of them). On a stage B chain a term after the first has a committee only if its rotation
// was accepted (staking.ErrRotationRefused, staking.ErrRotationUndecided otherwise: the chain stops). nil if the staking has no
// committee which a BFT network can run.
func ZBFTCommitteeOf(db staking.StateDB, config *params.ChainConfig, nextBlock uint64) (*types.Committee, error) {
	p := ZBFTStakingParams(config)
	if !config.ZBFT.Terms() {
		members := staking.Committee(db, p)
		if !(len(members) == 1 || len(members) >= 4) {
			return nil, fmt.Errorf("zbft: the staking has %d members, a BFT network needs one or at least four", len(members))
		}
		return ZBFTCommitteeFromMembers(members)
	}
	term := p.TermOf(nextBlock)
	if p.StageB && term > 0 {
		// stage B: the keys of the term are registered by proofs about notes, and the chain rotates to them only if the rotation was
		// accepted at the close of the registration (docs/zbft-stage-b.md, Rotation): a quorum of the live seats registered, or a recovery
		// fork named the keys. Else the term has no committee and the chain stops (the caller returns this error as the error of the block).
		switch staking.RotationOf(db, term) {
		case staking.RotationAccepted:
		case staking.RotationRefused:
			return nil, fmt.Errorf("zbft: the term %d: %w", term, staking.ErrRotationRefused)
		default:
			return nil, fmt.Errorf("zbft: the term %d: %w", term, staking.ErrRotationUndecided)
		}
	}
	keys := staking.TermKeys(db, term)
	if p.StageB {
		keys = staking.CommitteeKeys(db, term) // the keys a recovery fork named for the term, when it did
	}
	// a key proved guilty of an equivocation, and the keys of a jailed staker, are out of the committee from here on; if that would leave
	// a committee which a BFT chain cannot have, the chain keeps going with all of them (a penalty is a debt anyway)
	var clean []staking.TermKey
	for _, k := range keys {
		if !staking.Guilty(db, k.Seal) && !staking.Jailed(db, k.Staker, term) {
			clean = append(clean, k)
		}
	}
	if len(clean) == 1 || len(clean) >= 4 {
		keys = clean
	}
	// the committee of the epoch is drawn from the keys of the term by the seed of the epoch (two epochs old): by tickets, so a key
	// which is added or removed changes at most one place
	if p.MaxCommitteeSize > 0 && len(keys) > p.MaxCommitteeSize {
		seed, ok := staking.SeedOf(db, p.EpochOf(nextBlock))
		if !ok {
			return nil, fmt.Errorf("zbft: no seed for the epoch %d", p.EpochOf(nextBlock))
		}
		bls := make([][]byte, len(keys))
		for i, k := range keys {
			bls[i] = k.BLS
		}
		chosen, err := draw.Select(seed, bls, p.MaxCommitteeSize)
		if err != nil {
			return nil, fmt.Errorf("zbft: the draw: %w", err)
		}
		drawn := make([]staking.TermKey, len(chosen))
		for i, idx := range chosen {
			drawn[i] = keys[idx]
		}
		keys = drawn
	}
	if !(len(keys) == 1 || len(keys) >= 4) {
		return nil, fmt.Errorf("zbft: the term has %d keys, a BFT network needs one or at least four", len(keys))
	}
	list := make([]types.CommitteeMember, len(keys))
	for i, k := range keys {
		list[i] = types.CommitteeMember{Address: k.Seal, VotingPower: big.NewInt(1), ConsensusKeyBytes: append([]byte(nil), k.BLS...)}
	}
	committee := &types.Committee{Members: list}
	if err := committee.Enrich(); err != nil {
		return nil, fmt.Errorf("zbft: the committee is not valid: %w", err)
	}
	return committee, nil
}

// recoveryCommittees keeps the committee of each recovery fork (by its members, addresses and keys: two forks with the same members have
// the same committee, and a fork which is changed in place has another key): the keys of a committee are decoded (a decompression and a check of the subgroup for each) once, not at each lookup of
// an epoch, which a node in the epoch of a recovery makes for every block, header and message.
var recoveryCommittees sync.Map // string (members of the fork) -> *types.Committee

// ZBFTRecoveryCommittee is the committee of a recovery fork: a copy, which the caller can change.
func ZBFTRecoveryCommittee(f *params.ZBFTRecoveryFork) (*types.Committee, error) {
	var id []byte
	for _, m := range f.Members {
		id = append(id, m.Address.Bytes()...)
		id = append(id, byte(len(m.ConsensusKey)))
		id = append(id, m.ConsensusKey...)
	}
	if c, ok := recoveryCommittees.Load(string(id)); ok {
		return c.(*types.Committee).Copy(), nil
	}
	list := make([]types.CommitteeMember, len(f.Members))
	for i, m := range f.Members {
		list[i] = types.CommitteeMember{Address: m.Address, VotingPower: big.NewInt(1), ConsensusKeyBytes: append([]byte(nil), m.ConsensusKey...)}
	}
	committee := &types.Committee{Members: list}
	if err := committee.Enrich(); err != nil {
		return nil, fmt.Errorf("zbft: the committee of the recovery at %d is not valid: %w", f.Block, err)
	}
	recoveryCommittees.Store(string(id), committee.Copy())
	return committee, nil
}

// ZBFTRecoveryEpoch applies the recovery forks of the config to the epoch which holds the height: from the block of a fork to the end of
// its epoch the committee is the one of the fork. The epoch comes back as it is when no fork holds the height, and as a copy otherwise.
// One place for the lookup of a height (HeaderChain.EpochByHeight) and for the verification of a batch of headers, which follows the
// epochs of the headers and so would otherwise check the blocks of a recovery against the committee which is gone.
func ZBFTRecoveryEpoch(config *params.ChainConfig, info *types.EpochInfo, height uint64) (*types.EpochInfo, error) {
	if config == nil || config.ZBFT == nil || len(config.ZBFT.RecoveryForks) == 0 || info == nil || info.EpochBlock == nil {
		return info, nil
	}
	f := config.ZBFT.RecoveryAt(height, info.EpochBlock.Uint64())
	if f == nil {
		return info, nil
	}
	committee, err := ZBFTRecoveryCommittee(f)
	if err != nil {
		return nil, err
	}
	out := &types.EpochInfo{Epoch: *info.Epoch.Copy(), EpochBlock: new(big.Int).Set(info.EpochBlock)}
	out.Committee = committee
	return out, nil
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
