package backend

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/router"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb/ledger"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// What the Autonity contract does for Tendermint chains (ends an epoch, makes the committee, tells the config) is done here
// in Go for a ZBFT chain, from the state of the staking account (consensus/zbft/staking), with no contract and no receipt.

// SetConfig gives the engine the config of the chain: the parameters of the staking and the length of the epoch.
func (sb *Backend) SetConfig(cfg *params.ZBFTConfig) error {
	if cfg == nil {
		return errors.New("zbft: no config")
	}
	sb.zbft = cfg
	// the same condition as staking.Params.MeasureOn (the blockchain is not set yet when the config is given)
	on := cfg.Terms() && (cfg.RewardShareBps > 0 || cfg.SilentBps > 0)
	rules := cfg.RulesOn()
	if (on || rules) && sb.MsgStore != nil {
		sb.MsgStore.SetCommitteeProvider(sb) // the size of the committee of a height, for the store of its messages
	}
	if rules && sb.MsgStore != nil {
		// a member can make many aggregates of its one vote: a round keeps a bounded number of messages
		sb.MsgStore.SetRoundLimit(6*cfg.MaxCommittee() + 64)
	}
	sb.measure.Store(on)
	sb.rules.Store(rules)
	if f, ok := sb.router.(interface{ SetFanout(k int) }); ok {
		f.SetFanout(router.DefaultFanout)
		sb.relayOnce.Do(func() {
			go sb.offerLoop(sb.relayStop)
			go sb.evidenceLoop(sb.relayStop)
			if rules {
				go sb.rulesLoop(sb.relayStop)
			}
			if sb.zbft.Terms() {
				go sb.beaconLoop(sb.relayStop)
			}
		})
	}
	return nil
}

// stakingParams are the parameters of the staking of the chain.
func (sb *Backend) stakingParams() *staking.Params {
	return core.ZBFTStakingParams(sb.blockchain.Config())
}

func (sb *Backend) epochPeriod() uint64 {
	if sb.zbft != nil && sb.zbft.EpochPeriod != 0 {
		return sb.zbft.EpochPeriod
	}
	return core.DefaultZBFTEpochPeriod
}

// applyPayouts moves the coin which the end of a block returns from the staking account (staking.Payout). The counters were settled when
// the payout was decided and cover it: a payout is capped by the balance only so that a state which broke that cannot halt the chain (what
// the account does not hold is not paid).
func applyPayouts(db *state.StateDB, number *big.Int, payouts []staking.Payout) {
	for _, py := range payouts {
		amount, overflow := uint256.FromBig(py.Amount)
		if overflow {
			continue
		}
		if have := db.GetBalance(staking.Address); have.Lt(amount) {
			amount = have
		}
		if amount.IsZero() {
			continue
		}
		core.Transfer(db, staking.Address, py.To, amount, number)
	}
}

