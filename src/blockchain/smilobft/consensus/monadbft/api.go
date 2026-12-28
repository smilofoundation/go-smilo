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
	"go-smilo/src/blockchain/smilobft/consensus/jevid"
	"go-smilo/src/blockchain/smilobft/consensus/valvote"
	"go-smilo/src/blockchain/smilobft/rpc"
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
	// Pending is the list of the last checkpoint when it is not committed yet (a chain with validator votes): a certificate needs a
	// quorum of it too.
	Pending []common.Address `json:"pending,omitempty"`
}

// Status describes the core as this node sees it.
func (api *API) Status() Status {
	b := api.b
	s := Status{Validators: b.config.Validators}
	b.mu.RLock()
	c, bc := b.core, b.chain
	b.mu.RUnlock()
	if b.sets != nil && bc != nil {
		s.Validators, s.Pending = b.listsAfter(bc.CurrentBlock().Hash())
	}
	if c == nil {
		return s
	}
	snap := c.Snapshot()
	s.Running, s.View, s.Leader, s.HighQCView, s.HighQCHash = true, snap.View, snap.Leader, snap.HighQC.View, snap.HighQC.BlockHash
	s.Committed = c.Committed()
	return s
}

// GetEvidence is what this node saw of validators which signed two things where one is allowed (two proposals of a view, two votes of
// a view, two QCs of a view) or signed a proposal which does not hold (a QC, a TC or an NEC which does not verify, or a view which does
// not follow from them), newest last. Nothing is done to the validator: the others can vote it out. An entry checks without this node:
// monadbft.CheckEvidence.
func (api *API) GetEvidence() []*jevid.Evidence {
	if api.b.evidence == nil {
		return []*jevid.Evidence{}
	}
	if all := api.b.evidence.All(); all != nil {
		return all
	}
	return []*jevid.Evidence{}
}

// Validators are the validators of the network: at the head when they change by votes.
func (api *API) Validators() []common.Address {
	b := api.b
	b.mu.RLock()
	bc := b.chain
	b.mu.RUnlock()
	if b.sets == nil || bc == nil {
		return b.config.Validators
	}
	eff, _ := b.listsAfter(bc.CurrentBlock().Hash())
	return eff
}

// GetValidators are the validators in effect for the block with this number (latest: the next one), on a chain whose validators change by
// votes the same as the genesis' on one which has none.
func (api *API) GetValidators(number *rpc.BlockNumber) ([]common.Address, error) {
	b := api.b
	if b.sets == nil {
		return b.config.Validators, nil
	}
	hash, err := b.parentOf(number)
	if err != nil {
		return nil, err
	}
	eff, _ := b.listsAfter(hash)
	return eff, nil
}

// Propose makes this node vote to add (or drop) the validator in the blocks it proposes. On a chain with BLS certificates a vote to add
// needs the key and the proof which blsKey gives on the new validator.
func (api *API) Propose(address common.Address, add bool, key, proof *hexutil.Bytes) error {
	b := api.b
	if b.sets == nil {
		return errors.New("monadbft: the validators of this chain do not change by votes (validator-vote-block)")
	}
	var k, p []byte
	if key != nil {
		k = *key
	}
	if proof != nil {
		p = *proof
	}
	if add && len(k) == 0 && b.sets.Keyed() {
		return errors.New("monadbft: this chain has BLS certificates: propose(address, true, key, proof), with what blsKey gives on the new validator")
	}
	return b.sets.Propose(address, add, k, p)
}

// Discard stops this node from voting about the address.
func (api *API) Discard(address common.Address) {
	if api.b.sets != nil {
		api.b.sets.Discard(address)
	}
}

// Proposals are what this node votes for: true to add, false to drop.
func (api *API) Proposals() map[common.Address]bool {
	if api.b.sets == nil {
		return map[common.Address]bool{}
	}
	return api.b.sets.Candidates()
}

// GetVotes is the tally of the votes after the block (latest: the head).
func (api *API) GetVotes(number *rpc.BlockNumber) (valvote.State, error) {
	b := api.b
	if b.sets == nil {
		return valvote.State{}, errors.New("monadbft: the validators of this chain do not change by votes (validator-vote-block)")
	}
	b.mu.RLock()
	bc := b.chain
	b.mu.RUnlock()
	if bc == nil {
		return valvote.State{}, errUnknownBlock
	}
	h := bc.CurrentHeader()
	if number != nil && *number >= 0 {
		h = bc.GetHeaderByNumber(uint64(*number))
	}
	if h == nil {
		return valvote.State{}, errUnknownBlock
	}
	st, err := b.stateOf(h.Hash())
	if err != nil {
		return valvote.State{}, err
	}
	return st.Tally, nil
}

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
