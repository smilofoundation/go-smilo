/*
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
*/
package rawdb

import (
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethdb"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
)

var (
	privateRootPrefix           = []byte("P")
	privateRootOfBlockPrefix    = []byte("Ph") // + block hash: the private root after that block (#295)
	privateBloomPrefix          = []byte("Pb")
	quorumEIP155ActivatedPrefix = []byte("quorum155active")
)

// returns whether we have a chain configuration that can't be updated
// after the EIP155 HF has happened
func GetIsQuorumEIP155Activated(db ethdb.KeyValueReader) bool {
	data, _ := db.Get(quorumEIP155ActivatedPrefix)
	return len(data) == 1
}

// WriteQuorumEIP155Activation writes a flag to the database saying EIP155 HF is enforced
func WriteQuorumEIP155Activation(db ethdb.KeyValueWriter) error {
	return db.Put(quorumEIP155ActivatedPrefix, []byte{1})
}

// GetPrivateStateRoot is the private root which was last written for a block with this public root. Two blocks
// which have the same public root (siblings with other private payloads) share it, and the last one written wins: a
// reader which has the block takes GetPrivateStateRootOfBlock.
func GetPrivateStateRoot(db ethdb.KeyValueReader, blockRoot common.Hash) common.Hash {
	root, _ := db.Get(append(privateRootPrefix[:1:1], blockRoot[:]...))
	if len(root) != common.HashLength {
		// A block without private state: the trie database refuses a zero root.
		return types.EmptyRootHash
	}
	return common.BytesToHash(root)
}

func WritePrivateStateRoot(db ethdb.KeyValueWriter, blockRoot, root common.Hash) error {
	return db.Put(append(privateRootPrefix[:1:1], blockRoot[:]...), root[:])
}

func privateRootOfBlockKey(hash common.Hash) []byte {
	return append(privateRootOfBlockPrefix[:2:2], hash[:]...)
}

// HasPrivateStateRootOfBlock tells whether the private root of the block was written by block: a block of a database
// written before has only the root of its public state.
func HasPrivateStateRootOfBlock(db ethdb.KeyValueReader, hash common.Hash) bool {
	data, _ := db.Get(privateRootOfBlockKey(hash))
	return len(data) == common.HashLength
}

// WritePrivateStateRootOfBlockUnknown says that the block is stored and has not been executed (a side chain whose
// ancestors have no state): it has no private root yet, and the public state of another block with the same public root
// is not its own state. Executing the block writes its root over it.
func WritePrivateStateRootOfBlockUnknown(db ethdb.KeyValueWriter, hash common.Hash) error {
	return db.Put(privateRootOfBlockKey(hash), []byte{0})
}

// PrivateStateRootOfBlockIsUnknown tells whether the block was stored with no execution by WritePrivateStateRootOfBlockUnknown.
func PrivateStateRootOfBlockIsUnknown(db ethdb.KeyValueReader, hash common.Hash) bool {
	data, _ := db.Get(privateRootOfBlockKey(hash))
	return len(data) == 1
}

// GetPrivateStateRootOfBlock is the root of the private state after the block with this hash and public root. It is the
// root which was written for that block; a block which was written before this key existed has the one which was written
// for its public root.
func GetPrivateStateRootOfBlock(db ethdb.KeyValueReader, hash, blockRoot common.Hash) common.Hash {
	if data, _ := db.Get(privateRootOfBlockKey(hash)); len(data) == common.HashLength {
		return common.BytesToHash(data)
	}
	return GetPrivateStateRoot(db, blockRoot)
}

// WritePrivateStateRootOfBlock stores the private root of a block by its hash, and by its public root for what reads it
// by that (and a node of an older release).
func WritePrivateStateRootOfBlock(db ethdb.KeyValueWriter, hash, blockRoot, root common.Hash) error {
	if err := db.Put(privateRootOfBlockKey(hash), root[:]); err != nil {
		return err
	}
	return WritePrivateStateRoot(db, blockRoot, root)
}

// DeletePrivateStateRootOfBlock removes the private root of a block which is deleted. The one of its public root stays:
// other blocks share it.
func DeletePrivateStateRootOfBlock(db ethdb.KeyValueWriter, hash common.Hash) {
	if err := db.Delete(privateRootOfBlockKey(hash)); err != nil {
		log.Crit("Failed to delete the private state root of a block", "err", err)
	}
}

// WritePrivateBlockBloom creates a bloom filter for the given receipts and saves it to the database
// with the number given as identifier (i.e. block number).
func WritePrivateBlockBloom(db ethdb.Database, number uint64, receipts types.Receipts) error {
	// The bloom of each receipt is derived from its logs: the stored value of a private receipt
	// is not trusted to be set.
	var rbloom types.Bloom
	for _, receipt := range receipts {
		bloom := types.CreateBloom(receipt)
		for i := range rbloom {
			rbloom[i] |= bloom[i]
		}
	}
	return db.Put(append(privateBloomPrefix, encodeNumber(number)...), rbloom[:])
}

// GetPrivateBlockBloom retrieves the private bloom associated with the given number.
func GetPrivateBlockBloom(db ethdb.Database, number uint64) (bloom types.Bloom) {
	data, _ := db.Get(append(privateBloomPrefix, encodeNumber(number)...))
	if len(data) > 0 {
		bloom = types.BytesToBloom(data)
	}
	return bloom
}
