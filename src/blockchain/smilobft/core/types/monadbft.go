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
	"sort"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
)

// The header and the certificates of a MonadBFT chain (consensus/monadbft), MonadBFT of Jalalzai, Babel, Komatovic,
// Klenze, Das, Elsheimy, Setrin, Bergschneider and Gilkalaye (arXiv 2502.20692). The extra data of a block is 32 bytes of
// vanity and the RLP of MonadExtra: the view in which the block was made (the view of its first proposal), the QC of its
// parent, and the seal of the leader of that view. The hash of the block (the id the votes sign) is the hash of the whole
// header. A block can be proposed again in a later view, with another proposal id (the hash of the block and the view).
var (
	// MonadDigest is the mix digest of the headers of MonadBFT chains ("Smilo Monad").
	MonadDigest = common.HexToHash("0x000000000000000000000000000000000000000000536d696c6f204d6f6e6164")

	// ErrInvalidMonadExtra is returned when the extra data of a MonadBFT header is not a vanity and a MonadExtra.
	ErrInvalidMonadExtra = errors.New("invalid monadbft header extra-data")
	// ErrInvalidMonadQC, ErrInvalidMonadTC, ErrInvalidMonadNEC and ErrInvalidMonadTip name the certificates which do not hold.
	ErrInvalidMonadQC  = errors.New("invalid monadbft quorum certificate")
	ErrInvalidMonadTC  = errors.New("invalid monadbft timeout certificate")
	ErrInvalidMonadNEC = errors.New("invalid monadbft no-endorsement certificate")
	ErrInvalidMonadTip = errors.New("invalid monadbft tip")
)

// MonadProposalID is the id of a proposal: the hash of the block and the view of the proposal.
func MonadProposalID(blockHash common.Hash, view uint64) common.Hash {
	return rlpHash([]interface{}{"monad/proposal/1", blockHash, view})
}

// MonadBindHash is what the leader signs over the TC and the NEC of a proposal which has one (the proposal signature is over the id only,
// and a certificate which is not signed by the leader proves nothing against it): the id, and the hash of each certificate, zero for none.
func MonadBindHash(id, tc, nec common.Hash) common.Hash {
	return rlpHash([]interface{}{"monad/bind/1", id, tc, nec})
}

// MonadAttachmentHashes are the hashes of the TC and the NEC of a proposal, as MonadBindHash takes them (zero for none).
func MonadAttachmentHashes(tc *MonadTC, nec *MonadNEC) (common.Hash, common.Hash) {
	var h, n common.Hash
	if tc != nil {
		h = rlpHash(tc)
	}
	if nec != nil {
		n = rlpHash(nec)
	}
	return h, n
}

// MonadVoteHash is what a vote signs: the view, the block and the proposal id.
func MonadVoteHash(view uint64, blockHash common.Hash) common.Hash {
	return rlpHash([]interface{}{"monad/vote/1", view, blockHash, MonadProposalID(blockHash, view)})
}

// MonadTimeoutHash is what a timeout signs: the chain, the view, the view of the tip (0 for none) and the view of the QC.
func MonadTimeoutHash(genesis common.Hash, view, tipView, qcView uint64) common.Hash {
	return rlpHash([]interface{}{"monad/timeout/1", genesis, view, tipView, qcView})
}

// MonadNEHash is what a no-endorsement message signs: the view and the view of the QC of the high tip.
func MonadNEHash(genesis common.Hash, view, highTipQCView uint64) common.Hash {
	return rlpHash([]interface{}{"monad/ne/1", genesis, view, highTipQCView})
}

// MonadQC is the proof that a quorum voted in the view for the block: signatures over MonadVoteHash. The view can be above
// the view of the block: the QC of a proposal again of the block.
type MonadQC struct {
	View      uint64
	BlockHash common.Hash
	Sigs      [][]byte
	// Agg and Signers are the certificate of a chain with BLS keys (consensus/monadcert): one aggregate signature and a bitmap with a
	// bit for each validator of the genesis, in its order. They are trailing and optional, so a QC of a chain without BLS keys encodes
	// as before (golden vectors); a QC has the one form or the other (Sigs empty in the BLS form), and in the form with signatures they
	// are nil, not only empty: an empty slice which is not nil encodes as one more byte.
	Agg     []byte `rlp:"optional"`
	Signers []byte `rlp:"optional"`
}

