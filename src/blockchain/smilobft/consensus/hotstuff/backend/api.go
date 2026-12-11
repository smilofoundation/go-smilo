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
	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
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
