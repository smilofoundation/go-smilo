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

// The header of a Jolteon chain (consensus/jolteon), Jolteon of Gelashvili, Kokoris-Kogias, Sonnino, Spiegelman and Xiang
// (arXiv 2106.10362, Section 3). The extra data is 32 bytes of vanity and the RLP of JolteonExtra: the round of the
// block, the quorum certificate (QC) of its parent, the timeout certificate (TC) of the round before when the proposer
// entered the round by it, and the signature of the proposer. The hash of the block is the hash of the whole header:
// it is the id which the votes sign. The coinbase is the proposer, which is the leader of the round.
var (
	// JolteonDigest is the mix digest of the headers of Jolteon chains ("Smilo Jolteon").
	JolteonDigest = common.HexToHash("0x0000000000000000000000000000000000000000536d696c6f204a6f6c746f6e")

	// ChainedHotStuffDigest is the mix digest of the headers of chained HotStuff chains ("Smilo HS Chain"). Their extra
	// data has the form of Jolteon's (consensus/chainedhotstuff).
	ChainedHotStuffDigest = common.HexToHash("0x000000000000000000000000000000000000536d696c6f20485320436861696e")

	// ErrInvalidJolteonExtra is returned when the extra data of a Jolteon header is not a vanity and a JolteonExtra.
	ErrInvalidJolteonExtra = errors.New("invalid jolteon header extra-data")
	// ErrInvalidJolteonSignature is returned for a signature which is not in the canonical form.
	ErrInvalidJolteonSignature = errors.New("jolteon signature is not canonical")
	// ErrInvalidQC is returned for a quorum certificate which does not hold.
	ErrInvalidQC = errors.New("invalid jolteon quorum certificate")
	// ErrInvalidTC is returned for a timeout certificate which does not hold.
	ErrInvalidTC = errors.New("invalid jolteon timeout certificate")
)

// JolteonQC is the proof that a quorum of validators voted for the block with the hash in the round: their signatures
// over JolteonVoteHash.
type JolteonQC struct {
	Round uint64
	Hash  common.Hash
	Sigs  [][]byte
	// Agg and Signers are the certificate of a chain with BLS keys (consensus/jcert): one aggregate signature and a bitmap
	// with a bit for each validator of the genesis, in its order. They are trailing and optional, so a QC of a chain without
	// BLS keys encodes as before; a QC has the one form or the other (Sigs empty in the BLS form), and in the form with
	// signatures they are nil (not only empty: an empty slice which is not nil encodes as one more byte).
	Agg     []byte `rlp:"optional"`
	Signers []byte `rlp:"optional"`
}

// ChainedHotStuffLeader is the leader of a round of chained HotStuff: each validator leads two rounds in a row. The votes
// go to the leader of the next round, and a commit takes three certified rounds in a row: with one round each, four
// validators of which one is stopped would never have them.
func ChainedHotStuffLeader(set []common.Address, round uint64) common.Address {
	return set[(round/2)%uint64(len(set))]
}

// JolteonTimeout is what a validator signed when it timed out in a round: the round of the highest QC it had.
type JolteonTimeout struct {
	HighQCRound uint64
	Sig         []byte
}

// JolteonTC is the proof that a quorum of validators timed out in the round. It holds the highest QC of the ones the
// timeouts name, so that the leader of the next round, and the voting rule, have it.
type JolteonTC struct {
	Round   uint64
	Entries []JolteonTimeout
	HighQC  *JolteonQC `rlp:"nil"`
	// Groups are the timeouts of a chain with BLS keys: the validators which named the same highest QC round signed the same
	// message, so each group is one aggregate and a bitmap. The groups are in the order of their rounds, which are all
	// different. Entries is empty then, and Groups is nil in the form with signatures.
	Groups []JolteonTimeoutGroup `rlp:"optional"`
}

// JolteonTimeoutGroup is the timeouts of the validators of Signers (a bitmap over the validators of the genesis) which had the
// QC of the round HighQCRound as their highest, as one BLS aggregate.
type JolteonTimeoutGroup struct {
	HighQCRound uint64
	Agg         []byte
	Signers     []byte
}

