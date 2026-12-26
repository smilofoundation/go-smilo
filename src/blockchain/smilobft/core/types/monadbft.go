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
	if qc == nil || qc.View == 0 || qc.HasBLS() {
		return ErrInvalidMonadQC
	}
	if err := signers(set, MonadVoteHash(qc.View, qc.BlockHash), qc.Sigs); err != nil {
		return fmt.Errorf("%w: %v", ErrInvalidMonadQC, err)
	}
	return nil
}

// MonadExtra is what the extra data of a MonadBFT header holds behind its vanity.
type MonadExtra struct {
	BlockView uint64
	QC        *MonadQC `rlp:"nil"`
	Seal      []byte
}

// ExtractMonadExtra decodes the MonadExtra of a header.
func ExtractMonadExtra(h *Header) (*MonadExtra, error) {
	if len(h.Extra) < BFTExtraVanity {
		return nil, ErrInvalidMonadExtra
	}
	extra := new(MonadExtra)
	if err := rlp.DecodeBytes(h.Extra[BFTExtraVanity:], extra); err != nil {
		return nil, err
	}
	return extra, nil
}

// CanonicalMonadExtra decodes the extra data of the header and checks that it is the one encoding of what it says: the seal hash is made
// from the decoded fields, so a trailing item which decodes to nothing (an empty string, an empty list in a certificate) would give a second
// header hash for the same signature.
func CanonicalMonadExtra(h *Header) (*MonadExtra, error) {
	extra, err := ExtractMonadExtra(h)
	if err != nil {
		return nil, err
	}
	again, err := rlp.EncodeToBytes(extra)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(again, h.Extra[BFTExtraVanity:]) {
		return nil, ErrInvalidMonadExtra
	}
	return extra, nil
}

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
	if err := n.checkShape(); err != nil {
		return err
	}
	if n.HasBLS() {
		return fmt.Errorf("%w: a certificate of the BLS form on a chain without BLS keys", ErrInvalidMonadNEC)
	}
	if err := signers(set, MonadNEHash(genesis, n.View, n.HighTipQCView), n.Sigs); err != nil {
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

// MonadChain is what the certificates are checked against. Certs is the verifier of a chain with BLS keys; without it the
// certificates are lists of ECDSA signatures of the Validators.
type MonadChain struct {
	Validators []common.Address
	Genesis    common.Hash
	Certs      MonadCerts
}

func (c MonadChain) certs() MonadCerts {
	if c.Certs != nil {
		return c.Certs
	}
	return ecdsaMonadCerts{c.Validators, c.Genesis}
}

// ecdsaMonadCerts is the form with signatures.
type ecdsaMonadCerts struct {
	validators []common.Address
	genesis    common.Hash
}

func (ecdsaMonadCerts) BLS() bool { return false }

func (e ecdsaMonadCerts) VerifyQC(qc *MonadQC) error { return qc.Verify(e.validators) }

func (e ecdsaMonadCerts) VerifyNEC(n *MonadNEC) error { return n.Verify(e.validators, e.genesis) }

func (e ecdsaMonadCerts) VerifyTimeouts(tc *MonadTC) ([]MonadTimeoutKind, error) {
	if len(tc.Groups) != 0 || tc.Groups != nil {
		return nil, fmt.Errorf("%w: groups of aggregates on a chain without BLS keys", ErrInvalidMonadTC)
	}
	n := len(e.validators)
	if len(tc.Entries) < JolteonQuorum(n) || len(tc.Entries) > n {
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
	return kinds, nil
}

// Leader is the leader of the view: the validator view mod N.
func (c MonadChain) Leader(view uint64) common.Address {
	return c.Validators[view%uint64(len(c.Validators))]
}

// VerifyQC checks a QC, the genesis one included.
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
	return c.certs().VerifyQC(qc)
}

// VerifyNEC checks an NEC: what it says, and its signatures in the form of the chain.
func (c MonadChain) VerifyNEC(n *MonadNEC) error {
	if err := n.checkShape(); err != nil {
		return err
	}
	return c.certs().VerifyNEC(n)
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
		return fmt.Errorf("%w: %v", ErrInvalidMonadTip, err)
	}
	leader := c.Leader(t.View)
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
		if err := c.VerifyNEC(t.NEC); err != nil {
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
	certs := c.certs()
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
