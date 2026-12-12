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

package ethash

import (
	"errors"
	"github.com/ethereum/go-ethereum/common"
	"math/big"
	"testing"
	"time"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// chain is a chain of headers for the engine to check against: no state, no database.
type chain struct {
	consensus.ChainHeaderReader
	config  *params.ChainConfig
	headers map[uint64]*types.Header
}

func (c *chain) Config() *params.ChainConfig { return c.config }
func (c *chain) GetHeader(hash common.Hash, number uint64) *types.Header {
	if h := c.headers[number]; h != nil && h.Hash() == hash {
		return h
	}
	return nil
}

func newChain(t *testing.T) (*chain, *types.Header) {
	cfg := *params.AllEthashProtocolChanges // a copy; no isSmilo: the rules of the header are checked
	genesis := &types.Header{Number: big.NewInt(0), Difficulty: big.NewInt(131072), Time: 1000, GasLimit: 200000000}
	return &chain{config: &cfg, headers: map[uint64]*types.Header{0: genesis}}, genesis
}

// next is a valid header after the parent: the engine's own difficulty and a later time.
func next(c *chain, e *Ethash, parent *types.Header) *types.Header {
	h := &types.Header{
		ParentHash: parent.Hash(), Number: new(big.Int).Add(parent.Number, big.NewInt(1)), Time: parent.Time + 13,
		GasLimit: parent.GasLimit, UncleHash: types.EmptyUncleHash,
	}
	h.Difficulty = e.CalcDifficulty(c, h.Time, parent)
	return h
}

// There is no proof of work in the engine: it does not seal.
func TestSealIsRefused(t *testing.T) {
	for name, e := range map[string]*Ethash{"faker": NewFaker(), "full faker": NewFullFaker()} {
		block, err := e.Seal(nil, types.NewBlockWithHeader(&types.Header{Number: big.NewInt(1)}), nil)
		if block != nil || !errors.Is(err, ErrNoProofOfWork) {
			t.Errorf("%s: sealed %v, %v", name, block, err)
		}
		if e.Hashrate() != 0 || e.Threads() != 0 || e.Close() != nil || e.APIs(nil) != nil {
			t.Errorf("%s: the engine has a hashrate, threads, something to close or an API", name)
		}
	}
}

// What is left of the engine checks the rules of the header (a block of the chain before the merge), not its seal.
func TestFakerChecksTheRulesAndNotTheSeal(t *testing.T) {
	c, genesis := newChain(t)
	e := NewFaker()
	good := next(c, e, genesis)
	if err := e.VerifyHeader(c, good, true); err != nil {
		t.Fatalf("a good header with no seal: %v", err)
	}
	for name, mutate := range map[string]func(*types.Header){
		"difficulty":                     func(h *types.Header) { h.Difficulty = big.NewInt(1) },
		"a time not after its parent":    func(h *types.Header) { h.Time = genesis.Time },
		"a number which does not follow": func(h *types.Header) { h.Number = big.NewInt(5) },
	} {
		h := types.CopyHeader(good)
		mutate(h)
		if err := e.VerifyHeader(c, h, true); err == nil {
			t.Errorf("a header with a wrong %s was verified", name)
		}
	}
	// the hooks of the tests
	if err := NewFakeFailer(1).VerifyHeader(c, good, true); err == nil {
		t.Error("the fake failer accepted the block it fails")
	}
	if err := NewFakeFailer(2).VerifyHeader(c, good, true); err != nil {
		t.Errorf("the fake failer refused another block: %v", err)
	}
	start := time.Now()
	if err := NewFakeDelayer(50*time.Millisecond).VerifyHeader(c, good, true); err != nil || time.Since(start) < 50*time.Millisecond {
		t.Errorf("the fake delayer: %v after %v", err, time.Since(start))
	}
	// the full faker accepts what is not a header of the chain
	if err := NewFullFaker().VerifyHeader(c, &types.Header{Number: big.NewInt(9), Difficulty: big.NewInt(0)}, true); err != nil {
		t.Errorf("the full faker: %v", err)
	}
}
