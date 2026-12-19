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
	"github.com/ethereum/go-ethereum/common/hexutil"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	hsCore "go-smilo/src/blockchain/smilobft/consensus/hotstuff/core"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/consensus/valvote"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
)

// API is a user facing RPC API to dump the state of the HotStuff engine
type API struct {
	chain    consensus.ChainReader
	hotstuff *Backend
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
	return addressesOf(api.hotstuff.Validators(n)), nil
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
//
// With BLS certificates a validator to add comes with its BLS key and the proof of it, which the node of that validator
// gives (BlsKey).
func (api *API) Propose(address common.Address, add bool, key, proof *hexutil.Bytes) error {
	var k, p []byte
	if key != nil {
		k = *key
	}
	if proof != nil {
		p = *proof
	}
	// also before bls-block: a vote which is still open there is cast again with the key, and without one it would be
	// dropped in silence
	if add && len(k) == 0 && api.hotstuff.voting.HasKeys() {
		return errors.New("this chain has BLS certificates: propose(address, true, key, proof), with what hotstuff.blsKey gives on the new validator")
	}
	return api.hotstuff.voting.Propose(address, add, k, p)
}

// GetEvidence is what this node saw of validators which signed two things where one is allowed, newest last
// (chains with BLS certificates).
func (api *API) GetEvidence() ([]*hsCore.Evidence, error) {
	api.hotstuff.evidenceMu.Lock()
	defer api.hotstuff.evidenceMu.Unlock()
	all, err := api.hotstuff.readEvidence()
	if all == nil {
		all = []*hsCore.Evidence{}
	}
	return all, err
}

// BlsKey is the BLS key of this node and the proof that it holds it, for "bls-keys" of the genesis config and for Propose.
func (api *API) BlsKey() (*params.BLSKey, error) {
	sb := api.hotstuff
	if sb.blsKey == nil || sb.chainID == nil {
		return nil, errors.New("the node has no BLS key")
	}
	key, proof := blscert.Prove(sb.chainID, sb.address, sb.blsKey)
	return &params.BLSKey{Key: key, Proof: proof}, nil
}

// Discard stops the votes of this node about the address.
func (api *API) Discard(address common.Address) {
	api.hotstuff.voting.Discard(address)
}

// Proposals is what this node votes for.
func (api *API) Proposals() map[common.Address]bool {
	return api.hotstuff.voting.Candidates()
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
	return api.hotstuff.voting.At(api.chain, header, nil)
}
