// Copyright 2020 The go-ethereum Authors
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

package snapshot

import (
	"bytes"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/ethdb/memorydb"
	"go-smilo/src/blockchain/smilobft/trie"
)

// These tests are go-ethereum's (1.9.23), changed in one way: they find the hashes of the
// trie nodes they corrupt by walking the tries. Upstream's file has them written down, and
// they are the hashes of its accounts. An account of go-smilo also holds SmiloPay and a
// block number, so its nodes have other hashes, and the file's hashes name nodes which are
// not there: one test panicked, and another deleted nothing and passed.

// leafNode returns the hash of the trie node which holds the leaf of the key.
func leafNode(t *testing.T, tr *trie.SecureTrie, key []byte) common.Hash {
	t.Helper()
	hashed := crypto.Keccak256(key)
	it := tr.NodeIterator(nil)
	for it.Next(true) {
		if it.Leaf() && bytes.Equal(it.LeafKey(), hashed) {
			return it.Parent()
		}
	}
	t.Fatalf("no leaf for %q", key)
	return common.Hash{}
}

// deleteNode removes a node from the disk database, which has to hold it.
func deleteNode(t *testing.T, diskdb *memorydb.Database, hash common.Hash) {
	t.Helper()
	if has, _ := diskdb.Has(hash.Bytes()); !has {
		t.Fatalf("node %x is not in the database: the test would corrupt nothing", hash)
	}
	diskdb.Delete(hash.Bytes())
}

// storageTrie makes a storage trie of three slots.
func storageTrie(triedb *trie.Database) (*trie.SecureTrie, common.Hash) {
	stTrie, _ := trie.NewSecure(common.Hash{}, triedb)
	stTrie.Update([]byte("key-1"), []byte("val-1"))
	stTrie.Update([]byte("key-2"), []byte("val-2"))
	stTrie.Update([]byte("key-3"), []byte("val-3"))
	root, _ := stTrie.Commit(nil)
	return stTrie, root
}

// accountTrie makes an account trie of three accounts, the first and the last with the
// storage trie.
func accountTrie(triedb *trie.Database, storage common.Hash) (*trie.SecureTrie, common.Hash) {
	accTrie, _ := trie.NewSecure(common.Hash{}, triedb)
	for i, root := range []common.Hash{storage, emptyRoot, storage} {
		acc := &Account{Balance: big.NewInt(int64(i + 1)), Root: root.Bytes(), CodeHash: emptyCode.Bytes()}
		val, _ := rlp.EncodeToBytes(acc)
		accTrie.Update([]byte{'a', 'c', 'c', '-', byte('1' + i)}, val)
	}
	root, _ := accTrie.Commit(nil)
	return accTrie, root
}

// expectBlocked starts the generator and checks that it does not finish: it has to be
// blocked on the missing node.
func expectBlocked(t *testing.T, diskdb *memorydb.Database, triedb *trie.Database, root common.Hash, what string) {
	t.Helper()
	snap := generateSnapshot(diskdb, triedb, 16, root, nil)
	select {
	case <-snap.genPending:
		// Snapshot generation succeeded
		t.Errorf("Snapshot generated against %s", what)

	case <-time.After(250 * time.Millisecond):
		// Not generated fast enough, hopefully blocked inside on missing trie node fail
	}
	// Signal abortion to the generator and wait for it to tear down
	stop := make(chan *generatorStats)
	snap.genAbort <- stop
	<-stop
}

// Tests that snapshot generation errors out correctly in case of a missing trie
// node in the account trie.
func TestGenerateCorruptAccountTrie(t *testing.T) {
	var (
		diskdb = memorydb.New()
		triedb = trie.NewDatabase(diskdb)
	)
	accTrie, root := accountTrie(triedb, emptyRoot)
	triedb.Commit(root, false, nil)

	// Delete an account trie leaf and ensure the generator chokes
	deleteNode(t, diskdb, leafNode(t, accTrie, []byte("acc-2")))
	expectBlocked(t, diskdb, triedb, root, "a corrupt account trie")
}

// Tests that snapshot generation errors out correctly in case of a missing root
// trie node for a storage trie. It's similar to internal corruption but it is
// handled differently inside the generator.
func TestGenerateMissingStorageTrie(t *testing.T) {
	var (
		diskdb = memorydb.New()
		triedb = trie.NewDatabase(diskdb)
	)
	_, storage := storageTrie(triedb)
	accTrie, root := accountTrie(triedb, storage)

	// We can only corrupt the disk database, so flush the tries out
	triedb.Reference(storage, leafNode(t, accTrie, []byte("acc-1")))
	triedb.Reference(storage, leafNode(t, accTrie, []byte("acc-3")))
	triedb.Commit(root, false, nil)

	// Delete a storage trie root and ensure the generator chokes
	deleteNode(t, diskdb, storage)
	expectBlocked(t, diskdb, triedb, root, "a corrupt storage trie")
}

// Tests that snapshot generation errors out correctly in case of a missing trie
// node in a storage trie.
func TestGenerateCorruptStorageTrie(t *testing.T) {
	var (
		diskdb = memorydb.New()
		triedb = trie.NewDatabase(diskdb)
	)
	stTrie, storage := storageTrie(triedb)
	accTrie, root := accountTrie(triedb, storage)

	// We can only corrupt the disk database, so flush the tries out
	triedb.Reference(storage, leafNode(t, accTrie, []byte("acc-1")))
	triedb.Reference(storage, leafNode(t, accTrie, []byte("acc-3")))
	triedb.Commit(root, false, nil)

	// Delete a storage trie leaf and ensure the generator chokes
	deleteNode(t, diskdb, leafNode(t, stTrie, []byte("key-2")))
	expectBlocked(t, diskdb, triedb, root, "a corrupt storage trie")
}
