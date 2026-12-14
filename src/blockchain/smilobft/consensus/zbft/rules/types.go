package rules

import (
	"errors"
	"fmt"
	"io"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"

	"github.com/ethereum/go-ethereum/rlp"
)

// Rule is the rule of the paper which a proof says was broken.
type Rule uint8

const (
	PN Rule = iota
	PO
	PVN
	PVO
	PVO12
	C
	C1
)

func (r Rule) String() string {
	switch r {
	case PN:
		return "PN"
	case PO:
		return "PO"
	case PVN:
		return "PVN"
	case PVO:
		return "PVO"
	case PVO12:
		return "PVO12"
	case C:
		return "C"
	case C1:
		return "C1"
	}
	return fmt.Sprintf("rule(%d)", uint8(r))
}

// EventType is what a proof is: a misbehaviour (the proof of the fault), an accusation (a claim that is a fault unless it is answered) or an
// innocence (the answer to an accusation).
type EventType uint8

const (
	Misbehaviour EventType = iota
	Accusation
	Innocence
)

var (
	errUnexpectedCode = errors.New("unexpected message code")
	errTypeMissing    = errors.New("message code is missing")
	errFullProposal   = errors.New("only light proposals are supported")
)

type typedMessage struct {
	message.Msg
}

func (t *typedMessage) EncodeRLP(w io.Writer) error {
	if t.Msg.Code() == message.ProposalCode {
		return errFullProposal
	}
	return rlp.Encode(w, []interface{}{t.Code(), t.Msg})
}

func (t *typedMessage) DecodeRLP(stream *rlp.Stream) error {
	if _, err := stream.List(); err != nil {
		return err
	}
	b, err := stream.Bytes()
	if err != nil {
		return err
	}
	if len(b) == 0 {
		return errTypeMissing
	}
	var p message.Msg
	switch b[0] {
	case message.PrevoteCode:
		p = &message.Prevote{}
	case message.PrecommitCode:
		p = &message.Precommit{}
	case message.LightProposalCode:
		p = &message.LightProposal{}
	default:
		return errUnexpectedCode
	}
	if err := stream.Decode(p); err != nil {
		return fmt.Errorf("could not decode proof's typed message %w", err)
	}
	t.Msg = p
	return stream.ListEnd()
}

// Proof is the data of an accountability event.
type Proof struct {
	Type               EventType                 // Misbehaviour, Accusation or Innocence.
	Rule               Rule                      // the rule of the paper.
	Message            message.Msg               // the consensus message which is accountable.
	Evidences          []message.Msg             // the proofs of the event.
	DistinctPrecommits HighlyAggregatedPrecommit // highly aggregated precommits.
	OffenderIndex      int                       // the index of the offender in the committee of the height of the message.
}

type encodedProof struct {
	Type               EventType
	Rule               Rule
	OffenderIndex      uint
	Message            typedMessage
	Evidences          []typedMessage
	DistinctPrecommits HighlyAggregatedPrecommit
}

func (p *Proof) EncodeRLP(w io.Writer) error {
	encoded := encodedProof{
		Type:               p.Type,
		Rule:               p.Rule,
		OffenderIndex:      uint(p.OffenderIndex),
		DistinctPrecommits: p.DistinctPrecommits,
	}
	encoded.Message = typedMessage{p.Message}
	for _, m := range p.Evidences {
		encoded.Evidences = append(encoded.Evidences, typedMessage{m})
	}
	return rlp.Encode(w, &encoded)
}

func (p *Proof) DecodeRLP(stream *rlp.Stream) error {
	encoded := encodedProof{}
	if err := stream.Decode(&encoded); err != nil {
		return fmt.Errorf("could not decode encoded proof %w", err)
	}
	p.Type = encoded.Type
	p.Rule = encoded.Rule
	p.OffenderIndex = int(encoded.OffenderIndex)
	p.Message = encoded.Message.Msg
	p.DistinctPrecommits = encoded.DistinctPrecommits

	p.Evidences = make([]message.Msg, len(encoded.Evidences))
	for i := range encoded.Evidences {
		p.Evidences[i] = encoded.Evidences[i].Msg
	}
	return nil
}
