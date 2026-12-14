package rules

import (
	"errors"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/bft"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/constants"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/core/types"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
)

// The verifiers of the rules of the accountability (Misbehaviour, Accusation, Innocence) of the paper "The latest gossip on BFT consensus",
// as pure functions of a Proof and the committee of the height of the message. They come from consensus/tendermint/accountability
// (contracts.go): there they run as precompiled contracts which read the committee from the Autonity contract; here nothing depends on the
// EVM or on a contract, so that the staking of ZBFT (which is imported by the EVM) can call them without an import cycle.

var (
	errBadHeight           = errors.New("height invalid")
	errTooRecentAccusation = errors.New("accusation is too recent")
	errTooOldAccusation    = errors.New("accusation is too old")
	errProofOffender       = errors.New("accountability proof contains invalid offender")
	errProofMsgCode        = errors.New("accountability proof contains invalid msg code")
	errMaxEvidences        = errors.New("above max evidence threshold")
	errInvalidOffenderIdx  = errors.New("invalid offender index")
	errNotCommitteeMsg     = errors.New("msg from none committee member")
)

// executes checks that can be done before even verifying signatures
func preVerifyAccusation(m message.Msg, currentHeight uint64, heightRange uint64, delta uint64, gracePeriod uint64) error {
	return preVerifyHeights(m.H(), currentHeight, heightRange, delta, gracePeriod)
}

func preVerifyHeights(accusationHeight, currentHeight, heightRange, delta, gracePeriod uint64) error {
	// has to be at least DeltaBlocks old
	if currentHeight <= delta || currentHeight-delta <= 1 || accusationHeight >= currentHeight-delta {
		return errTooRecentAccusation
	}
	// cannot be too old. Otherwise this could be exploited by a malicious peer to raise an undefendable accusation.
	// additionally we allocate accountabilityHeightRange/4 more blocks as buffer time to avoid race conditions
	// between msgStore garbage collection and innocence proof generation
	// (written so that it does not underflow: the range must be larger than its quarter and the grace period)
	room := heightRange - heightRange/4
	if gracePeriod >= room || (currentHeight-accusationHeight) > room-gracePeriod {
		return errTooOldAccusation
	}
	return nil
}

// validate the submitted accusation by the contract call.
func verifyAccusation(p *Proof, committee *types.Committee) bool {
	// we have only 4 types of rule on accusation.
	// an improvement of this function would be to return an error instead of a bool
	switch p.Rule {
	case PO:
		if p.Message.Code() != message.LightProposalCode {
			return false
		}
		lightProposal, ok := p.Message.(*message.LightProposal)
		if !ok {
			return false
		}
		if lightProposal.ValidRound() == -1 || committee.Members[p.OffenderIndex].Address != lightProposal.Signer() {
			return false
		}

	case PVN:
		if p.Message.Code() != message.PrevoteCode || p.Message.Value() == cmn.NilValue {
			return false
		}
		prevote, ok := p.Message.(*message.Prevote)
		if !ok {
			return false
		}
		if !prevote.Signers().Contains(p.OffenderIndex) {
			return false
		}

	case PVO:
		// theoretically we do not need the non-nil check, since we will check later that prevote.value == proposal.value
		// however added for simplicity of understanding
		if p.Message.Code() != message.PrevoteCode || p.Message.Value() == cmn.NilValue {
			return false
		}
		prevote, ok := p.Message.(*message.Prevote)
		if !ok {
			return false
		}
		if !prevote.Signers().Contains(p.OffenderIndex) {
			return false
		}

	case C1:
		if p.Message.Code() != message.PrecommitCode || p.Message.Value() == cmn.NilValue {
			return false
		}

		precommit, ok := p.Message.(*message.Precommit)
		if !ok {
			return false
		}
		if !precommit.Signers().Contains(p.OffenderIndex) {
			return false
		}

	default:
		return false
	}

	// in case of PVO accusation, we need to check corresponding old proposal of this preVote.
	if p.Rule == PVO {
		if len(p.Evidences) != 1 {
			return false
		}

		oldProposal, ok := p.Evidences[0].(*message.LightProposal)
		if !ok {
			return false
		}

		if oldProposal.Code() != message.LightProposalCode ||
			oldProposal.R() != p.Message.R() ||
			oldProposal.Value() != p.Message.Value() ||
			oldProposal.ValidRound() == -1 {
			return false
		}
	} else if len(p.Evidences) > 0 {
		// do not allow useless evidences
		return false
	}

	return true
}