// HasBLS tells whether the certificate has a field of the BLS form.
func (qc *MonadQC) HasBLS() bool { return qc.Agg != nil || qc.Signers != nil }

// ProposalID is the id of the proposal the QC is for.
func (qc *MonadQC) ProposalID() common.Hash { return MonadProposalID(qc.BlockHash, qc.View) }

// IsGenesis tells whether this is the empty certificate of the genesis block.
func (qc *MonadQC) IsGenesis(genesis common.Hash) bool {
	return qc != nil && qc.View == 0 && len(qc.Sigs) == 0 && qc.BlockHash == genesis && !qc.HasBLS()
}

// Verify checks the QC against the validators (the genesis QC is for the caller to accept).
func (qc *MonadQC) Verify(set []common.Address) error {
	return qc.VerifyJoint(set, JolteonQuorum(len(set)), QuorumOf(set))
}

// VerifyJoint is Verify for a set which is the union of the lists of a window (consensus/jvals), with the Holder of the window; min is
// the number of signatures every window needs at least (the smallest quorum), to refuse a short one before any recovery.
func (qc *MonadQC) VerifyJoint(set []common.Address, min int, holds Holder) error {
	if qc == nil || qc.View == 0 || qc.HasBLS() {
		return ErrInvalidMonadQC
	}
	if err := signersHold(set, MonadVoteHash(qc.View, qc.BlockHash), qc.Sigs, min, holds); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidMonadQC, err)
	}
	return nil
}

// MonadExtra is what the extra data of a MonadBFT header holds behind its vanity.
type MonadExtra struct {
	BlockView uint64
	QC        *MonadQC `rlp:"nil"`
	Seal      []byte
	// The fields below are the validator votes of the chain (consensus/jvals), as in the extra of Jolteon and Fast-HotStuff: trailing
	// and optional, so a header of a chain without votes encodes as before. They are nil when there is nothing to say: an empty slice
	// which is not nil encodes as one more byte, and the header would not be canonical (CanonicalMonadExtra).
	//
	// Vote is the vote of the proposer to add or to drop a validator, with the BLS key and its proof of a validator to add on a chain
	// with BLS certificates. Checkpoint is what the header of a checkpoint block says about the validators.
	Vote       *ValidatorVote     `rlp:"nil,optional"`
	Key        []byte             `rlp:"optional"`
	Proof      []byte             `rlp:"optional"`
	Checkpoint *JolteonCheckpoint `rlp:"nil,optional"`
}

// HasVoteFields tells whether the extra says anything about validator votes.
func (e *MonadExtra) HasVoteFields() bool {
	return e.Vote != nil || e.Key != nil || e.Proof != nil || e.Checkpoint != nil
}

// VotesView is the part of the extra which the validator votes read (consensus/jvals), as the extra of the chained engines has it. Its
// Round is the view of the QC the header carries, not the view of the block: a block which is proposed again is certified in a later
// view than its own, and the commit rule of the engine (a QC of the view of its block, one above the view of the QC it carries) is the
// rule "the QC views of two blocks in a row are consecutive". It shares the slices and pointers of the extra and has no QC or seal.
func (e *MonadExtra) VotesView() *JolteonExtra {
	var round uint64
	if e.QC != nil {
		round = e.QC.View
	}
	return &JolteonExtra{Round: round, Vote: e.Vote, Key: e.Key, Proof: e.Proof, Checkpoint: e.Checkpoint}
}