// finalizeNative ends the block, on the state after its transactions: the epoch of the next blocks if this one is the last of
// its epoch, and the config of the chain, which every block gives. The committee of the next epoch is the one of the
// staking; it can not fail: if the staking gives no committee which a BFT network can run (it is checked when a staker
// unbonds, so this is a safety net) or a key which does not decode, the committee stays the one of the epoch before.
func (sb *Backend) finalizeNative(header *types.Header, db *state.StateDB) (*types.Epoch, *types.ContractsConfig, error) {
	if sb.zbft == nil {
		return nil, nil, errors.New("zbft: the engine has no config of the chain")
	}
	n := header.Number.Uint64()
	cfg := core.ZBFTContractsConfig(sb.zbft, sb.blockchain.Genesis().GasLimit())
	info, err := sb.blockchain.EpochByHeight(n)
	if err != nil {
		return nil, nil, fmt.Errorf("the epoch of the height %d: %w", n, err)
	}
	sp := sb.stakingParams()
	if f := sb.zbft.RecoveryAtBlock(n); f != nil {
		// the social recovery starts here: the stakers it lists are out of the committee of the terms to come
		for _, staker := range f.Eject {
			staking.Eject(db, staker, sp.TermOf(n)+uint64(sp.JailTerms))
		}
		if sb.zbft.Terms() {
			// the reveals of the committee which is gone are cleared, and no member of the fork is fined for a window which closed before it
			staking.StartRecovery(db, sp, sp.EpochOf(n))
		}
		if sp.MeasureOn() && n > 1 {
			// what the blocks of the epoch before the fork measured is dropped (the committee which they measured is gone, and the
			// epoch is not folded): the count of the epoch and the pending misses of the committee before the fork
			if before, err := sb.blockchain.EpochByHeight(n - 1); err == nil {
				seals := make([]common.Address, len(before.Epoch.Committee.Members))
				for i := range before.Epoch.Committee.Members {
					seals[i] = before.Epoch.Committee.Members[i].Address
				}
				staking.DiscardMeasurement(db, sp, seals)
			} else {
				return nil, nil, fmt.Errorf("the epoch of the block before the fork %d: %w", n, err)
			}
		}
		if sp.StageB {
			// a stage B fork names the keys of the term which holds the block after it; one which cannot name them makes the block invalid
			if err := nameForkKeys(db, sp, f, n); err != nil {
				return nil, nil, fmt.Errorf("the recovery fork at the block %d: %w", n, err)
			}
		}
	}
	var members []staking.BeaconMember
	if sb.zbft.Terms() {
		// the keys of the terms whose evidence window is closed are deleted, a chunk in a block (nothing is read of them any more)
		staking.PruneKeys(db, sp, n)
		// a stage B chain settles the term whose evidence window closed into its verdict list, a chunk in a block (it can only fail on a
		// state the rules forbid: the block is then not valid)
		if err := staking.SettleStageB(db, sp, n); err != nil {
			return nil, nil, fmt.Errorf("the settlement of the block %d: %w", n, err)
		}
		members = beaconMembers(info.Epoch.Committee)
		// the reveal which the block carries is checked and kept: the block is invalid with a reveal out of its window, a second reveal
		// of a member, or a signature which is not the member's
		if header.Reveal != nil {
			epoch := sp.EpochOf(n)
			if err := staking.CheckReveal(db, sp, epoch, n, header.Reveal.Index, header.Reveal.Sig, members); err != nil {
				return nil, nil, fmt.Errorf("the reveal of the block %d: %w", n, err)
			}
			staking.RecordReveal(db, epoch, header.Reveal.Index, header.Reveal.Sig)
		}
	}
	// the participation of the keys: the proof of the block says which members of the committee precommitted for the block delta back.
	// An epoch with a recovery fork is not measured (its committee is not one for the whole epoch).
	// The blocks of the epoch before the fork are measured and the blocks from it on are not: the rule for a block looks at the forks up to that block,
	// never at one which comes later in the epoch, or a node which syncs with a fork in its config would execute the blocks before the fork
	// otherwise than the nodes which made them (the config of a fork above the head is free to change). The epoch of a fork is not folded
	// (its committee is not one for the whole epoch).
	measure := sp.MeasureOn() && sb.zbft.RecoveryAt(n, info.EpochBlock.Uint64()) == nil
	var seals []common.Address
	if measure {
		seals = make([]common.Address, len(info.Epoch.Committee.Members))
		for i := range info.Epoch.Committee.Members {
			seals[i] = info.Epoch.Committee.Members[i].Address
		}
		if ap := header.ActivityProof; ap != nil && ap.Signers != nil && ap.Signers.Bitmap != nil {
			// IsSet, not Contains: the signers of a header from the network are not validated by this call path
			staking.Measure(db, sp, n, seals, ap.Signers.Bitmap.IsSet)
		}
	}
	// the accusations of the rules which were not answered in their window are settled (a chain which enforces the rules only)
	// (a stage B chain returns the bond of the accuser with its reward: the coin leaves the staking account in this block, to the accuser)
	applyPayouts(db, header.Number, staking.ProcessAccusations(db, sp, n))
	// the round of the oracle which ends with this block is closed: its prices, the fines of the outliers, the scores (a chain with an
	// oracle only; it can not fail)
	staking.ProcessOracle(db, sp, n, header.Time)
	if sp.StageB {
		// the root of the note tree of the block goes into the ring a proof may name (when the tree changed in the block); before the
		// return of the blocks which are not the last of an epoch
		l, err := ledger.New(db, sp, nil)
		if err != nil {
			return nil, nil, fmt.Errorf("the notes of the block %d: %w", n, err)
		}
		l.SealRoots()
		// the rotation to the next term is decided at the first block after which no registration for it is possible (once: the flag of
		// the term is state, and every node decides it at the same block from the same state)
		if term, decided, accepted := staking.DecideRotation(db, sp, n, l.Live()); decided {
			sb.logger.Info("The rotation of the term is decided", "term", term, "accepted", accepted, "keys", staking.TermKeyCount(db, term), "live-seats", l.Live(), "block", n)
		}
	}
	if info.Epoch.NextEpochBlock.Uint64() != n {
		return nil, cfg, nil
	}
	if measure {
		staking.FoldEpoch(db, sp, n, seals)
	}
	committee := info.Epoch.Committee.Copy()
	if sb.zbft.Terms() {
		// the seed of the epoch after the next is made now, from the reveals (it is used two epochs from here), and the members who did
		// not reveal are fined
		staking.EndEpoch(db, sp, sp.EpochOf(n), n, members)
	}
	committee, err = sb.nextCommittee(db, sb.blockchain.Config(), sp, n, committee)
	if err != nil {
		return nil, nil, err
	}
	if sp.FaultsOn() {
		// the chain keeps the hash of the committee of the epoch it makes: a proof of the rules says which committee its messages are of
		seals := make([]common.Address, len(committee.Members))
		for i := range committee.Members {
			seals[i] = committee.Members[i].Address
		}
		staking.RecordCommittee(db, sp, sp.EpochOf(n+1), seals)
	}
	return &types.Epoch{
		Committee:          committee,
		PreviousEpochBlock: new(big.Int).Set(info.EpochBlock),
		NextEpochBlock:     new(big.Int).SetUint64(n + sb.epochPeriod()),
		OmissionDelta:      new(big.Int).Set(info.Epoch.OmissionDelta),
		Eip1559:            info.Epoch.Eip1559,
	}, cfg, nil
}

