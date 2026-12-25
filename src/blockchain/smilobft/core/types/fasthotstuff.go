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
	"fmt"
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
)

// The header of a Fast-HotStuff chain (consensus/fasthotstuff), Fast-HotStuff of Jalalzai, Niu, Feng and Gai (arXiv 2010.11454 v10)
// on the chain of Jolteon (arXiv 2106.10362, Section 3): the timeout certificate is the AggQC. The extra data is 32 bytes of vanity and the RLP of FastHotStuffExtra: the round of the
// block, the quorum certificate (QC) of its parent, the timeout certificate (TC) of the round before when the proposer
// entered the round by it, and the signature of the proposer. The hash of the block is the hash of the whole header:
// it is the id which the votes sign. The coinbase is the proposer, which is the leader of the round.
var (
	// FastHotStuffDigest is the mix digest of the headers of FastHotStuff chains ("Smilo FastHotStuff").
	FastHotStuffDigest = common.HexToHash("0x0000000000000000000000000000536d696c6f2046617374486f745374756666")

	// ErrInvalidFastHotStuffExtra is returned when the extra data of a FastHotStuff header is not a vanity and a FastHotStuffExtra.
	ErrInvalidFastHotStuffExtra = errors.New("invalid fasthotstuff header extra-data")
	// ErrInvalidFastHotStuffSignature is returned for a signature which is not in the canonical form.
	ErrInvalidFastHotStuffSignature = errors.New("fasthotstuff signature is not canonical")
	// ErrInvalidFastHotStuffQC is returned for a quorum certificate which does not hold.
	ErrInvalidFastHotStuffQC = errors.New("invalid fasthotstuff quorum certificate")
	// ErrInvalidFastHotStuffTC is returned for a timeout certificate which does not hold.
	ErrInvalidFastHotStuffTC = errors.New("invalid fasthotstuff timeout certificate")
)

// FastHotStuffQC is the proof that a quorum of validators voted for the block with the hash in the round: their signatures
// over FastHotStuffVoteHash.
type FastHotStuffQC struct {
	Round uint64
	Hash  common.Hash
	Sigs  [][]byte
	// Agg and Signers are the certificate of a chain with BLS keys (consensus/jcert): one aggregate signature and a bitmap with
	// a bit for each validator of the genesis, in its order. They are trailing and optional, so a QC of a chain without BLS keys
	// encodes as before (golden vectors); a QC has the one form or the other (Sigs empty in the BLS form), and in the form with
	// signatures they are nil, not only empty: an empty slice which is not nil encodes as one more byte.
	Agg     []byte `rlp:"optional"`
	Signers []byte `rlp:"optional"`
}

// FastHotStuffTimeout is what a validator signed when it timed out in a round: the round of the highest QC it had.
type FastHotStuffTimeout struct {
	HighQCRound uint64
	Sig         []byte
}

// FastHotStuffTC is the proof that a quorum of validators timed out in the round. It holds the highest QC of the ones the
// timeouts name, so that the leader of the next round, and the voting rule, have it.
type FastHotStuffTC struct {
	Round   uint64
	Entries []FastHotStuffTimeout
	HighQC  *FastHotStuffQC `rlp:"nil"`
	// Groups are the timeouts of a chain with BLS keys: the validators which named the same highest QC round signed the same
	// message, so each group is one aggregate and a bitmap. The groups are in the order of their rounds, which are all
	// different. Entries is empty then, and Groups is nil in the form with signatures.
	Groups []FastHotStuffTimeoutGroup `rlp:"optional"`
}

// FastHotStuffTimeoutGroup is the timeouts of the validators of Signers (a bitmap over the validators of the genesis) which had
// the QC of the round HighQCRound as their highest, as one BLS aggregate.
type FastHotStuffTimeoutGroup struct {
	HighQCRound uint64
	Agg         []byte
	Signers     []byte
}

