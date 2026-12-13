package backend

import (
	"errors"
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/router"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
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
	if f, ok := sb.router.(interface{ SetFanout(k int) }); ok {
		if cfg.EngineTransport() {
			f.SetFanout(router.DefaultFanout)
			sb.relayOnce.Do(func() {
				go sb.offerLoop(sb.relayStop)
				if sb.zbft.Terms() && sb.zbft.EngineTransport() {
					go sb.beaconLoop(sb.relayStop)
				}
			})
		} else {
			f.SetFanout(0)
		}
	}
	sb.enodesMu.Lock()
	sb.enodes = map[common.Address]*enode.Node{}
	sb.enodesMu.Unlock()
	return nil
}

// stakingParams are the parameters of the staking of the chain.
func (sb *Backend) stakingParams() *staking.Params {
	return core.ZBFTStakingParams(sb.blockchain.Config())
}

// EnodesOf are the enodes of the members of the committee, read from the staking state of the head (an enode is registered
// once and does not change, so what was read is kept).
func (sb *Backend) EnodesOf(committee *types.Committee) []*enode.Node {
	var out []*enode.Node
	var db *state.StateDB
	for _, m := range committee.Members {
		sb.enodesMu.Lock()
		n, ok := sb.enodes[m.Address]
		sb.enodesMu.Unlock()
		if !ok {
			if db == nil {
				var err error
				if db, _, err = sb.blockchain.StateAt(sb.blockchain.CurrentBlock().Root); err != nil {
					sb.logger.Error("The state of the head for the enodes of the committee", "err", err)
					return out
				}
			}
			parsed, err := enode.ParseACNV4NoResolve(staking.EnodeOf(db, m.Address))
			if err != nil {
				sb.logger.Error("The enode of a member of the committee does not parse", "member", m.Address, "err", err)
				continue
			}
			n = parsed
			sb.enodesMu.Lock()
			sb.enodes[m.Address] = n
			sb.enodesMu.Unlock()
		}
		out = append(out, n)
	}
	return out
}

func (sb *Backend) epochPeriod() uint64 {
	if sb.zbft != nil && sb.zbft.EpochPeriod != 0 {
		return sb.zbft.EpochPeriod
	}
	return core.DefaultZBFTEpochPeriod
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
	}
	var members []staking.BeaconMember
	if sb.zbft.Terms() {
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
	if info.Epoch.NextEpochBlock.Uint64() != n {
		return nil, cfg, nil
	}
	committee := info.Epoch.Committee.Copy()
	if sb.zbft.Terms() {
		// the seed of the epoch after the next is made now, from the reveals (it is used two epochs from here), and the members who did
		// not reveal are fined
		staking.EndEpoch(db, sp, sp.EpochOf(n), n, members)
	}
	if next, err := core.ZBFTCommitteeOf(db, sb.blockchain.Config(), n+1); err == nil {
		committee = next
	} else {
		sb.logger.Error("The staking gives no committee: the committee of the epoch before stays", "err", err)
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
