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
//   - badproposal (the engines whose codec has a Fault: fasthotstuff): the leader of a round sealed a block whose proof does not
//     hold, a QC or a TC (AggQC) which does not verify or a round which does not follow from them. The paper of Fast-HotStuff
//     says such a proposal "can be used as proof to blacklist the primary"; nothing is blacklisted here, the proof is kept.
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
	// KindBadProposal is one header: Hashes[1] is empty and so are Headers[1], Sigs and QCs.
	KindBadProposal = "badproposal"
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

// Codec is what Check needs to know of the engine: how its header names the round and the signer of a proposal, how its QC is
// encoded, and, for the engines which have the kind badproposal, whether the proof of a header holds. The zero value is the codec of
// Jolteon (and chainedhotstuff, which has its header).
type Codec struct {
	// Sealed is Sealed of the engine: the round, the signer and the seal hash of a header, an error for what is not canonical.
	Sealed func(h *types.Header) (round uint64, signer common.Address, seal common.Hash, err error)
	// DecodeQC decodes an encoded QC of the engine as the type of jcert.
	DecodeQC func(b []byte) (*types.JolteonQC, error)
	// Fault tells whether the proof of the header (sealed by its leader) is bad: true is a proof which does not hold, false with a nil
	// error is a header which holds, and an error means that the checker cannot say (a window it does not have). Nil: the engine has
	// no bad-proposal kind.
	Fault func(h *types.Header, r Resolver) (bool, error)
}

func (c *Codec) sealed(h *types.Header) (uint64, common.Address, common.Hash, error) {
	if c == nil || c.Sealed == nil {
		return Sealed(h)
	}
	return c.Sealed(h)
}

func (c *Codec) decodeQC(b []byte) (*types.JolteonQC, error) {
	if c == nil || c.DecodeQC == nil {
		qc := new(types.JolteonQC)
		if err := rlp.DecodeBytes(b, qc); err != nil {
			return nil, err
		}
		return qc, nil
	}
	return c.DecodeQC(b)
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
	// Codec is the engine; nil is Jolteon.
	Codec *Codec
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
	if e.Round == 0 || len(e.Validators) == 0 {
		return ErrNotEvidence
	}
	if e.Kind == KindBadProposal {
		return e.checkBadProposal(r)
	}
	if e.Hashes[0] == e.Hashes[1] {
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
		round, signer, seal, err := r.Codec.sealed(h)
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

// checkBadProposal: one header, sealed by the leader of its round among the validators after its parent, whose proof does not hold.
func (e *Evidence) checkBadProposal(r Resolver) error {
	if r.Codec == nil || r.Codec.Fault == nil || r.After == nil || len(e.Validators) != 1 || e.Hashes[1] != (common.Hash{}) ||
		len(e.Headers[1]) != 0 || len(e.Sigs[0]) != 0 || len(e.Sigs[1]) != 0 || len(e.QCs[0]) != 0 || len(e.QCs[1]) != 0 {
		return ErrNotEvidence
	}
	h := new(types.Header)
	if err := rlp.DecodeBytes(e.Headers[0], h); err != nil || h.Hash() != e.Hashes[0] {
		return ErrNotEvidence
	}
	round, signer, _, err := r.Codec.sealed(h)
	if err != nil || round != e.Round || signer != e.Validators[0] || signer != h.Coinbase {
		return ErrNotEvidence
	}
	w, ok := r.After(h.ParentHash)
	if !ok || w.Leader == nil || w.Leader(round) != signer {
		return ErrNotEvidence
	}
	if bad, err := r.Codec.Fault(h, r); err != nil || !bad {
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
		qc, err := r.Codec.decodeQC(e.QCs[i])
		if err != nil || qc.Round != e.Round || qc.Hash != e.Hashes[i] {
			return ErrNotEvidence
		}
		w, ok := r.Of(qc.Hash)
		if !ok || w.Certs == nil {
			return ErrNotEvidence
		}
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