// ExtractMonadExtra decodes the MonadExtra of a header, and checks that the extra data is the one encoding of what it says: the seal hash is
// made from the decoded fields, so a trailing item which decodes to nothing (an empty string, an empty list in a certificate) would give a
// second header hash for the same signature. Before the vote fields the decoder refused every item after the seal; now they are optional, and
// this check is what keeps the one encoding. It costs an encoding only when the extra has an item after the seal.
func ExtractMonadExtra(h *Header) (*MonadExtra, error) {
	if len(h.Extra) < BFTExtraVanity {
		return nil, ErrInvalidMonadExtra
	}
	payload := h.Extra[BFTExtraVanity:]
	extra := new(MonadExtra)
	if err := rlp.DecodeBytes(payload, extra); err != nil {
		return nil, err
	}
	content, _, err := rlp.SplitList(payload)
	if err != nil {
		return nil, err
	}
	items, err := rlp.CountValues(content)
	if err != nil {
		return nil, err
	}
	if items > monadExtraFixedItems {
		again, err := rlp.EncodeToBytes(extra)
		if err != nil {
			return nil, err
		}
		if !bytes.Equal(again, payload) {
			return nil, ErrInvalidMonadExtra
		}
	}
	return extra, nil
}

// monadExtraFixedItems are the items of the extra data which are not optional (the view of the block, the QC and the seal).
const monadExtraFixedItems = 3

// CanonicalMonadExtra is ExtractMonadExtra: every extraction is canonical.
func CanonicalMonadExtra(h *Header) (*MonadExtra, error) { return ExtractMonadExtra(h) }

// SetMonadExtra writes the vanity (kept, zero padded) and the MonadExtra into the extra data.
func SetMonadExtra(h *Header, extra *MonadExtra) error {
	payload, err := rlp.EncodeToBytes(extra)
	if err != nil {
		return err
	}
	vanity := make([]byte, BFTExtraVanity)
	copy(vanity, h.Extra)
	h.Extra = append(vanity, payload...)
	return nil
}

// MonadSealHash is the hash the leader signs: the hash of the header with an empty seal.
func MonadSealHash(h *Header) (common.Hash, error) {
	extra, err := ExtractMonadExtra(h)
	if err != nil {
		return common.Hash{}, err
	}
	extra.Seal = nil
	c := CopyHeader(h)
	if err := SetMonadExtra(c, extra); err != nil {
		return common.Hash{}, err
	}
	return rlpHash([]interface{}{"monad/seal/1", c}), nil
}

// MonadSigner recovers the leader which sealed the header.
func MonadSigner(h *Header) (common.Address, error) {
	extra, err := ExtractMonadExtra(h)
	if err != nil {
		return common.Address{}, err
	}
	hash, err := MonadSealHash(h)
	if err != nil {
		return common.Address{}, err
	}
	return JolteonRecover(hash, extra.Seal)
}

// MonadNEC is the proof that a quorum of validators did not vote for the high tip of a TC: signatures over MonadNEHash.
type MonadNEC struct {
	View          uint64
	HighTipQCView uint64
	Sigs          [][]byte
	// Agg and Signers are the form of a chain with BLS keys, as in MonadQC: every no-endorsement signs the same message.
	Agg     []byte `rlp:"optional"`
	Signers []byte `rlp:"optional"`
}

// HasBLS tells whether the certificate has a field of the BLS form.
func (n *MonadNEC) HasBLS() bool { return n.Agg != nil || n.Signers != nil }

// Verify checks the NEC: the QC view of the tip is below the view before the NEC's, and a quorum signed.
func (n *MonadNEC) Verify(set []common.Address, genesis common.Hash) error {
	return n.VerifyJoint(set, genesis, JolteonQuorum(len(set)), QuorumOf(set))
}

// VerifyJoint is Verify for a set which is the union of the lists of a window, as MonadQC.VerifyJoint.
func (n *MonadNEC) VerifyJoint(set []common.Address, genesis common.Hash, min int, holds Holder) error {
	if err := n.checkShape(); err != nil {
		return err
	}
	if n.HasBLS() {
		return fmt.Errorf("%w: a certificate of the BLS form on a chain without BLS keys", ErrInvalidMonadNEC)
	}
	if err := signersHold(set, MonadNEHash(genesis, n.View, n.HighTipQCView), n.Sigs, min, holds); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidMonadNEC, err)
	}
	return nil
}