type misbehaviourVerifier struct{}

// validateFault validates a misbehaviour proof, it does not check the signatures (VerifyProofSignatures does). Only the rules of the paper
// are accepted: InvalidProposer (it uses the proposer of the Autonity committee, a lottery chain lets any winner propose), InvalidProposal
// and Equivocation (operation 0x05 has it, with its own verdict) are refused.
func (c misbehaviourVerifier) validateFault(p *Proof, committee *types.Committee) bool {
	switch p.Rule {
	case PN:
		return c.validMisbehaviourOfPN(p, committee)
	case PO:
		return c.validMisbehaviourOfPO(p, committee)
	case PVN:
		return c.validMisbehaviourOfPVN(p)
	case PVO:
		return c.validMisbehaviourOfPVO(p, committee)
	case PVO12:
		return c.validMisbehaviourOfPVO12(p)
	case C:
		return c.validMisbehaviourOfC(p, committee)
	default:
		return false
	}
}

// check if the Proof of challenge of PN is valid,
// node propose a new value when there is a Proof that it precommit at a different value at previous round.
func (c misbehaviourVerifier) validMisbehaviourOfPN(p *Proof, committee *types.Committee) bool {
	if len(p.Evidences) != 1 {
		return false
	}
	// should be a new proposal
	proposal, ok := p.Message.(*message.LightProposal)
	if !ok {
		return false
	}
	if proposal.ValidRound() != -1 {
		return false
	}
	preCommit, ok := p.Evidences[0].(*message.Precommit)
	if !ok {
		return false
	}

	if !preCommit.Signers().Contains(p.OffenderIndex) {
		return false
	}

	if committee.Members[p.OffenderIndex].Address == proposal.Signer() &&
		preCommit.R() < proposal.R() && preCommit.Value() != cmn.NilValue {
		return true
	}
	return false
}

// check if the Proof of challenge of PO is valid
func (c misbehaviourVerifier) validMisbehaviourOfPO(p *Proof, committee *types.Committee) bool {
	// should be an old proposal
	proposal, ok := p.Message.(*message.LightProposal)
	if !ok {
		return false
	}
	if proposal.ValidRound() == -1 {
		return false
	}

	if len(p.Evidences) == 0 {
		return false
	}

	switch vote := p.Evidences[0].(type) {
	case *message.Precommit:
		if vote.R() == proposal.ValidRound() &&
			vote.Signers().Contains(p.OffenderIndex) && committee.Members[p.OffenderIndex].Address == proposal.Signer() &&
			vote.Value() != cmn.NilValue && vote.Value() != proposal.Value() {
			return true
		}
		if vote.R() > proposal.ValidRound() &&
			vote.R() < proposal.R() &&
			vote.Signers().Contains(p.OffenderIndex) && committee.Members[p.OffenderIndex].Address == proposal.Signer() &&
			vote.Value() != cmn.NilValue {
			return true
		}
	case *message.Prevote:
		// check if there are quorum prevotes for other value than the proposed value at valid round.
		for _, m := range p.Evidences {
			pv, ok := m.(*message.Prevote)
			if !ok {
				return false
			}
			if pv.R() != proposal.ValidRound() || pv.Value() == proposal.Value() {
				return false
			}
		}

		if hasDifferentVoteOfValues(p.Evidences) || hasDuplicatedVotes(p.Evidences) {
			return false
		}

		// check if preVotes for a not V reaches to quorum.
		quorum := bft.Quorum(committee.TotalVotingPower())
		return message.OverQuorumVotes(p.Evidences, quorum) != nil

	}
	return false
}