// JolteonExtra is what the extra data of a Jolteon header holds behind its vanity.
type JolteonExtra struct {
	Round uint64
	QC    *JolteonQC `rlp:"nil"`
	TC    *JolteonTC `rlp:"nil"`
	Seal  []byte
	// The fields below are the validator votes of the chain (consensus/jvals): trailing and optional, so a header of a chain
	// without votes encodes as before. They are nil when there is nothing to say: an empty slice which is not nil encodes
	// as one more byte, and the header would not be canonical (CanonicalJolteonExtra).
	//
	// Vote is the vote of the proposer to add or to drop a validator, with the BLS key and its proof of a validator to add
	// on a chain with BLS certificates. Checkpoint is what the header of a checkpoint block says about the validators.
	Vote       *ValidatorVote     `rlp:"nil,optional"`
	Key        []byte             `rlp:"optional"`
	Proof      []byte             `rlp:"optional"`
	Checkpoint *JolteonCheckpoint `rlp:"nil,optional"`
}

// JolteonCheckpoint is the header of a checkpoint block (a multiple of the epoch) saying the validators: the list which the
// votes of the epoch before made, and what a node needs to go on from this block without reading the ones before it. A
// node which imports the header has checked it against the chain, so the fold of the validators never goes back past it.
type JolteonCheckpoint struct {
	// Validators is the list of this checkpoint, and Keys its BLS keys (empty without BLS certificates).
	Validators []common.Address
	Keys       [][]byte
	// Effective is the list in effect at this block when it is another one (the checkpoint before is not committed yet), with
	// its keys, and PendAt is the number of the checkpoint which brought Validators in: both empty or zero when Validators is in
	// effect.
	Effective     []common.Address
	EffectiveKeys [][]byte
	PendAt        uint64
	// Committed is the number of the highest block which this block's chain commits as it says (consensus/jvals: C).
	Committed uint64
}

// HasVoteFields tells whether the extra says anything about validator votes.
func (e *JolteonExtra) HasVoteFields() bool {
	return e.Vote != nil || len(e.Key) != 0 || len(e.Proof) != 0 || e.Checkpoint != nil
}

// CanonicalJolteonExtra decodes the extra data of the header and checks that it is the one encoding of what it says: the
// seal hash is made from the decoded fields, so a trailing byte which decodes to nothing (an empty string, an empty list)
// would give a second header hash for the same signature.
func CanonicalJolteonExtra(h *Header) (*JolteonExtra, error) {
	extra, err := ExtractJolteonExtra(h)
	if err != nil {
		return nil, err
	}
	again, err := rlp.EncodeToBytes(extra)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(again, h.Extra[BFTExtraVanity:]) {
		return nil, ErrInvalidJolteonExtra
	}
	return extra, nil
}

// ExtractJolteonExtra decodes the JolteonExtra of a header.
func ExtractJolteonExtra(h *Header) (*JolteonExtra, error) {
	if len(h.Extra) < BFTExtraVanity {
		return nil, ErrInvalidJolteonExtra
	}
	extra := new(JolteonExtra)
	if err := rlp.DecodeBytes(h.Extra[BFTExtraVanity:], extra); err != nil {
		return nil, err
	}
	return extra, nil
}

// SetJolteonExtra writes the vanity (kept, zero padded) and the JolteonExtra into the extra data.
func SetJolteonExtra(h *Header, extra *JolteonExtra) error {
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

// JolteonSealHash is the hash the proposer signs: the hash of the header with an empty seal.
func JolteonSealHash(h *Header) (common.Hash, error) {
	extra, err := ExtractJolteonExtra(h)
	if err != nil {
		return common.Hash{}, err
	}
	extra.Seal = nil
	c := CopyHeader(h)
	if err := SetJolteonExtra(c, extra); err != nil {
		return common.Hash{}, err
	}
	return rlpHash([]interface{}{"jolteon/seal/1", c}), nil
}

// JolteonVoteHash is what a vote signs: the round and the id of the block.
func JolteonVoteHash(round uint64, hash common.Hash) common.Hash {
	return rlpHash([]interface{}{"jolteon/vote/1", round, hash})
}

// JolteonTimeoutHash is what a timeout signs: the chain (the hash of its genesis block), the round and the round of the
// highest QC of the validator. A vote is bound to a chain by the hash of the block; a timeout has none, so it has the genesis.
func JolteonTimeoutHash(genesis common.Hash, round, highQCRound uint64) common.Hash {
	return rlpHash([]interface{}{"jolteon/timeout/1", genesis, round, highQCRound})
}

// JolteonRecover is the address which signed the hash. Only the canonical form of a signature is accepted (v is 0 or
// 1, s is in the lower half of the curve order): the other form can be made by anyone from a signature, and it would
// be another hash of a block which holds it.
func JolteonRecover(hash common.Hash, sig []byte) (common.Address, error) {
	if len(sig) != 65 || sig[64] > 1 ||
		!crypto.ValidateSignatureValues(sig[64], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:64]), true) {
		return common.Address{}, ErrInvalidJolteonSignature
	}
	pub, err := crypto.SigToPub(hash.Bytes(), sig)
	if err != nil {
		return common.Address{}, err
	}
	return crypto.PubkeyToAddress(*pub), nil
}