// checkShape is what the NEC says, whatever its form: the QC view of the tip is below the view before the NEC's.
func (n *MonadNEC) checkShape() error {
	if n == nil || n.View < 2 || n.HighTipQCView >= n.View-1 {
		return ErrInvalidMonadNEC
	}
	return nil
}

// MonadTip is a proposal without its payload: the header of the block, the view of the proposal and the signature of its
// leader over the proposal id. A tip made with an NEC has no TC (the NEC says what the TC would); a tip made with a TC
// holds a TC with a high QC (never a high tip): tips do not nest.
type MonadTip struct {
	Header *Header
	View   uint64
	Sig    []byte
	TC     *MonadTC  `rlp:"nil"`
	NEC    *MonadNEC `rlp:"nil"`
}

// ProposalID is the id of the proposal of the tip.
func (t *MonadTip) ProposalID() common.Hash { return MonadProposalID(t.Header.Hash(), t.View) }

// MonadTimeoutGroup is the timeouts of the validators of Signers (a bitmap over the validators of the genesis) which signed the same
// (tip view, QC view), as one BLS aggregate.
type MonadTimeoutGroup struct {
	TipView uint64
	QCView  uint64
	Agg     []byte
	Signers []byte
}

// MonadTimeoutKind is what a certifier says of the timeouts of a TC, after it checked their signatures: the (tip view, QC view) which
// some validators signed, and how many of them (each validator once).
type MonadTimeoutKind struct {
	TipView uint64
	QCView  uint64
	Count   int
}

// MonadCerts checks the signatures of the certificates of a chain, in the form the chain has (the signatures, or the BLS aggregates of
// consensus/monadcert). It does not check what the certificates say: MonadChain does, for both forms.
type MonadCerts interface {
	// BLS tells whether the certificates are of the BLS form.
	BLS() bool
	// VerifyQC checks the signatures of a QC of a view above 0: a quorum of validators signed MonadVoteHash.
	VerifyQC(qc *MonadQC) error
	// VerifyNEC checks the signatures of an NEC: a quorum signed MonadNEHash.
	VerifyNEC(n *MonadNEC) error
	// VerifyTimeouts checks the signatures of the timeouts of a TC (a quorum of distinct validators, none twice, over all the entries or
	// groups) and returns what they signed.
	VerifyTimeouts(tc *MonadTC) ([]MonadTimeoutKind, error)
}

// ErrMonadBlockUnknown is returned for a certificate whose block is not known to the chain which checks it: it says nothing of the certificate,
// and the caller may ask for the block and try again.
var ErrMonadBlockUnknown = errors.New("the block of the certificate is not known")

// MonadWindows gives the chain which judges the certificates around a block, on a chain whose validators change (consensus/jvals): the
// lists of its window, the one in effect for the leaders, and the certifier of the window. What it gives has no Windows of its own.
type MonadWindows interface {
	// Of is the chain whose quorums certify the block with this hash: a QC for it, and the votes for it.
	Of(hash common.Hash) (MonadChain, bool)
	// After is the chain of a block which extends the block with this hash, and which carries a QC of the view qcView for it (its leader and
	// the quorums of a TC or an NEC which name it): the view matters, because a QC of the view of the block commits the parent of the block
	// and a QC of a later view (a block proposed again) does not, and a list which becomes effective with that commit is not the same.
	After(hash common.Hash, qcView uint64) (MonadChain, bool)
}

