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
	"errors"
	"fmt"

	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/interfaces"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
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
	DebtSilent     *hexutil.Big `json:"debtSilent"`
	DebtOracle     *hexutil.Big `json:"debtOracle"` // the fines of the oracle which are less than a seat
	KeyReward      *hexutil.Big `json:"keyReward"` // what the active keys of the staker have earned and it has not claimed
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
		DebtSilent: (*hexutil.Big)(staking.SilentDebt(db, staker)), DebtOracle: (*hexutil.Big)(staking.OracleDebt(db, staker)), KeyReward: (*hexutil.Big)(staking.KeyReward(db, staker)),
	}, nil
}

// GetEvidence is the evidence of equivocations which this node saw at the current height: each is the data of a transaction to the staking
// account (params.ZBFTStakingAddress), which anybody can send to punish the key and earn a share of the penalty (paid from the fees of the term of the key on a chain which sets the fees aside).
func (api *API) GetEvidence() []hexutil.Bytes { return api.tendermint.Evidence() }

// IsGuilty says whether the term key (seal address) was proved guilty of an equivocation.
func (api *API) IsGuilty(seal common.Address) (bool, error) {
	db, err := api.headState()
	if err != nil {
		return false, err
	}
	return staking.Guilty(db, seal), nil
}

// VerdictInfo is what the chain has decided about a term key of a stage B chain (zbft_getVerdict): whether it is guilty and the rate it was
// reported with, which the settlement of its term writes into the verdict list.
type VerdictInfo struct {
	Guilty bool           `json:"guilty"`
	Rate   hexutil.Uint64 `json:"rate"`
}

// GetVerdict is the verdict of a term key (seal address) of a stage B chain; not guilty for a key with none.
func (api *API) GetVerdict(seal common.Address) (*VerdictInfo, error) {
	if p := api.tendermint.stakingParams(); !p.StageB || p.StageBConfig == nil {
		return nil, errNotStageB // stage A keeps no rate: a punished staker would read as rate 0
	}
	db, err := api.headState()
	if err != nil {
		return nil, err
	}
	rate, guilty := staking.GuiltyRate(db, seal)
	return &VerdictInfo{Guilty: guilty, Rate: hexutil.Uint64(rate)}, nil
}

// AccusationInfo is the accusation of the rules a term key has to answer.
type AccusationInfo struct {
	Rule      string         `json:"rule"`
	Height    uint64         `json:"height"`    // the height of the accused message
	Statement common.Hash    `json:"statement"` // what the accused key said (rules.Statement of the accused message)
	Reported  uint64         `json:"reported"`  // the block which carried the accusation
	Due       uint64         `json:"due"`       // the block at which it is punished if it is not answered
	Reporter  common.Address `json:"reporter"`
}

// GetAccusation is the open accusation of the rules against a term key (seal address), or null.
func (api *API) GetAccusation(seal common.Address) (*AccusationInfo, error) {
	db, err := api.headState()
	if err != nil {
		return nil, err
	}
	a, ok := staking.OpenAccusation(db, api.tendermint.stakingParams(), seal)
	if !ok {
		return nil, nil
	}
	return &AccusationInfo{Rule: a.Rule.String(), Height: a.Height, Statement: a.Statement, Reported: a.Reported, Due: a.DueAtOrAfter, Reporter: a.Reporter}, nil
}

// GetCommitteeHash is the hash the chain kept of the ordered seal addresses of the committee of an epoch (the proofs of the rules say
// which committee they are of, and the chain checks it against this hash); null for an epoch it has no record of.
func (api *API) GetCommitteeHash(epoch uint64) (*common.Hash, error) {
	db, err := api.headState()
	if err != nil {
		return nil, err
	}
	h, ok := staking.CommitteeHash(db, epoch)
	if !ok {
		return nil, nil
	}
	return &h, nil
}

// BeaconInfo is the state of the beacon of an epoch at the head.
type BeaconInfo struct {
	Seed    common.Hash `json:"seed"`
	Known   bool        `json:"known"`
	Reveals []uint64    `json:"reveals"` // the indexes of the members which revealed in the epoch
	// Pruned says the epoch is over: its reveals were deleted from the state when the seed was made from them (they are in the headers of
	// the epoch), so Reveals is empty and says nothing.
	Pruned bool `json:"pruned"`
}

// ParticipationInfo is what the chain counted of a term key: the blocks in which it was absent and the blocks it was measured in (the
// epochs which are over), the absences of the epoch in progress, and its verdict so far.
type ParticipationInfo struct {
	Missed  uint64 `json:"missed"`
	Seated  uint64 `json:"seated"`
	Pending uint64 `json:"pending"`
	Judged  bool   `json:"judged"`
	Silent  bool   `json:"silent"`
}

