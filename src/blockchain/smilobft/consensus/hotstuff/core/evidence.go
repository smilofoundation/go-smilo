package core

import (
	"errors"
	"math/big"
	"slices"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// Accountability. With BLS certificates everything a validator signs names the chain, the height, the view and the phase,
// so two signatures of one of these over two blocks prove that it is faulty: nobody can make them for it. The core keeps
// what it saw of the height and hands such a pair to the backend as Evidence. It is detection and proof, nothing is done
// about the validator: the others can vote it out.
//
// What a node sees is what reaches it: two proposals of one leader for a view (they are passed on), two votes of one
// validator at the leader, two certificates of one phase of a view (whoever signed both is guilty).

// The kinds of evidence.
const (
	EvidenceProposal    = "proposal"    // a leader proposed two blocks in one view
	EvidenceVote        = "vote"        // a validator voted for two blocks in one phase of a view
	EvidenceCertificate = "certificate" // two certificates of one phase of a view: who is in both voted twice
)

// Evidence is two signatures which an honest validator does not make. It can be checked by anyone with the keys of the
// validators of the height (Check).
type Evidence struct {
	Kind       string           `json:"kind"`
	Number     uint64           `json:"number"`
	View       uint64           `json:"view"`
	Phase      uint64           `json:"phase"` // 0 for a proposal
	Validators []common.Address `json:"validators"`
	Digests    [2]common.Hash   `json:"digests"`    // the blocks
	Signatures [2]hexutil.Bytes `json:"signatures"` // over each block: of the validator, or the aggregates
	Signers    [2]hexutil.Bytes `json:"signers"`    // the bitmaps of certificates
	Headers    [2]hexutil.Bytes `json:"headers"`    // the headers of the blocks in the phase COMMIT, which signs their seal hashes
}

var errNotEvidence = errors.New("not evidence")

// signed is the data which the signature i is over.
func (e *Evidence) signed(i int) ([]byte, error) {
	view := &istanbul.View{Sequence: new(big.Int).SetUint64(e.Number), Round: new(big.Int).SetUint64(e.View)}
	if e.Phase != phaseCommit {
		return voteData(e.Phase, view, e.Digests[i]), nil
	}
	header := new(types.Header)
	if err := rlp.DecodeBytes(e.Headers[i], header); err != nil {
		return nil, err
	}
	if header.Hash() != e.Digests[i] || header.Number == nil || header.Number.Uint64() != e.Number {
		return nil, errNotEvidence
	}
	return sealData(types.NewBlockWithHeader(header), view.Round)
}

// Check is nil when the evidence proves what it says, with the keys of the validators of its height.
func (e *Evidence) Check(committee *blscert.Committee) error {
	if committee == nil || e.Digests[0] == e.Digests[1] || len(e.Validators) == 0 || e.Phase > phaseCommit ||
		(e.Phase == 0) != (e.Kind == EvidenceProposal) || e.View > uint64(^uint32(0)) {
		return errNotEvidence
	}
	var guilty [2][]common.Address
	for i := range e.Digests {
		data, err := e.signed(i)
		if err != nil {
			return err
		}
		if e.Kind == EvidenceCertificate {
			signers, err := blscert.VerifyAggregate(committee.Keys, committee.Message(data), e.Signatures[i], e.Signers[i], quorumSize(len(committee.Keys)))
			if err != nil {
				return err
			}
			for _, s := range signers {
				guilty[i] = append(guilty[i], committee.Order[s])
			}
			continue
		}
		key := committee.Key(e.Validators[0])
		if key == nil || len(e.Validators) != 1 {
			return errNotEvidence
		}
		if err := blscert.Verify(key, committee.Message(data), e.Signatures[i]); err != nil {
			return err
		}
	}
	if e.Kind == EvidenceCertificate && !slices.Equal(e.Validators, inBoth(guilty[0], guilty[1])) {
		return errNotEvidence
	}
	return nil
}

func inBoth(a, b []common.Address) []common.Address {
	var out []common.Address
	for _, x := range a {
		if slices.Contains(b, x) {
			out = append(out, x)
		}
	}
	return out
}

type signedBlock struct {
	digest    common.Hash
	signature []byte
}

type slot struct {
	view, phase uint64
	validator   common.Address
}

// seen is what the core saw of the height. Only what a validator signed for the view it is in gets in.
type seen struct {
	blocks    map[common.Hash]istanbul.Proposal // the blocks of signed proposals
	proposals map[uint64]signedBlock            // the first of each view
	strays    map[slot]signedBlock              // the first vote for another block than the proposed one
	certs     map[slot]*qc                      // the first certificate of each view and phase
}

func newSeen() seen {
	return seen{blocks: map[common.Hash]istanbul.Proposal{}, proposals: map[uint64]signedBlock{}, strays: map[slot]signedBlock{}, certs: map[slot]*qc{}}
}

// blockOf is the block of the digest which the core has at this height: the one of the view, or one of a signed proposal.
// Nil when it has none.
func (c *core) blockOf(digest common.Hash) istanbul.Proposal {
	if p := c.current.Proposal(); p != nil && p.Hash() == digest {
		return p
	}
	return c.seen.blocks[digest]
}

// header is the encoded header of a block the core saw at this height, nil if it saw none.
func (c *core) header(digest common.Hash) hexutil.Bytes {
	block, ok := c.blockOf(digest).(interface{ Header() *types.Header })
	if !ok {
		return nil
	}
	encoded, err := rlp.EncodeToBytes(block.Header())
	if err != nil {
		return nil
	}
	return encoded
}

// report completes the evidence and gives it to the backend.
func (c *core) report(e *Evidence) {
	e.Number = c.current.Sequence().Uint64()
	if e.Phase == phaseCommit {
		e.Headers = [2]hexutil.Bytes{c.header(e.Digests[0]), c.header(e.Digests[1])}
	}
	if err := e.Check(c.cert); err != nil {
		c.logger.Error("Signed two things, but the proof does not check", "kind", e.Kind, "validators", e.Validators, "err", err)
		return
	}
	c.backend.Evidence(e)
}

// sawProposal checks the signature of the leader over its proposal of the current view and compares it with the first.
func (c *core) sawProposal(view uint64, block istanbul.Proposal, leader common.Address, signature []byte) error {
	digest := block.Hash()
	first, ok := c.seen.proposals[view]
	if ok && first.digest == digest && slices.Equal(first.signature, signature) {
		return nil // passed on copies of what was checked
	}
	if err := c.checkSignature(proposeData(c.currentView(), digest), leader, signature); err != nil {
		return errInvalidVoteSignature
	}
	c.seen.blocks[digest] = block
	if !ok {
		c.seen.proposals[view] = signedBlock{digest: digest, signature: common.CopyBytes(signature)}
		return nil
	}
	if first.digest != digest {
		c.report(&Evidence{Kind: EvidenceProposal, View: view, Validators: []common.Address{leader},
			Digests: [2]common.Hash{first.digest, digest}, Signatures: [2]hexutil.Bytes{first.signature, common.CopyBytes(signature)}})
	}
	return nil
}

// sawStray keeps a vote for another block than the proposed one, when it is signed: with a vote of the same validator for
// the proposed one it is evidence. In the phase COMMIT it can only be checked when the core saw that block.
func (c *core) sawStray(phase uint64, digest common.Hash, validator common.Address, signature []byte) {
	view := c.currentView()
	var data []byte
	if phase != phaseCommit {
		data = voteData(phase, view, digest)
	} else {
		block := c.blockOf(digest)
		if block == nil {
			return
		}
		var err error
		if data, err = sealData(block, view.Round); err != nil {
			return
		}
	}
	at := slot{view: view.Round.Uint64(), phase: phase, validator: validator}
	if _, ok := c.seen.strays[at]; ok || c.checkSignature(data, validator, signature) != nil {
		return
	}
	c.seen.strays[at] = signedBlock{digest: digest, signature: common.CopyBytes(signature)}
	c.compareVotes(phase, validator)
}

// compareVotes reports a validator which voted for the proposed block and for another one.
func (c *core) compareVotes(phase uint64, validator common.Address) {
	view := c.current.Round().Uint64()
	stray, ok := c.seen.strays[slot{view: view, phase: phase, validator: validator}]
	vote := c.votes[phase][validator]
	if !ok || vote == nil {
		return
	}
	c.report(&Evidence{Kind: EvidenceVote, View: view, Phase: phase, Validators: []common.Address{validator},
		Digests: [2]common.Hash{c.current.Proposal().Hash(), stray.digest}, Signatures: [2]hexutil.Bytes{common.CopyBytes(vote), stray.signature}})
}

// sawCertificate compares a verified certificate of this height with the first of its view and phase.
func (c *core) sawCertificate(q *qc) {
	if c.cert == nil || q.View.Sequence.Cmp(c.current.Sequence()) != 0 {
		return
	}
	at := slot{view: q.View.Round.Uint64(), phase: q.Phase}
	first, ok := c.seen.certs[at]
	if !ok {
		c.seen.certs[at] = q
		return
	}
	if first.Digest == q.Digest {
		return
	}
	var signers [2][]common.Address
	certs := [2]*qc{first, q}
	for i, x := range certs {
		indexes, err := blscert.Signers(len(c.cert.Order), x.Signers)
		if err != nil {
			return
		}
		for _, s := range indexes {
			signers[i] = append(signers[i], c.cert.Order[s])
		}
	}
	c.report(&Evidence{Kind: EvidenceCertificate, View: at.view, Phase: at.phase, Validators: inBoth(signers[0], signers[1]),
		Digests:    [2]common.Hash{first.Digest, q.Digest},
		Signatures: [2]hexutil.Bytes{common.CopyBytes(first.Sigs[0]), common.CopyBytes(q.Sigs[0])},
		Signers:    [2]hexutil.Bytes{common.CopyBytes(first.Signers), common.CopyBytes(q.Signers)}})
}
