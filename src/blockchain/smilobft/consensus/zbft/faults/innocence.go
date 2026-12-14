package faults

import (
	"errors"
	"fmt"

	"go-smilo/src/blockchain/smilobft/consensus/tendermint/bft"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/rules"
	"go-smilo/src/blockchain/smilobft/core/types"
)

var (
	// ErrNoInnocence is returned when the store cannot justify the message of an accusation: there is no proof of innocence to give.
	ErrNoInnocence = errors.New("no proof of innocence found")
	// ErrBadAccusation is returned for a value which is not an accusation of a rule that can be answered (PO, PVN, PVO, C1) or is malformed.
	ErrBadAccusation = errors.New("invalid accusation")

	errNoEvidenceForPO  = fmt.Errorf("%w for rule PO", ErrNoInnocence)
	errNoEvidenceForPVN = fmt.Errorf("%w for rule PVN", ErrNoInnocence)
	errNoEvidenceForPVO = fmt.Errorf("%w for rule PVO", ErrNoInnocence)
	errNoEvidenceForC1  = fmt.Errorf("%w for rule C1", ErrNoInnocence)
)

// InnocenceProof builds the proof of innocence which answers an accusation (rules PO, PVN, PVO and C1) from the messages of the store. The
// committee is the one of the height of the accusation. It returns an error which wraps ErrNoInnocence when the store cannot justify the
// message (for instance because it has no quorum of prevotes), and ErrBadAccusation for a malformed accusation.
func InnocenceProof(src Store, acc *rules.Proof, committee *types.Committee) (*rules.Proof, error) {
	if src == nil || acc == nil || acc.Message == nil || committee == nil || committee.Len() == 0 ||
		acc.Type != rules.Accusation || acc.OffenderIndex < 0 || acc.OffenderIndex >= committee.Len() {
		return nil, ErrBadAccusation
	}
	// the protocol contains below provable accusations.
	switch acc.Rule {
	case rules.PO:
		return innocenceProofPO(src, acc, committee)
	case rules.PVN:
		return innocenceProofPVN(src, acc, committee)
	case rules.PVO:
		return innocenceProofPVO(src, acc, committee)
	case rules.C1:
		return innocenceProofC1(src, acc, committee)
	default:
		return nil, ErrBadAccusation
	}
}

// innocenceProofC1 is the proof of innocence of a precommit: a quorum of prevotes for the same value in the round of the precommit.
func innocenceProofC1(src Store, c *rules.Proof, committee *types.Committee) (*rules.Proof, error) {
	precommit, ok := c.Message.(*message.Precommit)
	if !ok {
		return nil, ErrBadAccusation
	}
	height := precommit.H()
	quorum := bft.Quorum(committee.TotalVotingPower())

	// check if we have quorum voting power for V
	if src.PrevotesPowerFor(height, precommit.R(), precommit.Value()).Cmp(quorum) < 0 {
		// we don't have quorum, cannot defend the accusation!
		return nil, errNoEvidenceForC1
	}

	prevotesForV := src.GetPrevotesByRoundAndValue(height, precommit.R(), precommit.Value())
	// although we checked over quorum prevotes for V at the round of precommit, the garbage collection of the store could
	// delete the prevotes meanwhile (the accusation handler runs in a different routine).
	if len(prevotesForV) == 0 {
		return nil, errNoEvidenceForC1
	}

	return &rules.Proof{
		Type:          rules.Innocence,
		Rule:          c.Rule,
		Message:       precommit,
		Evidences:     []message.Msg{aggregateSamePrevotes(prevotesForV)},
		OffenderIndex: c.OffenderIndex,
	}, nil
}

// innocenceProofPO is the proof of innocence of a proposal for an old value: a quorum of prevotes for the value at its valid round.
func innocenceProofPO(src Store, c *rules.Proof, committee *types.Committee) (*rules.Proof, error) {
	liteProposal, ok := c.Message.(*message.LightProposal)
	if !ok {
		return nil, ErrBadAccusation
	}
	height := liteProposal.H()
	validRound := liteProposal.ValidRound()
	quorum := bft.Quorum(committee.TotalVotingPower())

	// check if we have quorum voting power for V at validRound
	if src.PrevotesPowerFor(height, validRound, liteProposal.Value()).Cmp(quorum) < 0 {
		return nil, errNoEvidenceForPO
	}

	prevotes := src.GetPrevotesByRoundAndValue(height, validRound, liteProposal.Value())
	if len(prevotes) == 0 {
		return nil, errNoEvidenceForPO
	}

	return &rules.Proof{
		Type:          rules.Innocence,
		Rule:          c.Rule,
		Message:       liteProposal,
		Evidences:     []message.Msg{aggregateSamePrevotes(prevotes)},
		OffenderIndex: c.OffenderIndex,
	}, nil
}