// MonadChain is what the certificates are checked against. Certs is the verifier of a chain with BLS keys; without it the
// certificates are lists of ECDSA signatures of the Validators.
//
// On a chain whose validators change it is the chain of one window: Validators is the list in effect (the leaders come from it), Lists the
// lists of the window (a certificate needs a quorum in each; nil: Validators is the only one), and Certs the certifier of the window.
// Windows, when it is set, is how the chain finds the window of the block a certificate is for: the checks which name a block ask it, and
// what it gives is checked as a flat chain. A chain without Windows judges everything by Validators and Lists, as it always has.
type MonadChain struct {
	Validators []common.Address
	Genesis    common.Hash
	Certs      MonadCerts
	Lists      [][]common.Address
	Windows    MonadWindows
	// Leaders, when set, is the leader of the view for a block which extends the block with this hash and carries a QC of the view qcView:
	// the leader reputation of the chain (consensus/monadbft), which reads the headers of the ancestors of the block and not the window
	// alone. false when the block, or a header of its window, is not known. Nil: the rotation.
	Leaders func(parent common.Hash, qcView, view uint64) (common.Address, bool)
}

// Union are the validators of all the lists of the window.
func (c MonadChain) Union() []common.Address {
	if len(c.Lists) <= 1 {
		return c.Validators
	}
	var out []common.Address
	for _, l := range c.Lists {
		for _, a := range l {
			if !inSet(out, a) {
				out = append(out, a)
			}
		}
	}
	return out
}

// ListsHolder is the Holder of a window: a quorum in every list.
func ListsHolder(lists [][]common.Address) Holder {
	return func(signed map[common.Address]bool) bool {
		for _, l := range lists {
			n := 0
			for _, a := range l {
				if signed[a] {
					n++
				}
			}
			if n < JolteonQuorum(len(l)) {
				return false
			}
		}
		return true
	}
}

// minQuorum is the fewest signers a certificate of the window has: the smallest quorum of its lists.
func minQuorum(lists [][]common.Address) int {
	min := JolteonQuorum(len(lists[0]))
	for _, l := range lists[1:] {
		if q := JolteonQuorum(len(l)); q < min {
			min = q
		}
	}
	return min
}

func (c MonadChain) certs() MonadCerts {
	if c.Certs != nil {
		return c.Certs
	}
	if len(c.Lists) > 1 {
		return ecdsaMonadCerts{c.Union(), c.Genesis, minQuorum(c.Lists), ListsHolder(c.Lists)}
	}
	return ecdsaMonadCerts{c.Validators, c.Genesis, JolteonQuorum(len(c.Validators)), QuorumOf(c.Validators)}
}

// of is the chain which judges a certificate for the block: this one, or the window of the block.
func (c MonadChain) of(hash common.Hash) (MonadChain, error) {
	if c.Windows == nil {
		return c, nil
	}
	w, ok := c.Windows.Of(hash)
	if !ok {
		return MonadChain{}, ErrMonadBlockUnknown
	}
	return w, nil
}

// After is the chain of a block which extends the block with this hash and carries a QC of this view for it.
func (c MonadChain) After(hash common.Hash, qcView uint64) (MonadChain, error) {
	if c.Windows == nil {
		return c, nil
	}
	w, ok := c.Windows.After(hash, qcView)
	if !ok {
		return MonadChain{}, ErrMonadBlockUnknown
	}
	return w, nil
}

// ecdsaMonadCerts is the form with signatures: validators are the union of the lists of the window, min the fewest signatures a certificate
// has (the smallest quorum) and holds tells whether the signers are enough.
type ecdsaMonadCerts struct {
	validators []common.Address
	genesis    common.Hash
	min        int
	holds      Holder
}

func (ecdsaMonadCerts) BLS() bool { return false }

func (e ecdsaMonadCerts) VerifyQC(qc *MonadQC) error {
	return qc.VerifyJoint(e.validators, e.min, e.holds)
}

func (e ecdsaMonadCerts) VerifyNEC(n *MonadNEC) error {
	return n.VerifyJoint(e.validators, e.genesis, e.min, e.holds)
}