// GetParticipation is the participation of a term key (seal address), as counted from the activity proofs of the headers. The counts are
// deleted when the term is settled.
func (api *API) GetParticipation(seal common.Address) (*ParticipationInfo, error) {
	db, err := api.headState()
	if err != nil {
		return nil, err
	}
	sp := api.tendermint.stakingParams()
	m, s, p := staking.Participation(db, seal)
	judged, silent := sp.Verdict(m, s)
	return &ParticipationInfo{Missed: m, Seated: s, Pending: p, Judged: judged, Silent: silent}, nil
}

// GetRewardPool is the fees set aside for the keys of the term and not shared out yet, and the number of keys which were active at the end
// of the last epoch of the term.
func (api *API) GetRewardPool(term uint64) (map[string]interface{}, error) {
	db, err := api.headState()
	if err != nil {
		return nil, err
	}
	return map[string]interface{}{"pool": (*hexutil.Big)(staking.RewardPool(db, term)), "active": staking.Eligible(db, term)}, nil
}

// GetPrunedTerms is how many terms have their key records deleted (the terms whose evidence window is closed).
func (api *API) GetPrunedTerms() (uint64, error) {
	db, err := api.headState()
	if err != nil {
		return 0, err
	}
	return staking.KeysPruned(db), nil
}

// RotationInfo is the state of the rotation to a term of a stage B chain.
type RotationInfo struct {
	State string `json:"state"` // "accepted", "refused" or "undecided"
	Keys  uint64 `json:"keys"`  // the keys registered for the term
	Named uint64 `json:"named"` // the keys a recovery fork named for it (0: none)
}

// GetRotation is the decision of a stage B chain to rotate to the keys of a term (the term 0 is accepted by definition), the keys registered
// for it and the keys a recovery fork named for it.
func (api *API) GetRotation(term uint64) (*RotationInfo, error) {
	db, err := api.headState()
	if err != nil {
		return nil, err
	}
	if !api.tendermint.stakingParams().StageB {
		return nil, errors.New("zbft: the chain is not stage B")
	}
	state := "undecided"
	switch staking.RotationOf(db, term) {
	case staking.RotationAccepted:
		state = "accepted"
	case staking.RotationRefused:
		state = "refused"
	}
	return &RotationInfo{State: state, Keys: staking.TermKeyCount(db, term), Named: staking.NamedCount(db, term)}, nil
}

// GetJudgedCount is the number of terms of a stage B chain whose verdict list is closed (a term is judged when it is below it).
func (api *API) GetJudgedCount() (uint64, error) {
	db, err := api.headState()
	if err != nil {
		return 0, err
	}
	if !api.tendermint.stakingParams().StageB {
		return 0, errors.New("zbft: the chain is not stage B")
	}
	return stageb.NewVerdicts(stageb.NewStateStorage(db, staking.Address)).JudgedCount(), nil
}

// GetBeacon is the seed of an epoch and the members who revealed in it so far (the committee is the one of the head).
func (api *API) GetBeacon(epoch uint64) (*BeaconInfo, error) {
	db, err := api.headState()
	if err != nil {
		return nil, err
	}
	out := &BeaconInfo{Reveals: []uint64{}}
	if cur := api.tendermint.stakingParams().EpochOf(api.tendermint.blockchain.CurrentBlock().Number.Uint64() + 1); api.tendermint.zbft.Terms() && epoch < cur {
		out.Pruned = true
	}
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

// AdminAPI is what an operator of the node does with its account: the namespace `zbftadmin`, which is not in the default list of modules.
type AdminAPI struct {
	tendermint *Backend
}

// ReportEvidence sends the evidence (the data of a transaction to the staking account: 0x05 and the encoding, as `zbft_getEvidence` lists
// it) from the account of the node, the way the node does for the evidence it finds. The evidence is checked against the head first
// (signatures, the key, the window), a key which is guilty already is refused, and a piece which was sent is not sent again: the call
// spends the gas of the node only for evidence which the chain will take. The reward of the reporter goes to the account of the node.
func (api *AdminAPI) ReportEvidence(data hexutil.Bytes) error {
	sb := api.tendermint
	if len(data) < 2 || data[0] != 0x05 {
		return fmt.Errorf("not the data of an evidence")
	}
	ev, err := staking.DecodeEvidence(data[1:])
	if err != nil {
		return err
	}
	sb.evidenceMu.Lock()
	send := sb.evidenceSender
	sb.evidenceMu.Unlock()
	if send == nil {
		return fmt.Errorf("the node has no account to send it from")
	}
	head := sb.blockchain.CurrentBlock()
	db, _, err := sb.blockchain.StateAt(head.Root)
	if err != nil {
		return err
	}
	if sb.guiltyOnChain(db, ev.Seal) {
		return staking.ErrAlreadyGuilty
	}
	if _, err := staking.CheckEvidence(db, sb.stakingParams(), ev, head.Number.Uint64()+1); err != nil {
		return err
	}
	key := sealKey(ev.Seal)
	if !sb.claimEvidence(key) {
		return fmt.Errorf("evidence against this key was sent already")
	}
	if err := send(data); err != nil {
		sb.releaseEvidence(key)
		return err
	}
	return nil
}