// check if the Proof of challenge of PVN is valid.
func (c misbehaviourVerifier) validMisbehaviourOfPVN(p *Proof) bool {
	// if there is no evidence or there is expected number of msg evidence field, return false to prevent DoS attack.
	if len(p.Evidences) == 0 || len(p.Evidences) > 2 {
		return false
	}

	prevote, ok := p.Message.(*message.Prevote)
	if !ok {
		return false
	}

	present := prevote.Signers().Contains(p.OffenderIndex)
	if !present || prevote.Code() != message.PrevoteCode || prevote.Value() == cmn.NilValue {
		return false
	}

	// check if the corresponding new proposal of preVote for new value is presented.
	correspondingProposal, ok := p.Evidences[0].(*message.LightProposal)
	if !ok {
		return false
	}

	if correspondingProposal.Code() != message.LightProposalCode ||
		correspondingProposal.H() != prevote.H() ||
		correspondingProposal.R() != prevote.R() ||
		correspondingProposal.Value() != prevote.Value() ||
		correspondingProposal.ValidRound() != -1 {
		return false
	}

	// validate preCommits from round R' to R, make sure there is no gap, and the value preCommitted at R'
	// is different from the value preVoted, and the other ones are preCommits of nil.
	preCommits := p.Evidences[1:]

	// Single precommit as the evidence field, process it.
	if len(preCommits) == 1 {
		pc := preCommits[0]
		preC, ok := pc.(*message.Precommit)
		if !ok {
			return false
		}
		if pc.Code() != message.PrecommitCode || !preC.Signers().Contains(p.OffenderIndex) || pc.R() >= prevote.R() {
			return false
		}
		return pc.R()+1 == prevote.R() && pc.Value() != cmn.NilValue && pc.Value() != prevote.Value()
	}

	// Otherwise, we have to process aggregated precommits from the aggregated precommits.
	if p.DistinctPrecommits.Len() > 0 {
		preCommits := p.DistinctPrecommits.MsgSigners
		lastIndex := len(preCommits) - 1
		for i, pc := range preCommits {
			// as height and msg code was checked at validate phase, thus we just check round and values at below.
			if !pc.Contains(p.OffenderIndex) || pc.Round >= prevote.R() {
				return false
			}

			// preCommit at R'
			if i == 0 {
				if pc.Value == cmn.NilValue || pc.Value == prevote.Value() {
					return false
				}
			} else {
				// preCommits at between R' and R-1, they should be nil.
				if pc.Value != cmn.NilValue {
					return false
				}
			}

			// check if there is round gaps between R' and R-1.
			if i < lastIndex && preCommits[i+1].Round-pc.Round > 1 {
				return false
			}

			// check round gap for preCommit at R-1 and R.
			if i == lastIndex {
				return pc.Round+1 == prevote.R()
			}
		}
	}

	return false
}

// check if the proof of challenge of PVO is valid.
func (c misbehaviourVerifier) validMisbehaviourOfPVO(p *Proof, committee *types.Committee) bool {
	if len(p.Evidences) < 2 {
		return false
	}
	prevote, ok := p.Message.(*message.Prevote)
	if !ok {
		return false
	}

	present := prevote.Signers().Contains(p.OffenderIndex)
	if !present || prevote.Code() != message.PrevoteCode || prevote.Value() == cmn.NilValue {
		return false
	}
	// check if the corresponding proposal of preVote is presented.
	correspondingProposal, ok := p.Evidences[0].(*message.LightProposal)
	if !ok {
		return false
	}

	if correspondingProposal.Code() != message.LightProposalCode ||
		correspondingProposal.H() != prevote.H() ||
		correspondingProposal.R() != prevote.R() ||
		correspondingProposal.Value() != prevote.Value() ||
		correspondingProposal.ValidRound() == -1 {
		return false
	}

	validRound := correspondingProposal.ValidRound()
	votedVatVR := p.Evidences[1].Value()

	// check preVotes at evidence.
	for _, pv := range p.Evidences[1:] {
		if _, ok := pv.(*message.Prevote); !ok {
			return false
		}

		if pv.Code() != message.PrevoteCode || pv.R() != validRound || pv.Value() == cmn.NilValue ||
			pv.Value() == correspondingProposal.Value() || pv.Value() != votedVatVR {
			return false
		}
	}

	if hasDifferentVoteOfValues(p.Evidences[1:]) || hasDuplicatedVotes(p.Evidences[1:]) {
		return false
	}

	// check if quorum prevote for a different value than V at valid round.
	quorum := bft.Quorum(committee.TotalVotingPower())
	return message.OverQuorumVotes(p.Evidences[1:], quorum) != nil
}

