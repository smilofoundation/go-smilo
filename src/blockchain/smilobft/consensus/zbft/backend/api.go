// Copyright 2017 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) interface{} later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package backend

import (
	"fmt"

	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/interfaces"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
)

// API is a user facing RPC API to dump BFT state
type API struct {
	chain      consensus.ChainReader
	tendermint *Backend
}

// GetCommittee retrieves the list of authorized committee at the specified block.
func (api *API) GetCommittee(number *rpc.BlockNumber) (*types.Committee, error) {
	if number == nil {
		return nil, fmt.Errorf("block number cannot be nil")
	}
	epoch, err := api.tendermint.EpochByHeight(uint64(*number))
	if err != nil {
		return nil, err
	}
	return epoch.Committee, nil
}

// GetCommitteeAtHash retrieves the state snapshot at a given block.
func (api *API) GetCommitteeAtHash(hash common.Hash) (*types.Committee, error) {
	header := api.chain.GetHeaderByHash(hash)
	if header == nil {
		return nil, errUnknownBlock
	}
	epoch, err := api.tendermint.EpochByHeight(header.Number.Uint64())
	if err != nil {
		return nil, err
	}
	return epoch.Committee, nil
}

// Get Autonity contract address
func (api *API) GetContractAddress() common.Address {
	return params.AutonityContractAddress
}

// Get Autonity contract ABI
func (api *API) GetContractABI() *abi.ABI {
	return api.tendermint.GetContractABI()
}

// Get current white list
func (api *API) GetCommitteeEnodes() []string {
	return api.tendermint.CommitteeEnodes()
}

// Get current tendermint's core state
func (api *API) GetCoreState() interfaces.CoreState {
	return api.tendermint.CoreState()
}

// StakerInfo is what the staking state holds of a staker: its seats, its debts (wei), the term until which it is jailed (exclusive) and the
// reward of a reporter which it has not claimed.
type StakerInfo struct {
	Seats          uint64       `json:"seats"`
	QueuedSeats    uint64       `json:"queuedSeats"`
	DebtEvidence   *hexutil.Big `json:"debtEquivocation"`
	DebtReveal     *hexutil.Big `json:"debtReveal"`
	JailedUntil    uint64       `json:"jailedUntilTerm"`
	RewardUnpaid   *hexutil.Big `json:"reward"`
	PoolOfReporter *hexutil.Big `json:"pool"`
}

func (api *API) headState() (*state.StateDB, error) {
	db, _, err := api.tendermint.blockchain.StateAt(api.tendermint.blockchain.CurrentBlock().Root)
	return db, err
}

// GetStaker is the staking record of a staker at the head.
func (api *API) GetStaker(staker common.Address) (*StakerInfo, error) {
	db, err := api.headState()
	if err != nil {
		return nil, err
	}
	ev, rv := staking.Debts(db, staker)
	return &StakerInfo{
		Seats: staking.Seats(db, staker), QueuedSeats: staking.QueuedSeats(db, staker),
		DebtEvidence: (*hexutil.Big)(ev), DebtReveal: (*hexutil.Big)(rv),
		JailedUntil: staking.JailedUntil(db, staker), RewardUnpaid: (*hexutil.Big)(staking.Credit(db, staker)), PoolOfReporter: (*hexutil.Big)(staking.Pool(db)),
	}, nil
}

// GetEvidence is the evidence of equivocations which this node saw at the current height: each is the data of a transaction to the staking
// account (params.ZBFTStakingAddress), which anybody can send to punish the key and earn a share of the penalty.
func (api *API) GetEvidence() []hexutil.Bytes { return api.tendermint.Evidence() }

// IsGuilty says whether the term key (seal address) was proved guilty of an equivocation.
func (api *API) IsGuilty(seal common.Address) (bool, error) {
	db, err := api.headState()
	if err != nil {
		return false, err
	}
	return staking.Guilty(db, seal), nil
}

// BeaconInfo is the state of the beacon of an epoch at the head.
type BeaconInfo struct {
	Seed    common.Hash `json:"seed"`
	Known   bool        `json:"known"`
	Reveals []uint64    `json:"reveals"` // the indexes of the members which revealed in the epoch
}

// GetBeacon is the seed of an epoch and the members who revealed in it so far (the committee is the one of the head).
func (api *API) GetBeacon(epoch uint64) (*BeaconInfo, error) {
	db, err := api.headState()
	if err != nil {
		return nil, err
	}
	out := &BeaconInfo{Reveals: []uint64{}}
	if seed, ok := staking.SeedOf(db, epoch); ok {
		out.Seed, out.Known = common.Hash(seed), true
	}
	// the members of the epoch asked for: its first block, or the next block if the epoch is not begun
	sp := api.tendermint.stakingParams()
	height := epoch*sp.EpochPeriod + 1
	if next := api.tendermint.blockchain.CurrentBlock().Number.Uint64() + 1; height > next {
		height = next
	}
	committee, err := api.tendermint.blockchain.CommitteeByHeight(height)
	if err != nil {
		return nil, err
	}
	for i := 0; i < committee.Len(); i++ {
		if _, ok := staking.RevealOf(db, epoch, uint64(i)); ok {
			out.Reveals = append(out.Reveals, uint64(i))
		}
	}
	return out, nil
}

// GetMissed is the number of misses of reveals in a row of a term key (seal address).
func (api *API) GetMissed(seal common.Address) (uint64, error) {
	db, err := api.headState()
	if err != nil {
		return 0, err
	}
	return staking.Missed(db, seal), nil
}
