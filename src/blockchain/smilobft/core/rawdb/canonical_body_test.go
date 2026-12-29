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

package rawdb

import (
	"bytes"
	"math/big"
	"sync"
	"testing"
	"time"

	"go-smilo/src/blockchain/smilobft/core/types"
)

func testCanonicalBlock(number uint64) *types.Block {
	return types.NewBlockWithHeader(&types.Header{
		Number:      new(big.Int).SetUint64(number),
		Extra:       []byte("canonical body test"),
		Difficulty:  big.NewInt(1),
		UncleHash:   types.EmptyUncleHash,
		TxHash:      types.EmptyRootHash,
		ReceiptHash: types.EmptyRootHash,
	})
}

// A block which is not in the freezer is read from the key-value store by its canonical hash
// (go-ethereum 1.10.15, #24189: the old code asked for the hash with `ReadCanonicalHash`, which takes
// the read lock of the freezer a second time).
func TestReadCanonicalBodyRLPFromKeyValueStore(t *testing.T) {
	db, err := NewDatabaseWithFreezer(NewMemoryDatabase(), t.TempDir(), "", false)
	if err != nil {
		t.Fatalf("failed to create database with ancient backend: %v", err)
	}
	defer db.Close()

	block := testCanonicalBlock(7)
	WriteBlock(db, block)
	WriteCanonicalHash(db, block.Hash(), block.NumberU64())

	have := ReadCanonicalBodyRLP(db, block.NumberU64(), nil)
	want := ReadBodyRLP(db, block.Hash(), block.NumberU64())
	if len(want) == 0 || !bytes.Equal(have, want) {
		t.Fatalf("canonical body: have %x, want %x", have, want)
	}
	if blob := ReadCanonicalBodyRLP(db, 8, nil); len(blob) != 0 {
		t.Fatalf("body of a block which does not exist: %x", blob)
	}
}

// Readers of a block which is not in the freezer must not hang while the freezer is written to.
func TestReadCanonicalBodyRLPWhileTheFreezerIsWritten(t *testing.T) {
	db, err := NewDatabaseWithFreezer(NewMemoryDatabase(), t.TempDir(), "", false)
	if err != nil {
		t.Fatalf("failed to create database with ancient backend: %v", err)
	}
	// Not closed by a defer: closing waits for the lock which the hang we test for holds.

	var (
		stop = make(chan struct{})
		done = make(chan struct{})
		wg   sync.WaitGroup
	)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					ReadCanonicalBodyRLP(db, 1000000, nil) // not in the freezer
				}
			}
		}()
	}
	go func() {
		defer close(done)
		for n := uint64(0); n < 300; n++ {
			block := testCanonicalBlock(n)
			if _, err := WriteAncientBlocks(db, []*types.Block{block}, []types.Receipts{nil}, big.NewInt(1)); err != nil {
				t.Errorf("failed to write block %d: %v", n, err)
				return
			}
		}
	}()
	select {
	case <-done:
	case <-time.After(120 * time.Second):
		close(stop)
		t.Fatal("the freezer writer is blocked by the readers of a canonical body")
	}
	close(stop)
	wg.Wait()
	db.Close()
}