// FastHotStuffExtra is what the extra data of a FastHotStuff header holds behind its vanity.
type FastHotStuffExtra struct {
	Round uint64
	QC    *FastHotStuffQC `rlp:"nil"`
	TC    *FastHotStuffTC `rlp:"nil"`
	Seal  []byte
	// The fields below are the validator votes of the chain (consensus/jvals), the same as the ones of the Jolteon extra: trailing
	// and optional, so a header of a chain without votes encodes as before. They are nil when there is nothing to say: an empty
	// slice which is not nil encodes as one more byte, and the header would not be canonical (CanonicalFastHotStuffExtra).
	//
	// Vote is the vote of the proposer to add or to drop a validator, with the BLS key and its proof of a validator to add on a
	// chain with BLS certificates. Checkpoint is what the header of a checkpoint block says about the validators.
	Vote       *ValidatorVote     `rlp:"nil,optional"`
	Key        []byte             `rlp:"optional"`
	Proof      []byte             `rlp:"optional"`
	Checkpoint *JolteonCheckpoint `rlp:"nil,optional"`
}

// HasVoteFields tells whether the extra says anything about validator votes.
func (e *FastHotStuffExtra) HasVoteFields() bool {
	return e.Vote != nil || len(e.Key) != 0 || len(e.Proof) != 0 || e.Checkpoint != nil
}

// VotesView is the part of the extra which the validator votes read (consensus/jvals), as the extra of the chained engines has it.
// It shares the slices and pointers of the extra and has no QC, TC or seal.
func (e *FastHotStuffExtra) VotesView() *JolteonExtra {
	return &JolteonExtra{Round: e.Round, Vote: e.Vote, Key: e.Key, Proof: e.Proof, Checkpoint: e.Checkpoint}
}

// CanonicalFastHotStuffExtra decodes the extra data of the header and checks that it is the one encoding of what it says: the seal
// hash is made from the decoded fields, so a trailing byte which decodes to nothing (an empty string, an empty list) would give a
// second header hash for the same signature.
func CanonicalFastHotStuffExtra(h *Header) (*FastHotStuffExtra, error) {
	extra, err := ExtractFastHotStuffExtra(h)
	if err != nil {
		return nil, err
	}
	again, err := rlp.EncodeToBytes(extra)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(again, h.Extra[BFTExtraVanity:]) {
		return nil, ErrInvalidFastHotStuffExtra
	}
	return extra, nil
}

// ExtractFastHotStuffExtra decodes the FastHotStuffExtra of a header.
func ExtractFastHotStuffExtra(h *Header) (*FastHotStuffExtra, error) {
	if len(h.Extra) < BFTExtraVanity {
		return nil, ErrInvalidFastHotStuffExtra
	}
	extra := new(FastHotStuffExtra)
	if err := rlp.DecodeBytes(h.Extra[BFTExtraVanity:], extra); err != nil {
		return nil, err
	}
	return extra, nil
}

// SetFastHotStuffExtra writes the vanity (kept, zero padded) and the FastHotStuffExtra into the extra data.
func SetFastHotStuffExtra(h *Header, extra *FastHotStuffExtra) error {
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

// FastHotStuffSealHash is the hash the proposer signs: the hash of the header with an empty seal.
func FastHotStuffSealHash(h *Header) (common.Hash, error) {
	extra, err := ExtractFastHotStuffExtra(h)
	if err != nil {
		return common.Hash{}, err
	}
	extra.Seal = nil
	c := CopyHeader(h)
	if err := SetFastHotStuffExtra(c, extra); err != nil {
		return common.Hash{}, err
	}
	return rlpHash([]interface{}{"fasthotstuff/seal/1", c}), nil
}

// FastHotStuffVoteHash is what a vote signs: the round and the id of the block.
func FastHotStuffVoteHash(round uint64, hash common.Hash) common.Hash {
	return rlpHash([]interface{}{"fasthotstuff/vote/1", round, hash})
}

// FastHotStuffTimeoutHash is what a timeout signs: the chain (the hash of its genesis block), the round and the round of the
// highest QC of the validator. A vote is bound to a chain by the hash of the block; a timeout has none, so it has the genesis.
func FastHotStuffTimeoutHash(genesis common.Hash, round, highQCRound uint64) common.Hash {
	return rlpHash([]interface{}{"fasthotstuff/timeout/1", genesis, round, highQCRound})
}

// FastHotStuffRecover is the address which signed the hash. Only the canonical form of a signature is accepted (v is 0 or
// 1, s is in the lower half of the curve order): the other form can be made by anyone from a signature, and it would
// be another hash of a block which holds it.
func FastHotStuffRecover(hash common.Hash, sig []byte) (common.Address, error) {
	if len(sig) != 65 || sig[64] > 1 ||
		!crypto.ValidateSignatureValues(sig[64], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:64]), true) {
		return common.Address{}, ErrInvalidFastHotStuffSignature
	}
	pub, err := crypto.SigToPub(hash.Bytes(), sig)
	if err != nil {
		return common.Address{}, err
	}
	return crypto.PubkeyToAddress(*pub), nil
}

