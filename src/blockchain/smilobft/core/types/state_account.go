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

package types

import (
	"bytes"
	"io"
	"math/big"
	"sync/atomic"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/holiman/uint256"
)

// StateAccount is the go-smilo consensus representation of accounts: besides the four fields of
// Ethereum's it holds the SmiloPay of the account and the block at which it was last updated.
// These objects are stored in the main account trie.
type StateAccount struct {
	Nonce       uint64
	Balance     *uint256.Int
	SmiloPay    *big.Int
	BlockNumber *big.Int
	Root        common.Hash // merkle root of the storage trie
	CodeHash    []byte
}

// plainAccounts is the encoding of the accounts of the process: false is the one of go-smilo (six fields, with the
// SmiloPay of the account and the block it was updated at), true is the one of Ethereum (four fields: nonce, balance,
// storage root, code hash), where the state roots, and the genesis hash, are go-ethereum's. It follows the chain
// (ChainConfig.NoSmiloPay): the genesis code and the blockchain set it. A node runs one chain, so a setting of the
// process is enough, and the trie, the snapshot and the sync code stay as they are.
var plainAccounts atomic.Bool

// SetPlainAccounts sets the encoding of the accounts (see plainAccounts) and returns the one it replaces.
func SetPlainAccounts(plain bool) (previous bool) { return plainAccounts.Swap(plain) }

// PlainAccounts reports whether the accounts are encoded as Ethereum's.
func PlainAccounts() bool { return plainAccounts.Load() }

// plainAccount is the account of Ethereum: no SmiloPay and no block number.
type plainAccount struct {
	Nonce    uint64
	Balance  *uint256.Int
	Root     common.Hash
	CodeHash []byte
}

// stateAccountRLP is StateAccount without its methods, for the encoding of go-smilo.
type stateAccountRLP StateAccount

// EncodeRLP implements rlp.Encoder: six fields, or four on a chain without SmiloPay.
func (acct StateAccount) EncodeRLP(w io.Writer) error {
	if plainAccounts.Load() {
		return rlp.Encode(w, &plainAccount{Nonce: acct.Nonce, Balance: acct.Balance, Root: acct.Root, CodeHash: acct.CodeHash})
	}
	return rlp.Encode(w, stateAccountRLP(acct))
}

// DecodeRLP implements rlp.Decoder. An account of a chain without SmiloPay has none, and is updated at block 0.
func (acct *StateAccount) DecodeRLP(s *rlp.Stream) error {
	if plainAccounts.Load() {
		var plain plainAccount
		if err := s.Decode(&plain); err != nil {
			return err
		}
		*acct = StateAccount{Nonce: plain.Nonce, Balance: plain.Balance, SmiloPay: new(big.Int), BlockNumber: new(big.Int), Root: plain.Root, CodeHash: plain.CodeHash}
		return nil
	}
	var full stateAccountRLP
	if err := s.Decode(&full); err != nil {
		return err
	}
	*acct = StateAccount(full)
	return nil
}

// NewEmptyStateAccount constructs an empty state account.
func NewEmptyStateAccount() *StateAccount {
	return &StateAccount{
		Balance:     new(uint256.Int),
		SmiloPay:    new(big.Int),
		BlockNumber: new(big.Int),
		Root:        EmptyRootHash,
		CodeHash:    EmptyCodeHash.Bytes(),
	}
}

// Copy returns a deep-copied state account object.
func (acct *StateAccount) Copy() *StateAccount {
	cp := func(v *big.Int) *big.Int {
		if v == nil {
			return nil
		}
		return new(big.Int).Set(v)
	}
	var balance *uint256.Int
	if acct.Balance != nil {
		balance = new(uint256.Int).Set(acct.Balance)
	}
	return &StateAccount{
		Nonce:       acct.Nonce,
		Balance:     balance,
		SmiloPay:    cp(acct.SmiloPay),
		BlockNumber: cp(acct.BlockNumber),
		Root:        acct.Root,
		CodeHash:    common.CopyBytes(acct.CodeHash),
	}
}

