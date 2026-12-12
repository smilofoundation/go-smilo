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

package types

import (
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
)

// The header of a Raft chain (consensus/raft): the extra data is 32 bytes of vanity and the 65 byte signature of the
// member which led the cluster when it proposed the block (as Clique has it). The signature is over RaftSealHash, the
// header without it. The coinbase is the signer. The hash of the block includes the signature: the Raft log orders the
// blocks, and only one block of a height is ever applied.
var (
	// RaftDigest is the mix digest of the headers of Raft chains ("Smilo Raft").
	RaftDigest = common.HexToHash("0x00000000000000000000000000000000000000000000536d696c6f2052616674")

	// ErrInvalidRaftExtra is returned when the extra data of a Raft header is not a vanity and a signature.
	ErrInvalidRaftExtra = errors.New("invalid raft header extra-data")
)

const (
	// RaftExtraVanity is the length of the vanity at the start of the extra data of a Raft header.
	RaftExtraVanity = 32
	// RaftExtraSeal is the length of the signature at the end of the extra data of a Raft header.
	RaftExtraSeal = 65
)

// RaftSealHash is the hash the member signs: the hash of the header with the signature taken from the extra data.
func RaftSealHash(h *Header) (common.Hash, error) {
	if len(h.Extra) != RaftExtraVanity+RaftExtraSeal {
		return common.Hash{}, ErrInvalidRaftExtra
	}
	c := CopyHeader(h)
	c.Extra = c.Extra[:RaftExtraVanity]
	return rlpHash(c), nil
}

// RaftSigner recovers the address which signed the header.
func RaftSigner(h *Header) (common.Address, error) {
	hash, err := RaftSealHash(h)
	if err != nil {
		return common.Address{}, err
	}
	pub, err := crypto.SigToPub(hash.Bytes(), h.Extra[RaftExtraVanity:])
	if err != nil {
		return common.Address{}, err
	}
	return crypto.PubkeyToAddress(*pub), nil
}