// FastHotStuffSigner recovers the proposer of the header from its seal.
func FastHotStuffSigner(h *Header) (common.Address, error) {
	extra, err := ExtractFastHotStuffExtra(h)
	if err != nil {
		return common.Address{}, err
	}
	hash, err := FastHotStuffSealHash(h)
	if err != nil {
		return common.Address{}, err
	}
	return FastHotStuffRecover(hash, extra.Seal)
}

// FastHotStuffQuorum is the number of validators which make a certificate: ceil(2N/3).
func FastHotStuffQuorum(n int) int { return (2*n + 2) / 3 }

// (inSet and signers are the ones of jolteon.go: the same check of a list of signatures, the domain is in the hash.)

// Verify checks the QC against the validators. The QC of the genesis (round 0, no signatures) is for the caller to accept.
func (qc *FastHotStuffQC) Verify(set []common.Address) error {
	if qc == nil || qc.Round == 0 {
		return ErrInvalidFastHotStuffQC
	}
	if qc.Agg != nil || qc.Signers != nil {
		return fmt.Errorf("%w: the form of a chain with BLS keys", ErrInvalidFastHotStuffQC)
	}
	if err := signers(set, FastHotStuffVoteHash(qc.Round, qc.Hash), qc.Sigs); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidFastHotStuffQC, err)
	}
	return nil
}

// IsGenesis tells whether this is the empty certificate of the genesis block.
func (qc *FastHotStuffQC) IsGenesis(genesis common.Hash) bool {
	return qc != nil && qc.Round == 0 && len(qc.Sigs) == 0 && qc.Agg == nil && qc.Signers == nil && qc.Hash == genesis
}

// HasBLS tells whether the QC has the form of a chain with BLS keys.
func (qc *FastHotStuffQC) HasBLS() bool { return qc != nil && (qc.Agg != nil || qc.Signers != nil) }

// AsJolteon is the QC as the type of consensus/jcert, which checks and makes certificates for the engines of this family. The byte
// slices are shared, not copied: a copy turns an explicit empty slice into a nil one (or the other way) and the form of the
// certificate (which is part of its encoding) would change with it.
func (qc *FastHotStuffQC) AsJolteon() *JolteonQC {
	if qc == nil {
		return nil
	}
	return &JolteonQC{Round: qc.Round, Hash: qc.Hash, Sigs: qc.Sigs, Agg: qc.Agg, Signers: qc.Signers}
}

// FastHotStuffQCOf is the QC of consensus/jcert as the type of this engine (AsJolteon the other way).
func FastHotStuffQCOf(qc *JolteonQC) *FastHotStuffQC {
	if qc == nil {
		return nil
	}
	return &FastHotStuffQC{Round: qc.Round, Hash: qc.Hash, Sigs: qc.Sigs, Agg: qc.Agg, Signers: qc.Signers}
}