// SlimAccount is the snapshot form of an account: the root and the code hash are
// nil when they are the empty ones. It carries SmiloPay and the block number as the
// account in the trie does (core/state/snapshot holds the same encoding).
type SlimAccount struct {
	Nonce       uint64
	Balance     *uint256.Int
	SmiloPay    *big.Int
	BlockNumber *big.Int
	Root        []byte // Nil if root equals to EmptyRootHash
	CodeHash    []byte // Nil if hash equals to EmptyCodeHash
}

// plainSlimAccount is the slim account of Ethereum.
type plainSlimAccount struct {
	Nonce    uint64
	Balance  *uint256.Int
	Root     []byte // Nil if root equals to EmptyRootHash
	CodeHash []byte // Nil if hash equals to EmptyCodeHash
}

// slimAccountRLP is SlimAccount without its methods, for the encoding of go-smilo.
type slimAccountRLP SlimAccount

// EncodeRLP implements rlp.Encoder: six fields, or four on a chain without SmiloPay.
func (acct SlimAccount) EncodeRLP(w io.Writer) error {
	if plainAccounts.Load() {
		return rlp.Encode(w, &plainSlimAccount{Nonce: acct.Nonce, Balance: acct.Balance, Root: acct.Root, CodeHash: acct.CodeHash})
	}
	return rlp.Encode(w, slimAccountRLP(acct))
}

// DecodeRLP implements rlp.Decoder.
func (acct *SlimAccount) DecodeRLP(s *rlp.Stream) error {
	if plainAccounts.Load() {
		var plain plainSlimAccount
		if err := s.Decode(&plain); err != nil {
			return err
		}
		*acct = SlimAccount{Nonce: plain.Nonce, Balance: plain.Balance, SmiloPay: new(big.Int), BlockNumber: new(big.Int), Root: plain.Root, CodeHash: plain.CodeHash}
		return nil
	}
	var full slimAccountRLP
	if err := s.Decode(&full); err != nil {
		return err
	}
	*acct = SlimAccount(full)
	return nil
}

// SlimAccountRLP encodes the state account in 'slim RLP' format.
func SlimAccountRLP(account StateAccount) []byte {
	slim := SlimAccount{
		Nonce:       account.Nonce,
		Balance:     account.Balance,
		SmiloPay:    account.SmiloPay,
		BlockNumber: account.BlockNumber,
	}
	if account.Root != EmptyRootHash {
		slim.Root = account.Root[:]
	}
	if !bytes.Equal(account.CodeHash, EmptyCodeHash[:]) {
		slim.CodeHash = account.CodeHash
	}
	data, err := rlp.EncodeToBytes(slim)
	if err != nil {
		panic(err)
	}
	return data
}

// FullAccount decodes the data on the 'slim RLP' format and returns
// the consensus format account.
func FullAccount(data []byte) (*StateAccount, error) {
	var slim SlimAccount
	if err := rlp.DecodeBytes(data, &slim); err != nil {
		return nil, err
	}
	account := StateAccount{
		Nonce:       slim.Nonce,
		Balance:     slim.Balance,
		SmiloPay:    slim.SmiloPay,
		BlockNumber: slim.BlockNumber,
	}
	if len(slim.Root) == 0 {
		account.Root = EmptyRootHash
	} else {
		account.Root = common.BytesToHash(slim.Root)
	}
	if len(slim.CodeHash) == 0 {
		account.CodeHash = EmptyCodeHash[:]
	} else {
		account.CodeHash = slim.CodeHash
	}
	return &account, nil
}

// FullAccountRLP converts data on the 'slim RLP' format into the full RLP-format.
func FullAccountRLP(data []byte) ([]byte, error) {
	account, err := FullAccount(data)
	if err != nil {
		return nil, err
	}
	return rlp.EncodeToBytes(account)
}
