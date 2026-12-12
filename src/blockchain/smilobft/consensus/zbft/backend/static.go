package backend

import (
	"errors"
	"fmt"
	"github.com/ethereum/go-ethereum/common"
	"math/big"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

// The committee of a ZBFT chain is, in this state of the engine, the one of the genesis: every epoch has it again. What the
// Autonity contract does for Tendermint chains (ends an epoch, tells the config) is done here in Go, with no contract
// and no receipt.

// SetStaticMembers gives the engine the config of the genesis: the enodes of the committee and the length of the epoch.
func (sb *Backend) SetStaticMembers(cfg *params.ZBFTConfig) error {
	if cfg == nil {
		return errors.New("zbft: no config")
	}
	enodes := make(map[common.Address]*enode.Node, len(cfg.Committee))
	for _, m := range cfg.Committee {
		// the endpoint of the consensus network (the `acn` query of the url), not the one of the eth protocol
		n, err := enode.ParseACNV4(m.Enode)
		if err != nil {
			return fmt.Errorf("zbft: the enode of %s is not valid: %w", m.Address.Hex(), err)
		}
		enodes[m.Address] = n
	}
	sb.zbft = cfg
	sb.enodes = enodes
	return nil
}

// EnodesOf are the enodes of the members of the committee.
func (sb *Backend) EnodesOf(committee *types.Committee) []*enode.Node {
	var out []*enode.Node
	for _, m := range committee.Members {
		if n, ok := sb.enodes[m.Address]; ok {
			out = append(out, n)
		}
	}
	return out
}

func (sb *Backend) epochPeriod() uint64 {
	if sb.zbft != nil && sb.zbft.EpochPeriod != 0 {
		return sb.zbft.EpochPeriod
	}
	return core.DefaultZBFTEpochPeriod
}

// finalizeNative ends the block: the epoch of the next blocks if this one is the last of its epoch (the same committee,
// for now), and the config of the chain, which every block gives.
func (sb *Backend) finalizeNative(header *types.Header) (*types.Epoch, *types.ContractsConfig, error) {
	if sb.zbft == nil {
		return nil, nil, errors.New("zbft: the engine has no config of the genesis")
	}
	n := header.Number.Uint64()
	cfg := core.ZBFTContractsConfig(sb.zbft, sb.blockchain.Genesis().GasLimit())
	info, err := sb.blockchain.EpochByHeight(n)
	if err != nil {
		return nil, nil, fmt.Errorf("the epoch of the height %d: %w", n, err)
	}
	if info.Epoch.NextEpochBlock.Uint64() != n {
		return nil, cfg, nil
	}
	return &types.Epoch{
		Committee:          info.Epoch.Committee.Copy(),
		PreviousEpochBlock: new(big.Int).Set(info.EpochBlock),
		NextEpochBlock:     new(big.Int).SetUint64(n + sb.epochPeriod()),
		OmissionDelta:      new(big.Int).Set(info.Epoch.OmissionDelta),
		Eip1559:            info.Epoch.Eip1559,
	}, cfg, nil
}

// epochAtBoundary is the epoch which holds the height when the chain has not got it yet: the parent is the block which
// ended the epoch, and its header has it.
func (sb *Backend) epochAtBoundary(parent *types.Header, height *big.Int) (*types.EpochInfo, error) {
	if parent.Epoch == nil || parent.Number.Uint64()+1 != height.Uint64() {
		return nil, errors.New("the parent does not end an epoch")
	}
	return &types.EpochInfo{EpochBlock: new(big.Int).Set(parent.Number), Epoch: *parent.Epoch.Copy()}, nil
}
