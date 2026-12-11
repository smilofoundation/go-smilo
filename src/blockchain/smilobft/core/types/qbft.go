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
	"bytes"
	"errors"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
)

// The header of a QBFT chain (consensus/qbft). The proposer of the block is the coinbase. Everything the validators sign
// is in the extra data: 32 bytes of vanity, then the RLP of QBFTExtra.
//
// The hash of the block does not contain the committed seals and the round (QBFTFilteredHeader), so one block has
// one hash in every round which commits it, and a validator can show that it prepared the same block in an earlier
// round. The committed seal of a validator signs the hash of the header with the round of the commit
// (QBFTHashWithRoundNumber).
var (
	// QBFTDigest is the mix digest of the headers of QBFT chains ("Smilo QBFT").
	QBFTDigest = common.HexToHash("0x00000000000000000000000000000000000000000000536d696c6f2051424654")

	// HotStuffDigest is the mix digest of the headers of HotStuff chains ("Smilo HotStuff"): the header is the one of QBFT
	// (the validators, a reserved vote, the view as the round of the seals, the seals), under its own digest.
	HotStuffDigest = common.HexToHash("0x000000000000000000000000000000000000536d696c6f20486f745374756666")

	// QBFTAuthVote and QBFTDropVote are the vote types of a validator vote.
	QBFTAuthVote = byte(0xFF)
	QBFTDropVote = byte(0x00)

	// ErrInvalidQBFTExtra is returned when the extra data of a QBFT header is not a vanity and a QBFTExtra.
	ErrInvalidQBFTExtra = errors.New("invalid qbft header extra-data")
	// ErrInvalidQBFTVote is returned for a vote which is neither an authorisation nor a drop.
	ErrInvalidQBFTVote = errors.New("invalid qbft validator vote")
)

// ValidatorVote is the vote of the proposer of a block to add (QBFTAuthVote) or remove (QBFTDropVote) a validator.
type ValidatorVote struct {
	RecipientAddress common.Address
	VoteType         byte
}

// QBFTExtra is what the extra data of a QBFT header holds behind its vanity.
type QBFTExtra struct {
	Validators    []common.Address
	Vote          *ValidatorVote `rlp:"nil"`
	Round         uint32
	CommittedSeal [][]byte
}

// ExtractQBFTExtra decodes the QBFTExtra of a header.
func ExtractQBFTExtra(h *Header) (*QBFTExtra, error) {
	if len(h.Extra) < BFTExtraVanity {
		return nil, ErrInvalidQBFTExtra
	}
	extra := new(QBFTExtra)
	if err := rlp.DecodeBytes(h.Extra[BFTExtraVanity:], extra); err != nil {
		return nil, err
	}
	return extra, nil
}

// SetQBFTExtra writes the vanity and the QBFTExtra into the extra data of the header: the first 32 bytes of the
// current extra data are the vanity (zero padded).
func SetQBFTExtra(h *Header, extra *QBFTExtra) error {
	payload, err := rlp.EncodeToBytes(extra)
	if err != nil {
		return err
	}
	vanity := append([]byte{}, h.Extra...)
	if len(vanity) < BFTExtraVanity {
		vanity = append(vanity, bytes.Repeat([]byte{0x00}, BFTExtraVanity-len(vanity))...)
	}
	h.Extra = append(vanity[:BFTExtraVanity], payload...)
	return nil
}

// QBFTFilteredHeader is the header as the hash of the block sees it: no committed seals and round zero. It returns nil if
// the extra data cannot be decoded or encoded.
func QBFTFilteredHeader(h *Header) *Header {
	return QBFTFilteredHeaderWithRound(h, 0)
}

// QBFTFilteredHeaderWithRound is the header without committed seals and with the given round: what the committed
// seals of that round sign. It returns nil if the extra data cannot be decoded or encoded.
func QBFTFilteredHeaderWithRound(h *Header, round uint32) *Header {
	newHeader := CopyHeader(h)
	extra, err := ExtractQBFTExtra(newHeader)
	if err != nil {
		return nil
	}
	extra.CommittedSeal = [][]byte{}
	extra.Round = round
	if err := SetQBFTExtra(newHeader, extra); err != nil {
		return nil
	}
	return newHeader
}

// QBFTHashWithRoundNumber is the hash which the committed seals of the given round sign.
func (h *Header) QBFTHashWithRoundNumber(round uint32) common.Hash {
	if f := QBFTFilteredHeaderWithRound(h, round); f != nil {
		return rlpHash(f)
	}
	return common.Hash{}
}

// QBFTAddressesOfSeals recovers the validators which signed the committed seals of a header, in the order of the seals.
func QBFTAddressesOfSeals(h *Header) ([]common.Address, error) {
	extra, err := ExtractQBFTExtra(h)
	if err != nil {
		return nil, err
	}
	signed := h.QBFTHashWithRoundNumber(extra.Round).Bytes()
	addrs := make([]common.Address, 0, len(extra.CommittedSeal))
	for _, seal := range extra.CommittedSeal {
		addr, err := GetSignatureAddress(signed, seal)
		if err != nil {
			return nil, ErrInvalidSignature
		}
		addrs = append(addrs, addr)
	}
	return addrs, nil
}