// AsJolteon is the TC as the type of consensus/jcert (see FastHotStuffQC.AsJolteon: nothing is copied, nil stays nil).
func (tc *FastHotStuffTC) AsJolteon() *JolteonTC {
	if tc == nil {
		return nil
	}
	j := &JolteonTC{Round: tc.Round, HighQC: tc.HighQC.AsJolteon()}
	if tc.Entries != nil {
		j.Entries = make([]JolteonTimeout, len(tc.Entries))
		for i, e := range tc.Entries {
			j.Entries[i] = JolteonTimeout{HighQCRound: e.HighQCRound, Sig: e.Sig}
		}
	}
	if tc.Groups != nil {
		j.Groups = make([]JolteonTimeoutGroup, len(tc.Groups))
		for i, g := range tc.Groups {
			j.Groups[i] = JolteonTimeoutGroup{HighQCRound: g.HighQCRound, Agg: g.Agg, Signers: g.Signers}
		}
	}
	return j
}

// FastHotStuffTCOf is the TC of consensus/jcert as the type of this engine.
func FastHotStuffTCOf(tc *JolteonTC) *FastHotStuffTC {
	if tc == nil {
		return nil
	}
	f := &FastHotStuffTC{Round: tc.Round, HighQC: FastHotStuffQCOf(tc.HighQC)}
	if tc.Entries != nil {
		f.Entries = make([]FastHotStuffTimeout, len(tc.Entries))
		for i, e := range tc.Entries {
			f.Entries[i] = FastHotStuffTimeout{HighQCRound: e.HighQCRound, Sig: e.Sig}
		}
	}
	if tc.Groups != nil {
		f.Groups = make([]FastHotStuffTimeoutGroup, len(tc.Groups))
		for i, g := range tc.Groups {
			f.Groups[i] = FastHotStuffTimeoutGroup{HighQCRound: g.HighQCRound, Agg: g.Agg, Signers: g.Signers}
		}
	}
	return f
}

// MaxHighQCRound is the highest QC round which the timeouts of the TC name.
func (tc *FastHotStuffTC) MaxHighQCRound() uint64 {
	var max uint64
	for _, e := range tc.Entries {
		if e.HighQCRound > max {
			max = e.HighQCRound
		}
	}
	for _, g := range tc.Groups {
		if g.HighQCRound > max {
			max = g.HighQCRound
		}
	}
	return max
}

// Verify checks the TC: a quorum of distinct validators signed a timeout of the round, each with the round of its highest
// QC below the round, and the QC the TC holds is the highest of those (a QC of the round 0 is the genesis one).
func (tc *FastHotStuffTC) Verify(set []common.Address, genesis common.Hash) error {
	if tc == nil || tc.Round == 0 {
		return ErrInvalidFastHotStuffTC
	}
	if tc.Groups != nil {
		return fmt.Errorf("%w: the form of a chain with BLS keys", ErrInvalidFastHotStuffTC)
	}
	if len(tc.Entries) < FastHotStuffQuorum(len(set)) || len(tc.Entries) > len(set) {
		return fmt.Errorf("%w: %d timeouts for %d validators", ErrInvalidFastHotStuffTC, len(tc.Entries), len(set))
	}
	seen := make(map[common.Address]bool, len(tc.Entries))
	for _, e := range tc.Entries {
		if e.HighQCRound >= tc.Round {
			return fmt.Errorf("%w: a QC of round %d in a timeout of round %d", ErrInvalidFastHotStuffTC, e.HighQCRound, tc.Round)
		}
		a, err := FastHotStuffRecover(FastHotStuffTimeoutHash(genesis, tc.Round, e.HighQCRound), e.Sig)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidFastHotStuffTC, err)
		}
		if !inSet(set, a) || seen[a] {
			return fmt.Errorf("%w: a timeout of %v, a stranger or twice", ErrInvalidFastHotStuffTC, a)
		}
		seen[a] = true
	}
	max := tc.MaxHighQCRound()
	if tc.HighQC == nil || tc.HighQC.Round != max {
		return fmt.Errorf("%w: the QC of the TC is not the highest of the timeouts (%d)", ErrInvalidFastHotStuffTC, max)
	}
	if max == 0 {
		if !tc.HighQC.IsGenesis(genesis) {
			return fmt.Errorf("%w: round 0 and not the genesis QC", ErrInvalidFastHotStuffTC)
		}
		return nil
	}
	return tc.HighQC.Verify(set)
}