// JolteonSigner recovers the proposer of the header from its seal.
func JolteonSigner(h *Header) (common.Address, error) {
	extra, err := ExtractJolteonExtra(h)
	if err != nil {
		return common.Address{}, err
	}
	hash, err := JolteonSealHash(h)
	if err != nil {
		return common.Address{}, err
	}
	return JolteonRecover(hash, extra.Seal)
}

// JolteonQuorum is the number of validators which make a certificate: ceil(2N/3).
func JolteonQuorum(n int) int { return (2*n + 2) / 3 }

func inSet(set []common.Address, a common.Address) bool {
	for _, v := range set {
		if v == a {
			return true
		}
	}
	return false
}

func signers(set []common.Address, hash common.Hash, sigs [][]byte) error {
	if len(sigs) < JolteonQuorum(len(set)) {
		return fmt.Errorf("%d signatures for %d validators", len(sigs), len(set))
	}
	return signersHold(set, hash, sigs, JolteonQuorum(len(set)), QuorumOf(set))
}

// Holder tells whether a set of signers is enough for a certificate: a quorum of the validators, or, when the validators are
// changing (consensus/jvals), a quorum in every list of the window.
type Holder func(signed map[common.Address]bool) bool

// QuorumOf is the Holder of one list of validators.
func QuorumOf(set []common.Address) Holder {
	q := JolteonQuorum(len(set))
	return func(signed map[common.Address]bool) bool { return len(signed) >= q }
}

// signers checks a list of signatures over one hash: each from a distinct member of the set, and enough of them.
func signersHold(set []common.Address, hash common.Hash, sigs [][]byte, min int, holds Holder) error {
	return signersHoldWith(set, hash, sigs, min, holds, JolteonRecover)
}

// CertHashes are the functions which give what a vote and a timeout sign, and the signer of an ECDSA signature: the ones of the
// engine whose certificates are checked (the engines of this family sign other hashes, so that a signature of one is not one of
// another).
type CertHashes struct {
	Vote    func(round uint64, hash common.Hash) common.Hash
	Timeout func(genesis common.Hash, round, highQCRound uint64) common.Hash
	Recover func(hash common.Hash, sig []byte) (common.Address, error)
}

// JolteonCertHashes are the hashes of Jolteon and of chained HotStuff.
var JolteonCertHashes = CertHashes{Vote: JolteonVoteHash, Timeout: JolteonTimeoutHash, Recover: JolteonRecover}

func signersHoldWith(set []common.Address, hash common.Hash, sigs [][]byte, min int, holds Holder, recoverFn func(common.Hash, []byte) (common.Address, error)) error {
	if len(sigs) < min || len(sigs) > len(set) {
		return fmt.Errorf("%d signatures for %d validators", len(sigs), len(set))
	}
	seen := make(map[common.Address]bool, len(sigs))
	for _, s := range sigs {
		a, err := recoverFn(hash, s)
		if err != nil {
			return err
		}
		if !inSet(set, a) || seen[a] {
			return fmt.Errorf("a signature of %v, a stranger or twice", a)
		}
		seen[a] = true
	}
	if !holds(seen) {
		return fmt.Errorf("%d signatures are not enough for %d validators", len(sigs), len(set))
	}
	return nil
}

// Verify checks the QC against the validators. The QC of the genesis (round 0, no signatures) is for the caller to accept.
func (qc *JolteonQC) Verify(set []common.Address) error {
	return qc.VerifyJoint(set, JolteonQuorum(len(set)), QuorumOf(set))
}

