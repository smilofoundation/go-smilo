// Package jevid is the evidence against faulty validators of the chained engines which have the header of Jolteon (jolteon and
// chainedhotstuff): two signatures which an honest validator does not make, and what it takes to check them without having seen
// them. It is detection and proof, nothing is done about the validator: the others can vote it out (docs/validator-voting.md).
//
// The kinds:
//   - proposal: the leader of a round sealed two blocks of that round. The seal covers the block without its seal, so two seals
//     of one validator on two different seal hashes, with the round of the block the same, are the fault. (Two headers with the same
//     seal hash and another header hash are one block in two encodings: not a fault.)
//   - vote: a validator signed a vote for two blocks in one round.
//   - certificate: two QCs of one round for two blocks: every validator in both signed two votes.
//
// A timeout is not evidence: a validator sends its timeout again, with its highest QC grown, and the order of two signatures
// cannot be proven.
package jevid

import (
	"bytes"
	"errors"
	"fmt"
	"sort"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/jcert"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// The kinds of evidence.
const (
	KindProposal    = "proposal"
	KindVote        = "vote"
	KindCertificate = "certificate"
)

// ErrNotEvidence is returned by Check for what does not prove what it says.
var ErrNotEvidence = errors.New("jevid: not evidence")

// Evidence is two signatures which an honest validator does not make.
type Evidence struct {
	Kind       string           `json:"kind"`
	Round      uint64           `json:"round"`
	Validators []common.Address `json:"validators"` // who signed twice (certificate: all of them, ascending)
	Hashes     [2]common.Hash   `json:"hashes"`     // the two blocks
	Headers    [2]hexutil.Bytes `json:"headers"`    // proposal: the encoded headers
	Sigs       [2]hexutil.Bytes `json:"sigs"`       // vote: the two signatures
	QCs        [2]hexutil.Bytes `json:"qcs"`        // certificate: the two QCs, encoded
}

// Window is what Check needs of the validators of a block.
type Window struct {
	Certs  *jcert.Certifier
	Has    func(common.Address) bool
	Leader func(round uint64) common.Address
}

// Resolver finds the windows by the hash of a block: Of is the one which certifies the block (its votes, its QC), After the one
// of its children (their leader). ok is false when the node has not the block.
type Resolver struct {
	Of    func(hash common.Hash) (Window, bool)
	After func(hash common.Hash) (Window, bool)
}

// Sealed is a header of a proposal which can be used as one half of evidence: its extra has the canonical encoding, and its seal
// is the one of its coinbase. It returns the round, the signer and the seal hash.
func Sealed(h *types.Header) (round uint64, signer common.Address, seal common.Hash, err error) {
	if h == nil || h.Number == nil || h.Number.Sign() == 0 {
		return 0, common.Address{}, common.Hash{}, ErrNotEvidence
	}
	extra, err := types.CanonicalJolteonExtra(h)
	if err != nil {
		return 0, common.Address{}, common.Hash{}, err
	}
	if signer, err = types.JolteonSigner(h); err != nil || signer != h.Coinbase {
		return 0, common.Address{}, common.Hash{}, ErrNotEvidence
	}
	if seal, err = types.JolteonSealHash(h); err != nil {
		return 0, common.Address{}, common.Hash{}, err
	}
	return extra.Round, signer, seal, nil
}

// Check is nil when the evidence proves what it says, with the windows of the blocks.
func (e *Evidence) Check(r Resolver) error {
	if e.Hashes[0] == e.Hashes[1] || e.Round == 0 || len(e.Validators) == 0 {
		return ErrNotEvidence
	}
	switch e.Kind {
	case KindProposal:
		return e.checkProposal(r)
	case KindVote:
		return e.checkVote(r)
	case KindCertificate:
		return e.checkCertificate(r)
	}
	return ErrNotEvidence
}

func (e *Evidence) checkProposal(r Resolver) error {
	if len(e.Validators) != 1 || r.After == nil {
		return ErrNotEvidence
	}
	var seals [2]common.Hash
	for i := range e.Headers {
		h := new(types.Header)
		if err := rlp.DecodeBytes(e.Headers[i], h); err != nil || h.Hash() != e.Hashes[i] {
			return ErrNotEvidence
		}
		round, signer, seal, err := Sealed(h)
		if err != nil || round != e.Round || signer != e.Validators[0] {
			return ErrNotEvidence
		}
		// the proposer is the leader of the round among the validators after its parent
		w, ok := r.After(h.ParentHash)
		if !ok || w.Leader == nil || w.Leader(round) != signer {
			return ErrNotEvidence
		}
		seals[i] = seal
	}
	if seals[0] == seals[1] {
		return ErrNotEvidence
	}
	return nil
}

func (e *Evidence) checkVote(r Resolver) error {
	if len(e.Validators) != 1 || r.Of == nil {
		return ErrNotEvidence
	}
	for i := range e.Sigs {
		w, ok := r.Of(e.Hashes[i])
		if !ok || w.Certs == nil || w.Has == nil {
			return ErrNotEvidence
		}
		var claimed common.Address
		if w.Certs.BLS() {
			claimed = e.Validators[0]
		}
		signer, err := w.Certs.VoteSigner(e.Round, e.Hashes[i], e.Sigs[i], claimed)
		if err != nil || signer != e.Validators[0] || !w.Has(signer) {
			return ErrNotEvidence
		}
	}
	return nil
}

func (e *Evidence) checkCertificate(r Resolver) error {
	if r.Of == nil {
		return ErrNotEvidence
	}
	var signers [2][]common.Address
	for i := range e.QCs {
		qc := new(types.JolteonQC)
		if err := rlp.DecodeBytes(e.QCs[i], qc); err != nil || qc.Round != e.Round || qc.Hash != e.Hashes[i] {
			return ErrNotEvidence
		}
		w, ok := r.Of(qc.Hash)
		if !ok || w.Certs == nil {
			return ErrNotEvidence
		}
		var err error
		if signers[i], err = w.Certs.QCSigners(qc); err != nil {
			return fmt.Errorf("%w: %v", ErrNotEvidence, err)
		}
	}
	both := Both(signers[0], signers[1])
	if len(both) == 0 || len(both) != len(e.Validators) {
		return ErrNotEvidence
	}
	for i := range both {
		if both[i] != e.Validators[i] {
			return ErrNotEvidence
		}
	}
	return nil
}

// Both are the addresses in both lists, ascending.
func Both(a, b []common.Address) []common.Address {
	var out []common.Address
	for _, x := range a {
		for _, y := range b {
			if x == y {
				out = append(out, x)
				break
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return bytes.Compare(out[i][:], out[j][:]) < 0 })
	// a list which names a validator twice names it once
	n := 0
	for i := range out {
		if i == 0 || out[i] != out[i-1] {
			out[n] = out[i]
			n++
		}
	}
	return out[:n]
}
