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

package monadbft

import (
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
)

// API is the RPC API of the engine (namespace monadbft).
type API struct{ b *Backend }

// Status is what monadbft_status answers.
type Status struct {
	Validators []common.Address `json:"validators"`
	View       uint64           `json:"view"`
	Leader     common.Address   `json:"leader"`
	HighQCView uint64           `json:"highQCView"`
	HighQCHash common.Hash      `json:"highQCHash"`
	Committed  uint64           `json:"committed"`
	Running    bool             `json:"running"`
}

// Status describes the core as this node sees it.
func (api *API) Status() Status {
	b := api.b
	s := Status{Validators: b.config.Validators}
	b.mu.RLock()
	c := b.core
	b.mu.RUnlock()
	if c == nil {
		return s
	}
	snap := c.Snapshot()
	s.Running, s.View, s.Leader, s.HighQCView, s.HighQCHash = true, snap.View, snap.Leader, snap.HighQC.View, snap.HighQC.BlockHash
	s.Committed = c.Committed()
	return s
}

// Validators are the validators of the network.
func (api *API) Validators() []common.Address { return api.b.config.Validators }

// BlsKey is the BLS key of this node and the proof for its address on this chain, which go into the "bls-keys" of a genesis: the same as
// "geth hotstuffblskey" prints.
func (api *API) BlsKey() (map[string]interface{}, error) {
	b := api.b
	if b.chainID == nil || b.blsKey == nil {
		return nil, errors.New("monadbft: this node has no BLS key set up: the genesis of the chain has no bls-keys in its monadbft section")
	}
	key, proof := blscert.Prove(b.chainID, b.address, b.blsKey)
	return map[string]interface{}{"address": b.address, "key": hexutil.Bytes(key), "proof": hexutil.Bytes(proof)}, nil
}
