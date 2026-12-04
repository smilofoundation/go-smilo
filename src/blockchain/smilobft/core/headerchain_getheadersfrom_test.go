// Copyright 2021 The go-smilo Authors
// This file is part of the go-smilo library.
//
// The go-smilo library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-smilo library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-smilo library. If not, see <http://www.gnu.org/licenses/>.

package core

import (
	"testing"

	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// The eth protocol of go-ethereum 1.10.14 answers a header request from the rlp of the headers
// (BlockChain.GetHeadersFrom), going backwards from a number: the part of the request which is
// past the head is dropped, not refused, and an unknown number gives nothing. go-smilo's
// BlockChain and HeaderChain are its own, so the method was ported by hand.
func TestGetHeadersFrom(t *testing.T) {
	_, chain, err := newCanonical(ethash.NewFaker(), 10, true)
	if err != nil {
		t.Fatal(err)
	}
	defer chain.Stop()

	decode := func(raw []rlp.RawValue) []uint64 {
		var numbers []uint64
		for _, item := range raw {
			var header types.Header
			if err := rlp.DecodeBytes(item, &header); err != nil {
				t.Fatal(err)
			}
			numbers = append(numbers, header.Number.Uint64())
		}
		return numbers
	}
	tests := []struct {
		number, count uint64
		want          []uint64
	}{
		{number: 10, count: 3, want: []uint64{10, 9, 8}},
		{number: 5, count: 6, want: []uint64{5, 4, 3, 2, 1, 0}},
		{number: 2, count: 1, want: []uint64{2}},
		// a request which starts past the head: the part below the head is served
		{number: 12, count: 4, want: []uint64{10, 9}},
		// a request which is entirely past the head
		{number: 20, count: 5, want: nil},
		{number: 12, count: 2, want: nil},
	}
	// Twice: the first run reads the database, the second the cache of the header chain.
	for run := 0; run < 2; run++ {
		for _, tt := range tests {
			have := decode(chain.GetHeadersFrom(tt.number, tt.count))
			if len(have) != len(tt.want) {
				t.Errorf("run %d, GetHeadersFrom(%d, %d): have %v, want %v", run, tt.number, tt.count, have, tt.want)
				continue
			}
			for i := range have {
				if have[i] != tt.want[i] {
					t.Errorf("run %d, GetHeadersFrom(%d, %d): have %v, want %v", run, tt.number, tt.count, have, tt.want)
					break
				}
			}
		}
	}
}
