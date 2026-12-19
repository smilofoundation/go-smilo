// Copyright 2015 The go-ethereum Authors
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

package core

import (
	"go-smilo/src/blockchain/smilobft/consensus/misc"
	"go-smilo/src/blockchain/smilobft/triedb"
	"runtime"
	"testing"
	"time"

	"go-smilo/src/blockchain/smilobft/core/rawdb"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
)

// Tests that simple header verification works, for both good and bad blocks.
func TestHeaderVerification(t *testing.T) {
	// Create a simple chain to verify
	var (
		testdb    = rawdb.NewMemoryDatabase()
		gspec     = &Genesis{Config: params.TestChainConfig}
		genesis   = gspec.MustCommit(testdb, triedb.NewDatabase(testdb, triedb.HashDefaults))
		blocks, _ = GenerateChain(params.TestChainConfig, genesis, ethash.NewFaker(), testdb, 8, nil)
	)
	headers := make([]*types.Header, len(blocks))
	for i, block := range blocks {
		headers[i] = block.Header()
	}
	// Run the header checker for blocks one-by-one, checking for both valid and invalid nonces
	chain, _ := NewBlockChain(testdb, nil, params.TestChainConfig, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
	defer chain.Stop()

	for i := 0; i < len(blocks); i++ {
		for j, valid := range []bool{true, false} {
			var results <-chan error

			if valid {
				engine := ethash.NewFaker()
				_, results = engine.VerifyHeaders(chain, []*types.Header{headers[i]}, []bool{true})
			} else {
				engine := ethash.NewFakeFailer(headers[i].Number.Uint64())
				_, results = engine.VerifyHeaders(chain, []*types.Header{headers[i]}, []bool{true})
			}
			// Wait for the verification result
			select {
			case result := <-results:
				if (result == nil) != valid {
					t.Errorf("test %d.%d: validity mismatch: have %v, want %v", i, j, result, valid)
				}
			case <-time.After(time.Second):
				t.Fatalf("test %d.%d: verification timeout", i, j)
			}
			// Make sure no more data is returned
			select {
			case result := <-results:
				t.Fatalf("test %d.%d: unexpected result returned: %v", i, j, result)
			case <-time.After(25 * time.Millisecond):
			}
		}
		chain.InsertChain(blocks[i : i+1])
	}
}

// Tests that concurrent header verification works, for both good and bad blocks.
func TestHeaderConcurrentVerification2(t *testing.T)  { testHeaderConcurrentVerification(t, 2) }
func TestHeaderConcurrentVerification8(t *testing.T)  { testHeaderConcurrentVerification(t, 8) }
func TestHeaderConcurrentVerification32(t *testing.T) { testHeaderConcurrentVerification(t, 32) }

func testHeaderConcurrentVerification(t *testing.T, threads int) {
	// Create a simple chain to verify
	var (
		testdb    = rawdb.NewMemoryDatabase()
		gspec     = &Genesis{Config: params.TestChainConfig}
		genesis   = gspec.MustCommit(testdb, triedb.NewDatabase(testdb, triedb.HashDefaults))
		blocks, _ = GenerateChain(params.TestChainConfig, genesis, ethash.NewFaker(), testdb, 8, nil)
	)
	headers := make([]*types.Header, len(blocks))
	seals := make([]bool, len(blocks))

	for i, block := range blocks {
		headers[i] = block.Header()
		seals[i] = true
	}
	// Set the number of threads to verify on
	old := runtime.GOMAXPROCS(threads)
	defer runtime.GOMAXPROCS(old)

	// Run the header checker for the entire block chain at once both for a valid and
	// also an invalid chain (enough if one arbitrary block is invalid).
	for i, valid := range []bool{true, false} {
		var results <-chan error

		if valid {
			chain, _ := NewBlockChain(testdb, nil, params.TestChainConfig, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
			_, results = chain.engine.VerifyHeaders(chain, headers, seals)
			chain.Stop()
		} else {
			chain, _ := NewBlockChain(testdb, nil, params.TestChainConfig, ethash.NewFakeFailer(uint64(len(headers)-1)), vm.Config{}, nil, nil, nil, nil)
			_, results = chain.engine.VerifyHeaders(chain, headers, seals)
			chain.Stop()
		}
		// Wait for all the verification results
		checks := make(map[int]error)
		for j := 0; j < len(blocks); j++ {
			select {
			case result := <-results:
				checks[j] = result

			case <-time.After(time.Second):
				t.Fatalf("test %d.%d: verification timeout", i, j)
			}
		}
		// Check nonce check validity
		for j := 0; j < len(blocks); j++ {
			want := valid || (j < len(blocks)-2) // We chose the last-but-one nonce in the chain to fail
			if (checks[j] == nil) != want {
				t.Errorf("test %d.%d: validity mismatch: have %v, want %v", i, j, checks[j], want)
			}
			if !want {
				// A few blocks after the first error may pass verification due to concurrent
				// workers. We don't care about those in this test, just that the correct block
				// errors out.
				break
			}
		}
		// Make sure no more data is returned
		select {
		case result := <-results:
			t.Fatalf("test %d: unexpected result returned: %v", i, result)
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// Tests that aborting a header validation indeed prevents further checks from being
// run, as well as checks that no left-over goroutines are leaked.
func TestHeaderConcurrentAbortion2(t *testing.T)  { testHeaderConcurrentAbortion(t, 2) }
func TestHeaderConcurrentAbortion8(t *testing.T)  { testHeaderConcurrentAbortion(t, 8) }
func TestHeaderConcurrentAbortion32(t *testing.T) { testHeaderConcurrentAbortion(t, 32) }

func testHeaderConcurrentAbortion(t *testing.T, threads int) {
	// Create a simple chain to verify
	var (
		testdb    = rawdb.NewMemoryDatabase()
		gspec     = &Genesis{Config: params.TestChainConfig}
		genesis   = gspec.MustCommit(testdb, triedb.NewDatabase(testdb, triedb.HashDefaults))
		blocks, _ = GenerateChain(params.TestChainConfig, genesis, ethash.NewFaker(), testdb, 1024, nil)
	)
	headers := make([]*types.Header, len(blocks))
	seals := make([]bool, len(blocks))

	for i, block := range blocks {
		headers[i] = block.Header()
		seals[i] = true
	}
	// Set the number of threads to verify on
	old := runtime.GOMAXPROCS(threads)
	defer runtime.GOMAXPROCS(old)

	// Start the verifications and immediately abort
	chain, _ := NewBlockChain(testdb, nil, params.TestChainConfig, ethash.NewFakeDelayer(time.Millisecond), vm.Config{}, nil, nil, nil, nil)
	defer chain.Stop()

	abort, results := chain.engine.VerifyHeaders(chain, headers, seals)
	close(abort)

	// Deplete the results channel
	verified := 0
	for depleted := false; !depleted; {
		select {
		case result := <-results:
			if result != nil {
				t.Errorf("header %d: validation failed: %v", verified, result)
			}
			verified++
		case <-time.After(50 * time.Millisecond):
			depleted = true
		}
	}
	// Check that abortion was honored by not processing too many POWs
	if verified > 2*threads {
		t.Errorf("verification count too large: have %d, want below %d", verified, 2*threads)
	}
}

func TestCalcGasLimit1559(t *testing.T) {
	for i, tc := range []struct {
		pGasLimit uint64
		max       uint64
		min       uint64
	}{
		// go-ethereum's values are for gas limits of 20 and 40 million and a divisor of 1024. go-smilo's
		// minimum gas limit is higher and its divisor is params.GasLimitBoundDivisor, so the limits are
		// multiples of the minimum, and the bounds follow from the divisor: a change of the limit is at
		// most limit/divisor - 1.
		{2 * params.MinGasLimit, 2*params.MinGasLimit + 2*params.MinGasLimit/params.GasLimitBoundDivisor - 1, 2*params.MinGasLimit - 2*params.MinGasLimit/params.GasLimitBoundDivisor + 1},
		{4 * params.MinGasLimit, 4*params.MinGasLimit + 4*params.MinGasLimit/params.GasLimitBoundDivisor - 1, 4*params.MinGasLimit - 4*params.MinGasLimit/params.GasLimitBoundDivisor + 1},
	} {
		// Increase
		if have, want := CalcGasLimit1559(tc.pGasLimit, 2*tc.pGasLimit), tc.max; have != want {
			t.Errorf("test %d: have %d want <%d", i, have, want)
		}
		// Decrease
		if have, want := CalcGasLimit1559(tc.pGasLimit, 0), tc.min; have != want {
			t.Errorf("test %d: have %d want >%d", i, have, want)
		}
		// Small decrease
		if have, want := CalcGasLimit1559(tc.pGasLimit, tc.pGasLimit-1), tc.pGasLimit-1; have != want {
			t.Errorf("test %d: have %d want %d", i, have, want)
		}
		// Small increase
		if have, want := CalcGasLimit1559(tc.pGasLimit, tc.pGasLimit+1), tc.pGasLimit+1; have != want {
			t.Errorf("test %d: have %d want %d", i, have, want)
		}
		// No change
		if have, want := CalcGasLimit1559(tc.pGasLimit, tc.pGasLimit), tc.pGasLimit; have != want {
			t.Errorf("test %d: have %d want %d", i, have, want)
		}
	}
}

// The lowest gas limit of the chain is the floor of CalcGasLimitMin: go-smilo's, or Ethereum's on a chain without SmiloPay.
func TestCalcGasLimitMin(t *testing.T) {
	const parent = 30_000_000
	free := ^uint64(0) >> 1 // no ceiling
	if got := CalcGasLimitMin(params.EthereumMinGasLimit, 0, parent, 0, free); got >= parent || got < params.EthereumMinGasLimit {
		t.Errorf("an ethereum chain steps down from 30 million: %d", got)
	}
	if got, step := CalcGasLimit(0, parent, 0, free), uint64(parent/params.GasLimitBoundDivisor-1); got != parent+step {
		t.Errorf("a go-smilo chain goes towards its floor by one step: %d, want %d", got, parent+step)
	}
	cfg := &params.ChainConfig{NoSmiloPay: true}
	if cfg.MinGasLimit() != params.EthereumMinGasLimit || (&params.ChainConfig{}).MinGasLimit() != params.MinGasLimit {
		t.Error("the floor follows the chain config")
	}
}

// Whatever the miner is told, the gas limit it takes for a block is one which the header check of the BFT engines
// takes (and go-ethereum's, above the minimum of the chain).
func TestCalcGasLimitMinIsNeverRefused(t *testing.T) {
	limits := []uint64{1024, 2047, 4000, 5000, 5001, 8_000_000, 30_000_000, params.MinGasLimit - 1, params.MinGasLimit,
		params.MinGasLimit + 1, 190_000_000, 230_000_000, 0x20000000, 1 << 40}
	for _, config := range []*params.ChainConfig{{}, {NoSmiloPay: true}} {
		for _, parent := range limits {
			lowest, highest, ok := misc.GasLimitRange(config.MinGasLimit(), parent)
			if !ok {
				t.Fatalf("no range for %d", parent)
			}
			for _, used := range []uint64{0, parent / 2, parent} {
				for _, floor := range append([]uint64{0}, limits...) {
					for _, ceil := range append([]uint64{0, ^uint64(0) >> 1}, limits...) {
						got := CalcGasLimitMin(config.MinGasLimit(), used, parent, floor, ceil)
						if got < lowest || got > highest {
							t.Fatalf("min %d, parent %d, used %d, floor %d, ceil %d: %d is outside %d to %d",
								config.MinGasLimit(), parent, used, floor, ceil, got, lowest, highest)
						}
					}
				}
			}
		}
	}
}

// A chain whose genesis is below the minimum of the chain gets there, step by step.
func TestCalcGasLimitMinClimbsToTheMinimum(t *testing.T) {
	limit := uint64(30_000_000)
	for i := 0; i < 2000 && limit < params.MinGasLimit; i++ {
		next := CalcGasLimit(0, limit, 0, ^uint64(0)>>1)
		if next <= limit {
			t.Fatalf("block %d: the gas limit does not grow: %d after %d", i, next, limit)
		}
		limit = next
	}
	if limit != params.MinGasLimit {
		t.Fatalf("the gas limit is %d, want %d", limit, params.MinGasLimit)
	}
}