func (e ecdsaMonadCerts) VerifyTimeouts(tc *MonadTC) ([]MonadTimeoutKind, error) {
	if len(tc.Groups) != 0 || tc.Groups != nil {
		return nil, fmt.Errorf("%w: groups of aggregates on a chain without BLS keys", ErrInvalidMonadTC)
	}
	n := len(e.validators)
	if len(tc.Entries) < e.min || len(tc.Entries) > n {
		return nil, fmt.Errorf("%w: %d timeouts for %d validators", ErrInvalidMonadTC, len(tc.Entries), n)
	}
	seen := make(map[common.Address]bool, len(tc.Entries))
	kinds := make([]MonadTimeoutKind, 0, len(tc.Entries))
	for _, en := range tc.Entries {
		a, err := JolteonRecover(MonadTimeoutHash(e.genesis, tc.View, en.TipView, en.QCView), en.Sig)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidMonadTC, err)
		}
		if !inSet(e.validators, a) || seen[a] {
			return nil, fmt.Errorf("%w: a timeout of %v, a stranger or twice", ErrInvalidMonadTC, a)
		}
		seen[a] = true
		kinds = append(kinds, MonadTimeoutKind{TipView: en.TipView, QCView: en.QCView, Count: 1})
	}
	if !e.holds(seen) {
		return nil, fmt.Errorf("%w: %d timeouts are not enough for %d validators", ErrInvalidMonadTC, len(tc.Entries), n)
	}
	return kinds, nil
}

// Leader is the leader of the view: the validator view mod N of the list in effect.
func (c MonadChain) Leader(view uint64) common.Address {
	return c.Validators[view%uint64(len(c.Validators))]
}

// LeaderAfter is the leader of the view for a block which extends the block with this hash and carries a QC of the view qcView for it.
func (c MonadChain) LeaderAfter(view uint64, hash common.Hash, qcView uint64) (common.Address, error) {
	if c.Leaders != nil {
		a, ok := c.Leaders(hash, qcView, view)
		if !ok {
			return common.Address{}, ErrMonadBlockUnknown
		}
		return a, nil
	}
	w, err := c.After(hash, qcView)
	if err != nil {
		return common.Address{}, err
	}
	return w.Leader(view), nil
}

// VerifyQC checks a QC, the genesis one included, by the window of its block.
func (c MonadChain) VerifyQC(qc *MonadQC) error {
	if qc == nil {
		return ErrInvalidMonadQC
	}
	if qc.View == 0 {
		if !qc.IsGenesis(c.Genesis) {
			return ErrInvalidMonadQC
		}
		return nil
	}
	w, err := c.of(qc.BlockHash)
	if err != nil {
		return err
	}
	return w.certs().VerifyQC(qc)
}

// QCSigners are the validators which signed a QC of a view above 0, in address order, after the QC is checked (VerifyQC) by the window of its
// block: the signers of a certificate of the BLS form are its bitmap, of the form with signatures the ones the signatures recover to.
func (c MonadChain) QCSigners(qc *MonadQC) ([]common.Address, error) {
	if qc == nil || qc.View == 0 {
		return nil, ErrInvalidMonadQC
	}
	if err := c.VerifyQC(qc); err != nil {
		return nil, err
	}
	w, err := c.of(qc.BlockHash)
	if err != nil {
		return nil, err
	}
	certs := w.certs()
	var out []common.Address
	if s, ok := certs.(interface {
		QCSigners(*MonadQC) ([]common.Address, error)
	}); ok {
		if out, err = s.QCSigners(qc); err != nil {
			return nil, err
		}
	} else {
		hash := MonadVoteHash(qc.View, qc.BlockHash)
		for _, sig := range qc.Sigs {
			a, err := JolteonRecover(hash, sig)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", ErrInvalidMonadQC, err)
			}
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool { return bytes.Compare(out[i][:], out[j][:]) < 0 })
	return out, nil
}

// VerifyNEC checks an NEC: what it says, and its signatures in the form of the chain. On a chain with windows this chain is the one of the
// NEC (VerifyNECAfter finds it).
func (c MonadChain) VerifyNEC(n *MonadNEC) error {
	if err := n.checkShape(); err != nil {
		return err
	}
	return c.certs().VerifyNEC(n)
}