// VerifyJoint is Verify for a set which is the union of the lists of a window, with the Holder of the window; min is the
// number of signatures which every window needs at least (the smallest quorum), to refuse a short one before any recovery.
func (qc *JolteonQC) VerifyJoint(set []common.Address, min int, holds Holder) error {
	return qc.VerifyJointHashed(set, min, holds, JolteonCertHashes)
}

// VerifyJointHashed is VerifyJoint with the hashes of another engine of the family.
func (qc *JolteonQC) VerifyJointHashed(set []common.Address, min int, holds Holder, h CertHashes) error {
	if qc == nil || qc.Round == 0 || qc.Agg != nil || qc.Signers != nil {
		return ErrInvalidQC
	}
	if err := signersHoldWith(set, h.Vote(qc.Round, qc.Hash), qc.Sigs, min, holds, h.Recover); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidQC, err)
	}
	return nil
}

// IsGenesis tells whether this is the empty certificate of the genesis block.
func (qc *JolteonQC) IsGenesis(genesis common.Hash) bool {
	return qc != nil && qc.Round == 0 && len(qc.Sigs) == 0 && qc.Agg == nil && qc.Signers == nil && qc.Hash == genesis
}

// HasBLS tells whether the QC has the form of a chain with BLS keys.
func (qc *JolteonQC) HasBLS() bool { return qc != nil && (qc.Agg != nil || qc.Signers != nil) }

// MaxHighQCRound is the highest QC round which the timeouts of the TC name.
func (tc *JolteonTC) MaxHighQCRound() uint64 {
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
func (tc *JolteonTC) Verify(set []common.Address, genesis common.Hash) error {
	if err := tc.VerifyJoint(set, JolteonQuorum(len(set)), genesis, QuorumOf(set)); err != nil {
		return err
	}
	if tc.MaxHighQCRound() == 0 {
		return nil
	}
	return tc.HighQC.Verify(set)
}

// VerifyJoint is Verify for a set which is the union of the lists of a window, with the Holder of the window. It does not
// check the QC which the TC holds (a QC of a block has the window of its block): see consensus/jcert.
func (tc *JolteonTC) VerifyJoint(set []common.Address, min int, genesis common.Hash, holds Holder) error {
	return tc.VerifyJointHashed(set, min, genesis, holds, JolteonCertHashes)
}

// VerifyJointHashed is VerifyJoint with the hashes of another engine of the family.
func (tc *JolteonTC) VerifyJointHashed(set []common.Address, min int, genesis common.Hash, holds Holder, h CertHashes) error {
	if tc == nil || tc.Round == 0 || tc.Groups != nil {
		return ErrInvalidTC
	}
	if len(tc.Entries) < min || len(tc.Entries) > len(set) {
		return fmt.Errorf("%w: %d timeouts for %d validators", ErrInvalidTC, len(tc.Entries), len(set))
	}
	seen := make(map[common.Address]bool, len(tc.Entries))
	for _, e := range tc.Entries {
		if e.HighQCRound >= tc.Round {
			return fmt.Errorf("%w: a QC of round %d in a timeout of round %d", ErrInvalidTC, e.HighQCRound, tc.Round)
		}
		a, err := h.Recover(h.Timeout(genesis, tc.Round, e.HighQCRound), e.Sig)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrInvalidTC, err)
		}
		if !inSet(set, a) || seen[a] {
			return fmt.Errorf("%w: a timeout of %v, a stranger or twice", ErrInvalidTC, a)
		}
		seen[a] = true
	}
	if !holds(seen) {
		return fmt.Errorf("%w: %d timeouts are not enough for %d validators", ErrInvalidTC, len(tc.Entries), len(set))
	}
	max := tc.MaxHighQCRound()
	if tc.HighQC == nil || tc.HighQC.Round != max {
		return fmt.Errorf("%w: the QC of the TC is not the highest of the timeouts (%d)", ErrInvalidTC, max)
	}
	if max == 0 {
		if !tc.HighQC.IsGenesis(genesis) {
			return fmt.Errorf("%w: round 0 and not the genesis QC", ErrInvalidTC)
		}
		return nil
	}
	return nil
}