// check if the Proof of challenge of PVO12 is valid.
func (c misbehaviourVerifier) validMisbehaviourOfPVO12(p *Proof) bool {
	// if there is no evidence or there is unexpected number of msg evidence field, return false to prevent DoS attack.
	if len(p.Evidences) == 0 || len(p.Evidences) > 2 {
		return false
	}

	prevote, ok := p.Message.(*message.Prevote)
	if !ok {
		return false
	}

	present := prevote.Signers().Contains(p.OffenderIndex)
	if !present || prevote.Code() != message.PrevoteCode || prevote.Value() == cmn.NilValue {
		return false
	}

	// check if the corresponding proposal of preVote.
	correspondingProposal, ok := p.Evidences[0].(*message.LightProposal)
	if !ok {
		return false
	}

	if correspondingProposal.Code() != message.LightProposalCode ||
		correspondingProposal.H() != prevote.H() ||
		correspondingProposal.R() != prevote.R() ||
		correspondingProposal.Value() != prevote.Value() ||
		correspondingProposal.ValidRound() == -1 {
		return false
	}

	currentRound := correspondingProposal.R()
	validRound := correspondingProposal.ValidRound()

	precommits := p.Evidences[1:]
	// Single precommit as the evidence field, process it.
	if len(precommits) == 1 {
		preC, ok := precommits[0].(*message.Precommit)
		if !ok {
			return false
		}
		// check if the msg is in range (validRound, currentRound), and with correct signer, height and code.
		if preC.R() <= validRound || preC.R() >= currentRound || preC.Code() != message.PrecommitCode ||
			!preC.Signers().Contains(p.OffenderIndex) || preC.H() != prevote.H() ||
			int(currentRound-validRound)-1 != len(precommits) {
			return false
		}
		return preC.Value() != prevote.Value() && preC.Value() != cmn.NilValue
	}

	// we have distinct aggregated precomits
	if p.DistinctPrecommits.Len() > 0 {

		allPreCommits := p.DistinctPrecommits.MsgSigners
		// check if there are interface{} msg out of range (validRound, currentRound), and with correct address, height and code.
		// check if all precommits between range (validRound, currentRound) are presented.
		// There might have multiple precommits per round due to overlapped aggregation.
		presentedRounds := make(map[int64]struct{})
		for _, pc := range allPreCommits {
			// as the height and code was check at msg validation phase, thus we just check round and signers at below.
			if pc.Round <= validRound || pc.Round >= currentRound || !pc.Contains(p.OffenderIndex) {
				return false
			}
			presentedRounds[pc.Round] = struct{}{}
		}

		if len(presentedRounds) != int(currentRound-validRound)-1 {
			return false
		}

		// If the last precommit for notV is after the last one for V, raise misbehaviour
		// If all precommits are nil, do not raise misbehaviour. It is a valid correct scenario.
		lastRoundForV := int64(-1)
		lastRoundForNotV := int64(-1)
		for _, pc := range allPreCommits {
			if pc.Value == prevote.Value() && pc.Round > lastRoundForV {
				lastRoundForV = pc.Round
			}

			if pc.Value != prevote.Value() && pc.Value != cmn.NilValue && pc.Round > lastRoundForNotV {
				lastRoundForNotV = pc.Round
			}
		}

		return lastRoundForNotV > lastRoundForV
	}
	return false
}

// check if the Proof of challenge of C is valid.
func (c misbehaviourVerifier) validMisbehaviourOfC(p *Proof, committee *types.Committee) bool {
	if len(p.Evidences) == 0 {
		return false
	}
	preCommit, ok := p.Message.(*message.Precommit)
	if !ok {
		return false
	}
	present := preCommit.Signers().Contains(p.OffenderIndex)
	if !present || preCommit.Code() != message.PrecommitCode || preCommit.Value() == cmn.NilValue {
		return false
	}

	// check preVotes for not the same V compares to preCommit.
	for _, m := range p.Evidences {
		if _, ok := m.(*message.Prevote); !ok {
			return false
		}
		if m.Code() != message.PrevoteCode || m.Value() == preCommit.Value() || m.R() != preCommit.R() {
			return false
		}
	}

	// check no redundant vote msg in evidence in case of hacking.
	if hasDifferentVoteOfValues(p.Evidences) || hasDuplicatedVotes(p.Evidences) {
		return false
	}

	// check if preVotes for not V reaches to quorum.
	quorum := bft.Quorum(committee.TotalVotingPower())
	return message.OverQuorumVotes(p.Evidences, quorum) != nil
}

