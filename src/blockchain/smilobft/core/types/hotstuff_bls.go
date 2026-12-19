package types

import (
	"bytes"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
)

// The header of a HotStuff chain from the block of the BLS certificates on ("bls-block", consensus/hotstuff). It is the
// header of before with a digest of its own and another extra data: the committed seals are one BLS aggregate signature
// and a bitmap of who signed, over the validators of the header before; votes carry the key of a new validator; and a
// checkpoint block carries the keys of the validators it names.

var (
	// HotStuffBLSDigest is the mix digest of those headers ("Smilo HotStuff BLS").
	HotStuffBLSDigest = common.HexToHash("0x0000000000000000000000000000536d696c6f20486f74537475666620424c53")
)

// BLSVote is a validator vote with the BLS key of the validator to add, and the proof that somebody holds that key. A vote
// to drop a validator carries neither.
type BLSVote struct {
	RecipientAddress common.Address
	VoteType         byte
	Key              []byte
	Proof            []byte
}

// BLSExtra is what the extra data of such a header holds behind its vanity.
type BLSExtra struct {
	Validators []common.Address
	Vote       *BLSVote `rlp:"nil"`
	// Keys are the BLS keys of Validators, in their order, in a checkpoint block; empty in the others
	Keys  [][]byte
	Round uint32
	// Signature is the aggregate of the committed seals, empty in a proposal. Signers has a bit for each validator of the
	// header before, in its order: bit i of byte i/8 is validator i.
	Signature []byte
	Signers   []byte
}

// ExtractBLSExtra decodes the BLSExtra of a header.
func ExtractBLSExtra(h *Header) (*BLSExtra, error) {
	if len(h.Extra) < BFTExtraVanity {
		return nil, ErrInvalidQBFTExtra
	}
	extra := new(BLSExtra)
	if err := rlp.DecodeBytes(h.Extra[BFTExtraVanity:], extra); err != nil {
		return nil, err
	}
	return extra, nil
}

// SetBLSExtra writes the vanity and the BLSExtra into the extra data of the header, as SetQBFTExtra does.
func SetBLSExtra(h *Header, extra *BLSExtra) error {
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

// BLSFilteredHeader is the header without the aggregate and the bitmap and with the given round: with round 0 what the hash
// of the block sees (different quorums of one block give one hash), else what the committed seals of the round sign. It
// returns nil if the extra data cannot be decoded or encoded.
func BLSFilteredHeader(h *Header, round uint32) *Header {
	newHeader := CopyHeader(h)
	extra, err := ExtractBLSExtra(newHeader)
	if err != nil {
		return nil
	}
	extra.Signature, extra.Signers, extra.Round = []byte{}, []byte{}, round
	if err := SetBLSExtra(newHeader, extra); err != nil {
		return nil
	}
	return newHeader
}

// SealHashWithRound is the hash which the committed seals of the round sign, for a QBFT or HotStuff header of either form;
// the zero hash when the extra data cannot be read.
func (h *Header) SealHashWithRound(round uint32) common.Hash {
	if h.MixDigest != HotStuffBLSDigest {
		return h.QBFTHashWithRoundNumber(round)
	}
	if f := BLSFilteredHeader(h, round); f != nil {
		return rlpHash(f)
	}
	return common.Hash{}
}

// HeaderValidators is what a QBFT or HotStuff header of either form says about the validators.
type HeaderValidators struct {
	Validators []common.Address
	Vote       *ValidatorVote
	Key, Proof []byte   // of the vote
	Keys       [][]byte // of Validators, in a checkpoint block of the BLS form
}

// ReadHeaderValidators reads it from the extra data.
func ReadHeaderValidators(h *Header) (*HeaderValidators, error) {
	if h.MixDigest == HotStuffBLSDigest {
		extra, err := ExtractBLSExtra(h)
		if err != nil {
			return nil, err
		}
		out := &HeaderValidators{Validators: extra.Validators, Keys: extra.Keys}
		if v := extra.Vote; v != nil {
			out.Vote = &ValidatorVote{RecipientAddress: v.RecipientAddress, VoteType: v.VoteType}
			out.Key, out.Proof = v.Key, v.Proof
		}
		return out, nil
	}
	extra, err := ExtractQBFTExtra(h)
	if err != nil {
		return nil, err
	}
	return &HeaderValidators{Validators: extra.Validators, Vote: extra.Vote}, nil
}
