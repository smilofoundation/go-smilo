// Copyright 2021 The go-ethereum Authors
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

package misc

import (
	"fmt"

	"go-smilo/src/blockchain/smilobft/params"
)

// VerifyGaslimit verifies the header gas limit according increase/decrease
// in relation to the parent gas limit.
func VerifyGaslimit(config *params.ChainConfig, parentGasLimit, headerGasLimit uint64) error {
	// Verify that the gas limit remains within allowed bounds
	diff := int64(parentGasLimit) - int64(headerGasLimit)
	if diff < 0 {
		diff *= -1
	}
	limit := parentGasLimit / params.GasLimitBoundDivisor
	if uint64(diff) >= limit {
		return fmt.Errorf("invalid gas limit: have %d, want %d +/- %d", headerGasLimit, parentGasLimit, limit-1)
	}
	if min := config.MinGasLimit(); headerGasLimit < min {
		return fmt.Errorf("invalid gas limit below %d", min)
	}
	return nil
}

// GasLimitRange is the lowest and the highest gas limit which the child of a block with parentGasLimit can have
// under a BFT engine: the limit moves by less than parentGasLimit/1024 in one block, as on Ethereum. It does not go
// below Ethereum's minimum, nor below minGasLimit (params.ChainConfig.MinGasLimit), once it is there: a chain
// which starts below, with a low limit in the genesis, climbs step by step. A parent below the divisor has no
// valid child (ok is false), as under VerifyGaslimit.
func GasLimitRange(minGasLimit, parentGasLimit uint64) (lowest, highest uint64, ok bool) {
	if parentGasLimit < params.GasLimitBoundDivisor {
		return 0, 0, false
	}
	step := parentGasLimit/params.GasLimitBoundDivisor - 1
	lowest, highest = parentGasLimit-step, parentGasLimit+step
	for _, floor := range []uint64{params.EthereumMinGasLimit, minGasLimit} {
		if parentGasLimit >= floor && lowest < floor {
			lowest = floor
		}
	}
	return lowest, highest, true
}