func verifyInnocenceProof(p *Proof, committee *types.Committee) bool {
	// rule engine only have 4 kind of provable accusation for the time being.
	switch p.Rule {
	case PO:
		return validInnocenceProofOfPO(p, committee)
	case PVN:
		// a prevote is justified by a new proposal of its value, or by an old one with a quorum of prevotes at its valid round: the
		// accuser may have lacked the proposal which the voter saw, whichever kind it was (Autonity's contract accepts the first only)
		return validInnocenceProofOfPVN(p) || validInnocenceProofOfPVO(p, committee)
	case PVO:
		// the same two answers as for a PVN: the accuser's proposal is signed by any member (the chain does not know the proposer of a
		// round: the lottery lets several propose), so the voter may have voted on a new proposal of the round, which is then its answer
		return validInnocenceProofOfPVO(p, committee) || validInnocenceProofOfPVN(p)
	case C1:
		return validInnocenceProofOfC1(p, committee)
	default:
		return false
	}
}

// check if the Proof of innocent of PO is valid.
func validInnocenceProofOfPO(p *Proof, committee *types.Committee) bool {
	// check if there is quorum number of prevote at the same value on the same valid round
	proposal, ok := p.Message.(*message.LightProposal)
	if !ok {
		return false
	}

	if proposal.Code() != message.LightProposalCode || proposal.ValidRound() == -1 {
		return false
	}

	// check the votes match for the corresponding proposal, and there is no vote for other value in the proof.
	for _, m := range p.Evidences {
		if _, ok := m.(*message.Prevote); !ok {
			return false
		}

		if !(m.Code() == message.PrevoteCode &&
			m.Value() == proposal.Value() &&
			m.R() == proposal.ValidRound()) {
			return false
		}
	}

	// check no redundant vote msg in evidence in case of hacking.
	if hasDuplicatedVotes(p.Evidences) {
		return false
	}

	// check quorum prevotes for V at validRound.
	quorum := bft.Quorum(committee.TotalVotingPower())
	return message.OverQuorumVotes(p.Evidences, quorum) != nil
}

// check if the Proof of innocent of PVN is valid.
func validInnocenceProofOfPVN(p *Proof) bool {
	preVote, ok := p.Message.(*message.Prevote)
	if !ok {
		return false
	}
	if !(preVote.Code() == message.PrevoteCode && preVote.Value() != cmn.NilValue) {
		return false
	}

	if len(p.Evidences) != 1 {
		return false
	}

	proposal, ok := p.Evidences[0].(*message.LightProposal)
	if !ok {
		return false
	}
	return proposal.Code() == message.LightProposalCode &&
		proposal.H() == preVote.H() &&
		proposal.R() == preVote.R() &&
		proposal.ValidRound() == -1 &&
		proposal.Value() == preVote.Value()
}

// check if the Proof of innocent of PVO is valid.
func validInnocenceProofOfPVO(p *Proof, committee *types.Committee) bool {
	// check if there is quorum number of prevote at the same value on the same valid round
	preVote, ok := p.Message.(*message.Prevote)
	if !ok {
		return false
	}
	if !(preVote.Code() == message.PrevoteCode && preVote.Value() != cmn.NilValue) {
		return false
	}

	if len(p.Evidences) <= 1 {
		return false
	}

	proposal, ok := p.Evidences[0].(*message.LightProposal)
	if !ok {
		return false
	}

	if proposal.Code() != message.LightProposalCode ||
		proposal.Value() != preVote.Value() ||
		proposal.R() != preVote.R() ||
		proposal.ValidRound() == -1 {
		return false
	}

	vr := proposal.ValidRound()
	// check prevotes for V at the valid round, no vote for other value.
	for _, m := range p.Evidences[1:] {
		if !(m.Code() == message.PrevoteCode && m.Value() == proposal.Value() && m.R() == vr) {
			return false
		}
	}

	// check no redundant vote msg in evidence in case of hacking.
	if hasDuplicatedVotes(p.Evidences[1:]) {
		return false
	}

	// check quorum prevotes at valid round.
	quorum := bft.Quorum(committee.TotalVotingPower())
	return message.OverQuorumVotes(p.Evidences[1:], quorum) != nil
}