func validCommitteeSize(n int) bool { return n == 1 || n >= 4 }

// epochAtBoundary is the epoch which holds the height when the chain has not got it yet: the parent is the block which
// ended the epoch, and its header has it.
func (sb *Backend) epochAtBoundary(parent *types.Header, height *big.Int) (*types.EpochInfo, error) {
	if parent.Epoch == nil || parent.Number.Uint64()+1 != height.Uint64() {
		return nil, errors.New("the parent does not end an epoch")
	}
	info := &types.EpochInfo{EpochBlock: new(big.Int).Set(parent.Number), Epoch: *parent.Epoch.Copy()}
	return core.ZBFTRecoveryEpoch(sb.blockchain.Config(), info, height.Uint64())
}

// nameForkKeys applies a recovery fork of a stage B chain: the keys it names (its members when it names none) are the keys of the term of the
// first block after it.
func nameForkKeys(db staking.StateDB, sp *staking.Params, f *params.ZBFTRecoveryFork, n uint64) error {
	named := f.Keys
	if len(named) == 0 {
		named = f.Members
	}
	keys := make([]staking.NamedKey, len(named))
	for i, m := range named {
		keys[i] = staking.NamedKey{Seal: m.Address, BLS: m.ConsensusKey}
	}
	return staking.NameKeys(db, sp, sp.TermOf(n+1), keys)
}

// nextCommittee is the committee of the epoch which starts after the block n, the last of its epoch. On a chain with a staking which gives none
// it is the committee of the epoch before (the error is logged), except on a stage B chain at the end of a term: there a term with no committee
// (a refused rotation, or any other reason the keys of the next term cannot be the committee) stops the chain, because the keys of a term which is
// over would go on sealing, and nobody can be slashed for what they sign. The error then is the error of the block.
func (sb *Backend) nextCommittee(db staking.StateDB, config *params.ChainConfig, sp *staking.Params, n uint64, current *types.Committee) (*types.Committee, error) {
	next, err := core.ZBFTCommitteeOf(db, config, n+1)
	if err == nil {
		return next, nil
	}
	if sp.StageB && (sp.TermOf(n+1) != sp.TermOf(n) || errors.Is(err, staking.ErrRotationRefused) || errors.Is(err, staking.ErrRotationUndecided)) {
		// once for a height in the log of this line (the engine logs a failed block as well, at each try)
		if sb.stopLogged.Swap(n) != n {
			sb.logger.Error("The chain is stopped: the next term has no committee, a recovery fork must name its keys", "block", n, "term", sp.TermOf(n+1),
				"keys", staking.TermKeyCount(db, sp.TermOf(n+1)), "err", err)
		}
		return nil, fmt.Errorf("the committee of the block %d: %w", n+1, err)
	}
	sb.logger.Error("The staking gives no committee: the committee of the epoch before stays", "err", err)
	return current, nil
}
