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
	"crypto/ecdsa"
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/consensus/reproposal/reproposaltest"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// On a chain with "receiptsLimitBlock" a validator does not prepare a block whose receipts are too large for a node which syncs, though it is right otherwise.
func TestVerifyRefusesLargeReceipts(t *testing.T) {
	key, _ := crypto.GenerateKey()
	for _, limited := range []bool{false, true} {
		testVerifyLargeReceipts(t, key, limited)
	}
}

func testVerifyLargeReceipts(t *testing.T, key *ecdsa.PrivateKey, limited bool) {
	c := newChain(t, 4)
	c.genesis.Alloc[crypto.PubkeyToAddress(key.PublicKey)] = core.GenesisAccount{Balance: new(big.Int).Lsh(common.Big1, 100)}
	c.genesis.GasLimit = 2 * reproposaltest.LogGas
	c.genesis.Config.NoSmiloPay = true
	c.genesis.Config.ReceiptsLimitBlock = nil
	if limited {
		c.genesis.Config.ReceiptsLimitBlock = new(big.Int)
	}
	c = c.copy(t)

	block := func(times byte) *types.Block {
		parent := c.chain.Genesis()
		header := c.next(t, parent).Header()
		header.GasUsed = 0
		state, txs, receipts, err := reproposaltest.Execute(c.chain, header, parent.Header(), key, times)
		if err != nil {
			t.Fatal(err)
		}
		block, err := c.engine.Finalize(c.chain, header, state, txs, nil, receipts, nil)
		if err != nil {
			t.Fatal(err)
		}
		return block
	}
	if _, err := c.engine.Verify(block(10)); err != nil {
		t.Fatalf("a block with 1.3 MiB of receipts: %v", err)
	}
	_, err := c.engine.Verify(block(100))
	if !limited && err != nil {
		t.Fatalf("without the rule: %v", err)
	}
	if limited && !errors.Is(err, core.ErrReceiptsTooLarge) {
		t.Fatalf("a block with 12.5 MiB of receipts: %v", err)
	}
}