// VerifyNECAfter checks an NEC which lets a block extend the block with this hash: it is judged by the window of the children of that
// block, whose QC is of the view the NEC names (the view of the QC of the high tip).
func (c MonadChain) VerifyNECAfter(n *MonadNEC, parent common.Hash) error {
	if err := n.checkShape(); err != nil {
		return err
	}
	w, err := c.After(parent, n.HighTipQCView)
	if err != nil {
		return err
	}
	return w.certs().VerifyNEC(n)
}

// VerifyHeaderQC checks the QC of a header against the header: it is for the parent, and the genesis QC is for the block
// on the genesis.
func (c MonadChain) VerifyHeaderQC(h *Header) error {
	extra, err := ExtractMonadExtra(h)
	if err != nil || extra.QC == nil {
		return ErrInvalidMonadExtra
	}
	if extra.QC.BlockHash != h.ParentHash {
		return fmt.Errorf("%w: the QC is not the parent's", ErrInvalidMonadQC)
	}
	return c.VerifyQC(extra.QC)
}

// VerifyFreshTip is ValidFreshTip of the paper: the tip is of a proposal which made its block.
func (c MonadChain) VerifyFreshTip(t *MonadTip) error {
	if t == nil || t.Header == nil || t.Header.Number == nil {
		return ErrInvalidMonadTip
	}
	extra, err := ExtractMonadExtra(t.Header)
	if err != nil || extra.QC == nil {
		return ErrInvalidMonadTip
	}
	if t.Header.MixDigest != MonadDigest {
		return fmt.Errorf("%w: mix digest", ErrInvalidMonadTip)
	}
	if err := c.VerifyHeaderQC(t.Header); err != nil {
		// both errors stay in the chain: a block which is not known is not a block which is bad (a checker of evidence must tell them apart)
		return fmt.Errorf("%w: %w", ErrInvalidMonadTip, err)
	}
	// the leader of the view is the one of the list after the parent of the block, in the view of the QC the block carries
	leader, err := c.LeaderAfter(t.View, t.Header.ParentHash, extra.QC.View)
	if err != nil {
		return err
	}
	if signer, err := JolteonRecover(t.ProposalID(), t.Sig); err != nil || signer != leader {
		return fmt.Errorf("%w: the proposal is not signed by the leader of its view", ErrInvalidMonadTip)
	}
	if extra.BlockView != t.View || t.View <= extra.QC.View {
		return fmt.Errorf("%w: view %d, block view %d, QC view %d", ErrInvalidMonadTip, t.View, extra.BlockView, extra.QC.View)
	}
	if t.View == extra.QC.View+1 {
		if t.TC != nil || t.NEC != nil {
			return fmt.Errorf("%w: a tip of the happy path with a TC or an NEC", ErrInvalidMonadTip)
		}
		return nil
	}
	if t.NEC != nil {
		if t.TC != nil {
			return fmt.Errorf("%w: a tip with an NEC has no TC (tips do not nest)", ErrInvalidMonadTip)
		}
		if err := c.VerifyNECAfter(t.NEC, t.Header.ParentHash); err != nil {
			return err
		}
		if t.View != t.NEC.View || extra.QC.View != t.NEC.HighTipQCView {
			return fmt.Errorf("%w: the NEC is not for the tip", ErrInvalidMonadTip)
		}
		return nil
	}
	if t.TC == nil || t.TC.HighTip != nil || t.TC.HighQC == nil || t.View != t.TC.View+1 {
		return fmt.Errorf("%w: a tip after a failed view needs a TC with a high QC, or an NEC", ErrInvalidMonadTip)
	}
	if err := t.TC.Verify(c); err != nil {
		return err
	}
	if extra.QC.View != t.TC.HighQC.View || extra.QC.BlockHash != t.TC.HighQC.BlockHash {
		return fmt.Errorf("%w: the QC of the block is not the one of the TC", ErrInvalidMonadTip)
	}
	return nil
}

// MonadTimeout is the part of a TC which one validator signed: the view of its tip (0 for none) and of its QC.
type MonadTimeout struct {
	TipView uint64
	QCView  uint64
	Sig     []byte
}