// innocenceProofPVN is the proof of innocence of a prevote (accused as PVN or PVO): the proposal the voter saw, a new one of its value in
// the round, or an old one with a quorum of prevotes at its valid round (the accuser may not have had the proposal the voter saw, or may
// have signed another one: the chain does not know the proposer of a round).
func innocenceProofPVN(src Store, c *rules.Proof, committee *types.Committee) (*rules.Proof, error) {
	prevote, ok := c.Message.(*message.Prevote)
	if !ok {
		return nil, ErrBadAccusation
	}
	proposals := src.GetProposalsByRound(prevote.H(), prevote.R(), func(m *message.Propose) bool {
		return m.Value() == prevote.Value() && m.ValidRound() == -1
	})
	if len(proposals) > 0 {
		return &rules.Proof{
			Type:          rules.Innocence,
			Rule:          c.Rule,
			Message:       prevote,
			Evidences:     []message.Msg{message.NewLightProposal(proposals[0])},
			OffenderIndex: c.OffenderIndex,
		}, nil
	}
	if p, err := innocenceByOldProposal(src, c, committee); err == nil {
		return p, nil
	}
	return nil, errNoEvidenceForPVN
}

// innocenceProofPVO answers an accusation of a prevote for an old value: the old proposal and a quorum of prevotes at its valid round, or
// the new proposal which the voter saw (see innocenceProofPVN).
func innocenceProofPVO(src Store, c *rules.Proof, committee *types.Committee) (*rules.Proof, error) {
	p, err := innocenceByOldProposal(src, c, committee)
	if err == nil {
		return p, nil
	}
	if errors.Is(err, ErrBadAccusation) {
		return nil, err
	}
	if p, err := innocenceProofPVN(src, c, committee); err == nil {
		return p, nil
	}
	return nil, errNoEvidenceForPVO
}

// innocenceByOldProposal is the proof of innocence of a prevote for an old value: the old proposal and a quorum of prevotes for its value at
// its valid round. The old proposal is the evidence of the accusation when it has one, and else one of the store (the answer of a node does
// not have the accusation, it has the statement of its own vote).
func innocenceByOldProposal(src Store, c *rules.Proof, committee *types.Committee) (*rules.Proof, error) {
	prevote, ok := c.Message.(*message.Prevote)
	if !ok {
		return nil, ErrBadAccusation
	}
	var olds []*message.LightProposal
	if len(c.Evidences) > 0 {
		if len(c.Evidences) != 1 {
			return nil, ErrBadAccusation
		}
		old, ok := c.Evidences[0].(*message.LightProposal)
		if !ok {
			return nil, ErrBadAccusation
		}
		olds = append(olds, old)
	} else {
		for _, m := range src.GetProposalsByRound(prevote.H(), prevote.R(), func(m *message.Propose) bool {
			return m.Value() == prevote.Value() && m.ValidRound() != -1
		}) {
			olds = append(olds, message.NewLightProposal(m))
		}
	}
	quorum := bft.Quorum(committee.TotalVotingPower())
	for _, oldProposal := range olds {
		height := oldProposal.H()
		validRound := oldProposal.ValidRound()
		// check if we have quorum voting power for V at validRound
		if src.PrevotesPowerFor(height, validRound, oldProposal.Value()).Cmp(quorum) < 0 {
			continue
		}
		prevotes := src.GetPrevotesByRoundAndValue(height, validRound, oldProposal.Value())
		if len(prevotes) == 0 {
			continue
		}
		return &rules.Proof{
			Type:          rules.Innocence,
			Rule:          c.Rule,
			Message:       c.Message,
			Evidences:     []message.Msg{oldProposal, aggregateSamePrevotes(prevotes)},
			OffenderIndex: c.OffenderIndex,
		}, nil
	}
	return nil, errNoEvidenceForPVO
}
