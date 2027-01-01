// Copyright 2017 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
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

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	qbftCore "go-smilo/src/blockchain/smilobft/consensus/qbft/core"
	"go-smilo/src/blockchain/smilobft/consensus/valvote"
	"go-smilo/src/blockchain/smilobft/rpc"
)

// API is a user facing RPC API to dump the state of the QBFT engine
type API struct {
	chain consensus.ChainReader
	qbft  *Backend
}

// GetValidators retrieves the list of authorized validators at the specified block.
func (api *API) GetValidators(number *rpc.BlockNumber) ([]common.Address, error) {
	var n uint64
	if number == nil || *number == rpc.LatestBlockNumber {
		head := api.chain.CurrentHeader()
		if head == nil {
			return nil, errUnknownBlock
		}
		n = head.Number.Uint64() + 1
	} else {
		n = uint64(*number)
	}
	return addressesOf(api.qbft.Validators(n)), nil
}

// GetValidatorsAtHash retrieves the validators which validate the block after the given one.
func (api *API) GetValidatorsAtHash(hash common.Hash) ([]common.Address, error) {
	header := api.chain.GetHeaderByHash(hash)
	if header == nil {
		return nil, errUnknownBlock
	}
	return validatorsOf(header)
}

func addressesOf(set istanbul.ValidatorSet) []common.Address {
	list := set.List()
	addresses := make([]common.Address, len(list))
	for i, v := range list {
		addresses[i] = v.Address()
	}
	return addresses
}

// Propose makes this node vote, in the blocks it proposes, to add the address to the validators or to drop it. It takes
// more than half of the validators to change them. Adding a validator which does not run can stop a small chain for good:
// with four of five needed, two nodes which are down are too many.
func (api *API) Propose(address common.Address, add bool) error {
	return api.qbft.voting.Propose(address, add, nil, nil)
}

// Discard stops the votes of this node about the address.
func (api *API) Discard(address common.Address) {
	api.qbft.voting.Discard(address)
}

// Proposals is what this node votes for.
func (api *API) Proposals() map[common.Address]bool {
	return api.qbft.voting.Candidates()
}

// GetVotes is the validators and the open votes after the given block (none: the last one).
func (api *API) GetVotes(number *rpc.BlockNumber) (valvote.State, error) {
	header := api.chain.CurrentHeader()
	if number != nil && *number >= 0 {
		header = api.chain.GetHeaderByNumber(uint64(*number))
	}
	if header == nil {
		return valvote.State{}, errUnknownBlock
	}
	return api.qbft.voting.At(api.chain, header, nil)
}

// GetEvidence is what this node saw of validators which signed two messages where one is allowed (a PRE-PREPARE, a
// PREPARE or a COMMIT, twice in one round of a height, about two blocks), newest last. getEvidenceById gives the
// messages of one record.
func (api *API) GetEvidence() ([]EvidenceSummary, error) {
	api.qbft.evidenceMu.Lock()
	defer api.qbft.evidenceMu.Unlock()
	index, err := api.qbft.readEvidenceIndex()
	if index == nil {
		index = []EvidenceSummary{}
	}
	return index, err
}

// GetEvidenceById is the record with the id which getEvidence lists, with the two signed messages.
func (api *API) GetEvidenceById(id string) (*qbftCore.Evidence, error) {
	api.qbft.evidenceMu.Lock()
	defer api.qbft.evidenceMu.Unlock()
	index, err := api.qbft.readEvidenceIndex()
	if err != nil {
		return nil, err
	}
	for _, s := range index {
		if s.ID == id {
			return api.qbft.readEvidence(id)
		}
	}
	return nil, errors.New("no such evidence")
}

// CheckEvidence says whether a record proves that its validator signed two messages where one is allowed: nil when it
// does. The record is not kept. A height above the next block of this chain is refused (its validators are not known).
func (api *API) CheckEvidence(e *qbftCore.Evidence) error {
	return api.qbft.checkEvidence(e)
}