// check if the Proof of innocent of C1 is valid.
func validInnocenceProofOfC1(p *Proof, committee *types.Committee) bool {
	preCommit, ok := p.Message.(*message.Precommit)
	if !ok {
		return false
	}
	if preCommit.Value() == cmn.NilValue {
		return false
	}
	// check quorum prevotes for V at the same round, there is no vote for other value.
	for _, m := range p.Evidences {
		if _, ok := m.(*message.Prevote); !ok {
			return false
		}
		if !(m.Code() == message.PrevoteCode && m.Value() == preCommit.Value() &&
			m.R() == preCommit.R()) {
			return false
		}
	}
	// check no redundant vote msg in evidence in case of hacking.
	if hasDuplicatedVotes(p.Evidences) {
		return false
	}
	quorum := bft.Quorum(committee.TotalVotingPower())
	return message.OverQuorumVotes(p.Evidences, quorum) != nil
}

// check if there is duplicated vote messages in the set.
func hasDuplicatedVotes(votes []message.Msg) bool {
	hashMap := make(map[common.Hash]struct{})
	for _, vote := range votes {
		_, ok := hashMap[vote.Hash()]
		if !ok {
			hashMap[vote.Hash()] = struct{}{}
		} else {
			return true
		}
	}
	return false
}

// check if there are votes for different values in the set
func hasDifferentVoteOfValues(votes []message.Msg) bool {
	if len(votes) <= 1 {
		return false
	}
	value := votes[0].Value()
	for _, vote := range votes[1:] {
		if value != vote.Value() {
			return true
		}
	}
	return false
}

// decodeRawProof decodes an RLP-encoded Proof object.
func decodeRawProof(b []byte) (*Proof, error) {
	p := new(Proof)
	if err := rlp.DecodeBytes(b, p); err != nil {
		return p, err
	}
	if p.Message == nil {
		return p, errors.New("invalid proof")
	}
	return p, nil
}

// verifyProofSignatures checks if the consensus message is from valid member of the committee.
func verifyProofSignatures(committee *types.Committee, p *Proof) error {
	// before signature verification, check if the offender index is valid
	if p.OffenderIndex >= committee.Len() || p.OffenderIndex < 0 {
		return errInvalidOffenderIdx
	}

	// assign power and bls signer key
	if err := p.Message.PreValidate(committee, true); err != nil {
		return err
	}

	// verify signature
	if err := p.Message.Validate(); err != nil {
		return errNotCommitteeMsg
	}

	// check if the number of evidence msgs are exceeded the max to prevent the abuse of the proof msg.
	if len(p.Evidences) > maxEvidenceMessages(committee.Len()) {
		return errMaxEvidences
	}

	h := p.Message.H()
	for _, msg := range p.Evidences {
		if msg.H() != h {
			return errBadHeight
		}

		if err := msg.PreValidate(committee, false); err != nil {
			return err
		}

		if err := msg.Validate(); err != nil {
			return err
		}
	}

	// pre-validate and validate the highly aggregated precommits.
	if p.DistinctPrecommits.Len() > 0 {
		if err := p.DistinctPrecommits.PreValidate(committee, h); err != nil {
			return err
		}
		if err := p.DistinctPrecommits.Validate(); err != nil {
			return err
		}
	}

	// check offender idx match with the p.Message.Signer() or Signers().Has(offenderIdx)
	switch m := p.Message.(type) {
	case *message.LightProposal:
		if committee.Members[p.OffenderIndex].Address != m.Signer() {
			return errProofOffender
		}

	case *message.Prevote, *message.Precommit:
		vote1 := p.Message.(message.Vote)
		if !vote1.Signers().Contains(p.OffenderIndex) {
			return errProofOffender
		}
	default:
		return errProofMsgCode
	}
	return nil
}

func maxEvidenceMessages(committeeSize int) int {
	if committeeSize > constants.MaxRound {
		return committeeSize + 1
	}
	return constants.MaxRound + 1
}