// MonadTC is the proof that a quorum timed out in the view: their signed (tip view, QC view), and the highest tip or the
// highest QC of them (one of the two).
type MonadTC struct {
	View    uint64
	Entries []MonadTimeout
	HighTip *MonadTip `rlp:"nil"`
	HighQC  *MonadQC  `rlp:"nil"`
	// Groups are the timeouts of a chain with BLS keys: the validators which signed the same (tip view, QC view) signed the same
	// message, so each group is one aggregate and a bitmap. The groups are in the order of their (tip view, QC view), which are all
	// different. Entries is empty then, and Groups is nil in the form with signatures.
	Groups []MonadTimeoutGroup `rlp:"optional"`
}

// HasBLS tells whether the certificate has a field of the BLS form.
func (tc *MonadTC) HasBLS() bool { return tc.Groups != nil }

// Verify is ValidTC of the paper.
func (tc *MonadTC) Verify(c MonadChain) error {
	if tc == nil || tc.View == 0 {
		return ErrInvalidMonadTC
	}
	if (tc.HighTip == nil) == (tc.HighQC == nil) {
		return fmt.Errorf("%w: a high tip or a high QC, one of them", ErrInvalidMonadTC)
	}
	// the timeouts are judged by the window of the block the proposal after the TC extends: the one of the high QC, or the parent of the
	// block of the high tip (a proposal again of the tip has that parent, and so has the block made with an NEC)
	w := c
	if c.Windows != nil {
		var err error
		if tc.HighQC != nil {
			w, err = c.After(tc.HighQC.BlockHash, tc.HighQC.View)
		} else {
			if tc.HighTip.Header == nil || tc.HighTip.Header.Number == nil {
				return ErrInvalidMonadTip
			}
			te, eerr := ExtractMonadExtra(tc.HighTip.Header)
			if eerr != nil || te.QC == nil {
				return ErrInvalidMonadTip
			}
			w, err = c.After(tc.HighTip.Header.ParentHash, te.QC.View)
		}
		if err != nil {
			return err
		}
	}
	certs := w.certs()
	if certs.BLS() != tc.HasBLS() || (certs.BLS() && len(tc.Entries) != 0) {
		return fmt.Errorf("%w: a certificate of the other form than the chain has", ErrInvalidMonadTC)
	}
	kinds, err := certs.VerifyTimeouts(tc)
	if err != nil {
		return err
	}
	var maxTip, maxQC uint64
	for _, e := range kinds {
		if e.TipView > maxTip {
			maxTip = e.TipView
		}
		if e.QCView > maxQC {
			maxQC = e.QCView
		}
		if e.TipView > 0 && e.QCView >= e.TipView {
			return fmt.Errorf("%w: the QC view %d is not below the tip view %d", ErrInvalidMonadTC, e.QCView, e.TipView)
		}
		if e.TipView > tc.View || e.QCView >= tc.View {
			return fmt.Errorf("%w: views above the view of the TC", ErrInvalidMonadTC)
		}
	}
	if tc.HighQC != nil {
		if err := c.VerifyQC(tc.HighQC); err != nil {
			return err
		}
		if tc.HighQC.View >= tc.View || maxTip > tc.HighQC.View || tc.HighQC.View != maxQC {
			return fmt.Errorf("%w: the high QC is not the highest of the timeouts", ErrInvalidMonadTC)
		}
		return nil
	}
	if err := c.VerifyFreshTip(tc.HighTip); err != nil {
		return err
	}
	hv := tc.HighTip.View
	hq := tc.HighTip.Header
	extra, _ := ExtractMonadExtra(hq)
	if hv > tc.View || hv != maxTip || hv <= maxQC {
		return fmt.Errorf("%w: the high tip is not the highest of the timeouts", ErrInvalidMonadTC)
	}
	for _, e := range kinds {
		if e.TipView == hv && e.QCView > extra.QC.View {
			return fmt.Errorf("%w: a tip of the same view with a higher QC", ErrInvalidMonadTC)
		}
	}
	return nil
}
