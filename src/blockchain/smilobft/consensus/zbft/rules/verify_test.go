package rules

import (
	"bytes"
	"errors"
	"math/rand"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/core/types"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
)

// The rules of the original contracts, which the verifiers of this package refuse (they are verified by other means): used by the tests only.
const (
	ruleInvalidProposal Rule = C1 + 1 + iota
	ruleInvalidProposer
	ruleEquivocation
)

var (
	height = uint64(100)

	futureHeight        = height + 10
	defRound            = int64(0)
	defValidRound       = int64(-1)
	newRound            = int64(4)
	validRound          = int64(2)
	noneNilValue        = common.Hash{0x1}
	defNewProposal      = newValidatedProposalMessage(height, defRound, defValidRound, signer, committee, nil, proposerIdx)
	defLightNewProposal = defNewProposal.ToLight()
	defOldProposal      = newValidatedProposalMessage(height, newRound, validRound, signer, committee, nil, proposerIdx)
	defLightOldProposal = defOldProposal.ToLight()
	oldProposal2        = newValidatedProposalMessage(height, newRound-1, validRound, signer, committee, nil, proposerIdx)
	oldLightProposal2   = oldProposal2.ToLight()

	prevoteForOldProposal1 = newValidatedPrevote(newRound, height, defOldProposal.Value(), signer, self, cSize)
	prevoteForOldProposal2 = newValidatedPrevote(newRound, height, defOldProposal.Value(), makeSigner(keys[1]), &committee.Members[1], cSize)
	aggPrevoteForOld       = message.AggregatePrevotesSingle([]message.Vote{prevoteForOldProposal1, prevoteForOldProposal2})

	nilPrevote1     = newValidatedPrevote(defRound, height, cmn.NilValue, signer, self, cSize)
	nilPrevote2     = newValidatedPrevote(defRound, height, cmn.NilValue, makeSigner(keys[1]), &committee.Members[1], cSize)
	aggNilPrevote   = message.AggregatePrevotesSingle([]message.Vote{nilPrevote1, nilPrevote2})
	nilPrecommit1   = newValidatedPrecommit(defRound, height, cmn.NilValue, signer, self, cSize)
	nilPrecommit2   = newValidatedPrecommit(defRound, height, cmn.NilValue, makeSigner(keys[1]), &committee.Members[1], cSize)
	aggNilPrecommit = message.AggregatePrecommitsSingle([]message.Vote{nilPrecommit1, nilPrecommit2})

	prevote1     = newValidatedPrevote(defRound, height, defNewProposal.Value(), signer, self, cSize)
	prevote2     = newValidatedPrevote(defRound, height, defNewProposal.Value(), makeSigner(keys[1]), &committee.Members[1], cSize)
	aggPrevote   = message.AggregatePrevotesSingle([]message.Vote{prevote1, prevote2})
	precommit1   = newValidatedPrecommit(defRound, height, defNewProposal.Value(), signer, self, cSize)
	precommit2   = newValidatedPrecommit(defRound, height, defNewProposal.Value(), makeSigner(keys[1]), &committee.Members[1], cSize)
	aggPrecommit = message.AggregatePrecommitsSingle([]message.Vote{precommit1, precommit2})

	futureVote = newValidatedPrecommit(defRound, futureHeight, defNewProposal.Value(), signer, self, cSize)

	committee2, keys2, _ = generateCommittee()
	proposal2            = newValidatedProposalMessage(height, defRound, defValidRound, makeSigner(keys2[0]), committee2, nil, proposerIdx)
	invalidPrecommit     = newValidatedPrecommit(defRound, height, proposal2.Value(), makeSigner(keys2[0]), &committee2.Members[0], committee2.Len())
)

func TestDecodeAndVerifyProofs(t *testing.T) {
	type testCase struct {
		Proof
		outCome error
	}
	var validProof Proof
	aggregatedPrecommit := randomHighlyAggregatedPrecommits(height, r)
	validProof.Type = EventType(rand.Intn(3))
	validProof.Rule = Rule(rand.Intn(10))
	validProof.Message = defNewProposal.ToLight()
	validProof.OffenderIndex = proposerIdx
	validProof.DistinctPrecommits = aggregatedPrecommit
	validProof.Evidences = append(validProof.Evidences, aggPrevote, aggPrecommit)

	p2 := validProof
	p2.OffenderIndex = committee.Len()

	p3 := validProof
	p3.OffenderIndex = committee.Len() - 1

	p4 := validProof
	p4.Message = proposal2.ToLight()

	var proofWithInvalidSignature Proof
	proofWithInvalidSignature.Rule = PO
	proofWithInvalidSignature.Message = defLightOldProposal
	proofWithInvalidSignature.Evidences = append(proofWithInvalidSignature.Evidences, invalidPrecommit)

	cases := []testCase{

		{
			validProof,
			nil,
		},
		{
			p2,
			errInvalidOffenderIdx,
		},
		{
			p3,
			errProofOffender,
		},
		{
			p4,
			message.ErrUnauthorizedAddress,
		},
		{
			proofWithInvalidSignature,
			message.ErrBadSignature,
		},
	}

	for i, tc := range cases {
		proof := tc.Proof
		rp, err := rlp.EncodeToBytes(&proof)
		require.NoError(t, err)
		decodeProof, err := decodeRawProof(rp)
		assert.NoError(t, err)
		err = verifyProofSignatures(committee, decodeProof)
		t.Log("Running TestDecodeAndVerifyProofs case", "case id", i, "actual err", err, "expected", tc.outCome)
		require.Equal(t, tc.outCome, err)
		if tc.outCome == nil {
			assert.Equal(t, tc.Proof.Rule, decodeProof.Rule)
			assert.Equal(t, tc.Proof.Message.Signature(), decodeProof.Message.Signature())
			assert.Equal(t, tc.Proof.Evidences, decodeProof.Evidences)
			assert.Equal(t, tc.Proof.DistinctPrecommits.Len(), decodeProof.DistinctPrecommits.Len())
			assert.Equal(t, true, decodeProof.DistinctPrecommits.validated)
		}
	}
}

type testCase struct {
	proof   Proof
	outCome bool
}

func TestAccusationVerifier(t *testing.T) {
	t.Run("Test accusation verifier decode with nil bytes", func(t *testing.T) {
		p, err := DecodeProof(nil)
		assert.Nil(t, p)
		assert.True(t, errors.Is(err, ErrProofSize))
	})

	t.Run("Test accusation verifier decode with invalid rlp bytes", func(t *testing.T) {
		p, err := DecodeProof([]byte{0x00, 0x01, 0x02})
		assert.Nil(t, p)
		assert.Error(t, err)
	})

	t.Run("Test accusation verifier with future height message", func(t *testing.T) {
		proof := Proof{Type: Accusation, Message: futureVote}
		raw, err := EncodeProof(&proof)
		require.NoError(t, err)
		decoded, err := DecodeProof(raw)
		require.NoError(t, err)
		// the verifier of the accusation does not know the height of the chain: the age check refuses the message of a height which has not
		// come yet (it was the check of the committee of that height in the precompile).
		require.True(t, errors.Is(PreVerifyAccusation(decoded.Message.H(), height, 256, 10, 0), errTooRecentAccusation))
		require.False(t, VerifyAccusation(decoded, committee))
	})

	cases := []testCase{
		{
			proof: Proof{
				Rule: ruleEquivocation + 100,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:    PO,
				Message: aggPrevote,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:    PVN,
				Message: defLightNewProposal,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:    PVO,
				Message: defLightNewProposal,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:    C1,
				Message: defLightNewProposal,
			},
			outCome: false,
		},
		// PO tests comes here:
		{
			proof: Proof{
				Rule:    PO,
				Message: defNewProposal,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:    PO,
				Message: defLightNewProposal,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:          PO,
				Message:       defLightOldProposal,
				OffenderIndex: proposerIdx + 1,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:          PO,
				Message:       defLightOldProposal,
				OffenderIndex: proposerIdx,
			},
			outCome: true,
		},
		// PVN tests comes here:
		{
			proof: Proof{
				Rule:    PVN,
				Message: defLightOldProposal,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:    PVN,
				Message: aggNilPrevote,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:          PVN,
				Message:       aggPrevote,
				OffenderIndex: 3,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:          PVN,
				Message:       aggPrevote,
				OffenderIndex: 0,
			},
			outCome: true,
		},
		// PVO tests comes here:
		{
			proof: Proof{
				Rule:    PVO,
				Message: defLightOldProposal,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:    PVO,
				Message: aggNilPrevote,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:          PVO,
				Message:       aggPrevote,
				OffenderIndex: 3,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:          PVO,
				Message:       aggPrevote,
				OffenderIndex: 1,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:          PVO,
				Message:       aggPrevote,
				OffenderIndex: 1,
				Evidences:     []message.Msg{defLightNewProposal},
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:          PVO,
				Message:       aggPrevote,
				OffenderIndex: 1,
				Evidences:     []message.Msg{defLightNewProposal},
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:          PVO,
				Message:       aggPrevoteForOld,
				OffenderIndex: 1,
				Evidences:     []message.Msg{oldLightProposal2},
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:          PVO,
				Message:       aggPrevoteForOld,
				OffenderIndex: 1,
				Evidences:     []message.Msg{defLightOldProposal},
			},
			outCome: true,
		},

		// C1 tests comes here:
		{
			proof: Proof{
				Rule:    C1,
				Message: aggPrevote,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:    C1,
				Message: aggNilPrecommit,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:          C1,
				Message:       aggPrecommit,
				OffenderIndex: 3,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:          C1,
				Message:       aggPrecommit,
				OffenderIndex: 1,
			},
			outCome: true,
		},
	}

	for i, tc := range cases {
		proof := tc.proof
		actual := verifyAccusation(&proof, committee)
		t.Log("running TestAccusationVerifier", "case", i, "expected", tc.outCome, "actual", actual)
		assert.Equal(t, tc.outCome, actual)
		assert.Equal(t, tc.outCome, VerifyAccusation(&proof, committee), "VerifyAccusation, case %d", i)
	}
}

func TestMisbehaviourVerifier(t *testing.T) {
	type testCase struct {
		index   int
		proof   Proof
		outCome bool
	}
	parent := newBlockHeader(height-1, committee)
	liteNewP := newValidatedLightProposal(height, 1, -1, signer, committee, nil, proposerIdx)
	liteOldP := newValidatedLightProposal(height, 3, 0, signer, committee, nil, proposerIdx)

	prevotes := make([]message.Vote, committee.Len())
	for i := range committee.Members {
		prevotes[i] = newValidatedPrevote(0, height, noneNilValue, makeSigner(keys[i]), &committee.Members[i], cSize)
	}
	aggVote := message.AggregatePrevotesSingle(prevotes)
	aggVoteNoQuorum := message.AggregatePrevotesSingle(prevotes[1:2])
	fakedVote1 := newValidatedPrevote(1, height, noneNilValue, signer, self, cSize)
	fakedVote2 := newValidatedPrevote(0, height, liteOldP.Value(), signer, self, cSize)
	fakedVote3 := newValidatedPrevote(0, height, cmn.NilValue, signer, self, cSize)
	commit1 := newValidatedPrecommit(0, height, noneNilValue, signer, self, cSize)
	commit2 := newValidatedPrecommit(0, height, noneNilValue, makeSigner(keys[1]), &committee.Members[1], cSize)
	commit3 := newValidatedPrecommit(0, height, noneNilValue, makeSigner(keys[2]), &committee.Members[2], cSize)
	commit4 := newValidatedPrecommit(0, height, cmn.NilValue, signer, self, cSize)
	commit5 := newValidatedPrecommit(2, height, noneNilValue, signer, self, cSize)
	aggCommit := message.AggregatePrecommitsSingle([]message.Vote{commit1, commit2})

	// node locked at V1 at round 0.
	preCommitPVN := newValidatedPrecommit(0, height, noneNilValue, signer, self, cSize)
	preCommitR1PVN := newValidatedPrecommit(1, height, cmn.NilValue, signer, self, cSize)
	preCommitR1PVN2 := newValidatedPrecommit(1, height, cmn.NilValue, makeSigner(keys[1]), &committee.Members[1], cSize)
	aggPrecomitR1PVN := message.AggregatePrecommitsSingle([]message.Vote{preCommitR1PVN, preCommitR1PVN2})

	preCommitR2PVN := newValidatedPrecommit(2, height, cmn.NilValue, signer, self, cSize)
	proposalPVN := newValidatedLightProposal(height, 3, -1, signer, committee, nil, proposerIdx)
	preCommitR2PVN1 := newValidatedPrecommit(2, height, noneNilValue, signer, self, cSize)
	// node preVote for V2 at round 3
	prevotePVN := newValidatedPrevote(3, height, proposalPVN.Value(), signer, self, cSize)

	// PVO settings
	correspondingProposalPVO := newValidatedLightProposal(height, 3, 0, signer, committee, nil, proposerIdx)
	maliciousPreVotePVO := newValidatedPrevote(3, height, correspondingProposalPVO.Value(), signer, self, cSize)
	// simulate quorum prevote for not v at valid round.
	votesPVO := make([]message.Vote, committee.Len())
	for i := range committee.Members {
		votesPVO[i] = newValidatedPrevote(0, height, noneNilValue, makeSigner(keys[i]), &committee.Members[i], cSize)
	}
	aggVotePVO := message.AggregatePrevotesSingle(votesPVO)
	aggVotePVONoQuorum := message.AggregatePrevotesSingle(votesPVO[2:3])

	// PVO12 settings.
	// a precommit at round 1, with value v.
	pcForVPVO12 := newValidatedPrecommit(1, height, correspondingProposalPVO.Value(), signer, self, cSize)
	// a precommit at round 2, with value not v.
	pcForNotVPVO12 := newValidatedPrecommit(2, height, noneNilValue, signer, self, cSize)
	// a prevote at round 3, with value v.
	preVotePVO12 := newValidatedPrevote(3, height, correspondingProposalPVO.Value(), signer, self, cSize)

	missingPrecommitPVO12 := HighlyAggregatedPrecommit{
		Height: height,
		MsgSigners: []*Signers{{
			Round:        pcForVPVO12.R(),
			Value:        pcForVPVO12.Value(),
			SignersIndex: pcForVPVO12.Signers().FlattenUniq(),
			SignersCoeff: pcForVPVO12.Signers().CopyCoefficients(),
		}},
		Signature: pcForVPVO12.Signature().Marshal(),
	}
	err := missingPrecommitPVO12.PreValidate(parent.Epoch.Committee, height)
	require.NoError(t, err)
	err = missingPrecommitPVO12.Validate()
	require.NoError(t, err)

	// Rule C settings.
	preCommitC := newValidatedPrecommit(0, height, noneNilValue, signer, self, cSize)
	preCommitNilC := newValidatedPrecommit(0, height, cmn.NilValue, signer, self, cSize)
	votesC := make([]message.Vote, committee.Len())
	for i := range committee.Members {
		votesC[i] = newValidatedPrevote(0, height, common.Hash{0x2}, makeSigner(keys[i]), &committee.Members[i], cSize)
	}
	aggVoteC := message.AggregatePrevotesSingle(votesC)
	aggVoteCNoQuorum := message.AggregatePrevotesSingle(votesC[2:3])

	highlyAggPrecommitPVN := AggregateDistinctPrecommits([]*message.Precommit{preCommitPVN, aggPrecomitR1PVN, preCommitR2PVN})
	err = highlyAggPrecommitPVN.PreValidate(parent.Epoch.Committee, height)
	require.NoError(t, err)
	err = highlyAggPrecommitPVN.Validate()
	require.NoError(t, err)

	validHighlyAggPrecommitPVN := AggregateDistinctPrecommits([]*message.Precommit{preCommitPVN, aggPrecomitR1PVN, preCommitR2PVN})
	err = validHighlyAggPrecommitPVN.PreValidate(parent.Epoch.Committee, height)
	require.NoError(t, err)
	err = validHighlyAggPrecommitPVN.Validate()
	require.NoError(t, err)

	gappedHighlyAggPrecommitPVN := AggregateDistinctPrecommits([]*message.Precommit{preCommitPVN, aggPrecomitR1PVN})
	err = gappedHighlyAggPrecommitPVN.PreValidate(parent.Epoch.Committee, height)
	require.NoError(t, err)
	err = gappedHighlyAggPrecommitPVN.Validate()
	require.NoError(t, err)

	highlyAggPrecommitPVO12 := AggregateDistinctPrecommits([]*message.Precommit{pcForVPVO12, pcForNotVPVO12})
	err = highlyAggPrecommitPVO12.PreValidate(parent.Epoch.Committee, height)
	require.NoError(t, err)
	err = highlyAggPrecommitPVO12.Validate()
	require.NoError(t, err)

	invalidHighlyAggPrecommitPVO12 := AggregateDistinctPrecommits([]*message.Precommit{aggPrecommit, pcForVPVO12, pcForNotVPVO12})
	err = invalidHighlyAggPrecommitPVO12.PreValidate(parent.Epoch.Committee, height)
	require.NoError(t, err)
	err = invalidHighlyAggPrecommitPVO12.Validate()
	require.NoError(t, err)

	t.Run("Test misbehaviour verifier decode with nil bytes", func(t *testing.T) {
		p, err := DecodeProof(nil)
		assert.Nil(t, p)
		assert.True(t, errors.Is(err, ErrProofSize))
	})

	t.Run("Test misbehaviour verifier decode with invalid rlp bytes", func(t *testing.T) {
		p, err := DecodeProof([]byte{0x00, 0x01, 0x02})
		assert.Nil(t, p)
		assert.Error(t, err)
	})

	t.Run("Test misbehaviour verifier with future height message", func(t *testing.T) {
		proof := Proof{Message: futureVote}
		raw, err := EncodeProof(&proof)
		require.NoError(t, err)
		decoded, err := DecodeProof(raw)
		require.NoError(t, err)
		// a vote without evidence of rule PN (the zero rule) proves nothing.
		require.False(t, VerifyMisbehaviour(decoded, committee))
	})

	tests := []testCase{
		// test proof of misbehaviour of PN handling comes here: index: 0
		{
			index: 0,
			proof: Proof{
				Rule:          PN,
				Message:       newValidatedLightProposal(height, 1, 0, signer, committee, nil, proposerIdx),
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{newValidatedPrecommit(0, height, noneNilValue, signer, self, cSize)},
			},
			outCome: false,
		},
		{
			index: 1,
			proof: Proof{
				Rule:          PN,
				Message:       liteNewP,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{newValidatedPrevote(0, height, noneNilValue, signer, self, cSize)},
			},
			outCome: false,
		},
		{
			index: 2,
			proof: Proof{
				Rule:          PN,
				Message:       liteNewP,
				OffenderIndex: 3,
				Evidences:     []message.Msg{aggCommit},
			},
			outCome: false,
		},
		{
			index: 3,
			proof: Proof{
				Rule:          PN,
				Message:       liteNewP,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{commit3},
			},
			outCome: false,
		},
		{
			index: 4,
			proof: Proof{
				Rule:          PN,
				Message:       liteNewP,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{commit4},
			},
			outCome: false,
		},
		{
			index: 5,
			proof: Proof{
				Rule:          PN,
				Message:       liteNewP,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{commit5},
			},
			outCome: false,
		},
		{
			index: 6,
			proof: Proof{
				Rule:          PN,
				Message:       liteNewP,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{aggCommit},
			},
			outCome: true,
		},
		// test proof of misbehaviour of PO handling comes here: index: 7
		{
			index: 7,
			proof: Proof{
				Rule:          PO,
				Message:       aggCommit,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{aggCommit},
			},
			outCome: false,
		},
		{
			index: 8,
			proof: Proof{
				Rule:          PO,
				Message:       liteNewP,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{aggCommit},
			},
			outCome: false,
		},
		{
			index: 9,
			proof: Proof{
				Rule:          PO,
				Message:       liteOldP,
				OffenderIndex: proposerIdx,
			},
			outCome: false,
		},
		{
			index: 10,
			proof: Proof{
				Rule:          PO,
				Message:       liteOldP,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{aggCommit},
			},
			outCome: true,
		},
		{
			index: 11,
			proof: Proof{
				Rule:          PO,
				Message:       liteOldP,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{commit5},
			},
			outCome: true,
		},
		{
			index: 12,
			proof: Proof{
				Rule:          PO,
				Message:       liteOldP,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{aggVote, aggVote},
			},
			outCome: false,
		},
		{
			index: 13,
			proof: Proof{
				Rule:          PO,
				Message:       liteOldP,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{aggVote, fakedVote1},
			},
			outCome: false,
		},
		{
			index: 14,
			proof: Proof{
				Rule:          PO,
				Message:       liteOldP,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{aggVote, fakedVote2},
			},
			outCome: false,
		},
		{
			index: 15,
			proof: Proof{
				Rule:          PO,
				Message:       liteOldP,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{aggVoteNoQuorum},
			},
			outCome: false,
		},
		{
			index: 16,
			proof: Proof{
				Rule:          PO,
				Message:       liteOldP,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{aggVote},
			},
			outCome: true,
		},
		// Misbehaviour of PVN tests comes here: index: 17
		{
			index: 17,
			// no evidence
			proof: Proof{
				Rule:          PVN,
				OffenderIndex: proposerIdx,
			},
			outCome: false,
		},
		{
			index: 18,
			// wrong message
			proof: Proof{
				Rule:          PVN,
				OffenderIndex: proposerIdx,
				Message:       liteOldP,
				Evidences:     []message.Msg{aggVote},
			},
			outCome: false,
		},
		{
			index: 19,
			// vote signers does not contain offender idx.
			proof: Proof{
				Rule:          PVN,
				OffenderIndex: proposerIdx,
				Message:       aggVoteNoQuorum,
				Evidences:     []message.Msg{aggVote},
			},
			outCome: false,
		},
		{
			index: 20,
			// vote for nil value
			proof: Proof{
				Rule:          PVN,
				OffenderIndex: proposerIdx,
				Message:       fakedVote3,
				Evidences:     []message.Msg{aggVote},
			},
			outCome: false,
		},
		{
			index: 21,
			// no corresponding proposal provided in the proof.
			proof: Proof{
				Rule:          PVN,
				OffenderIndex: proposerIdx,
				Message:       prevotePVN,
				Evidences:     []message.Msg{preCommitPVN},
			},
			outCome: false,
		},
		{
			index: 22,
			// invalid proposal provided in the proof.
			proof: Proof{
				Rule:          PVN,
				OffenderIndex: proposerIdx,
				Message:       prevotePVN,
				Evidences:     []message.Msg{liteOldP},
			},
			outCome: false,
		},
		{
			index: 23,
			// evidence contains valid precomit message.
			proof: Proof{
				Rule:               PVN,
				OffenderIndex:      proposerIdx,
				Message:            prevotePVN,
				DistinctPrecommits: validHighlyAggPrecommitPVN,
				Evidences:          []message.Msg{proposalPVN},
			},
			outCome: true,
		},
		{
			index: 24,
			// proof contains round gaps in precommits
			proof: Proof{
				Rule:               PVN,
				OffenderIndex:      proposerIdx,
				Message:            prevotePVN,
				DistinctPrecommits: gappedHighlyAggPrecommitPVN,
				Evidences:          []message.Msg{proposalPVN},
			},
			outCome: false,
		},
		{
			index: 25,
			// the evidence just contain a proposal, there is no precomit message or aggregated precommit at all.
			proof: Proof{
				Rule:          PVN,
				OffenderIndex: proposerIdx,
				Message:       prevotePVN,
				Evidences:     []message.Msg{proposalPVN},
			},
			outCome: false,
		},
		{
			index: 26,
			// there is a single valid precomit attached in the evidence field.
			proof: Proof{
				Rule:          PVN,
				OffenderIndex: proposerIdx,
				Message:       prevotePVN,
				Evidences:     []message.Msg{proposalPVN, preCommitR2PVN1},
			},
			outCome: true,
		},
		{
			index: 27,
			// there is a aggregated valid precommit attached.
			proof: Proof{
				Rule:               PVN,
				OffenderIndex:      proposerIdx,
				Message:            prevotePVN,
				DistinctPrecommits: highlyAggPrecommitPVN,
				Evidences:          []message.Msg{proposalPVN},
			},
			outCome: true,
		},
		// PVO tests comes here:
		{
			index: 28,
			// no message
			proof: Proof{
				Rule:          PVO,
				OffenderIndex: proposerIdx,
			},
			outCome: false,
		},
		{
			index: 29,
			// invalid message type.
			proof: Proof{
				Rule:          PVO,
				Message:       liteOldP,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{proposalPVN, preCommitPVN, aggPrecomitR1PVN, preCommitR2PVN},
			},
			outCome: false,
		},
		{
			index: 30,
			// vote signers does not contain offender idx.
			proof: Proof{
				Rule:          PVO,
				Message:       fakedVote3,
				OffenderIndex: proposerIdx + 1,
				Evidences:     []message.Msg{proposalPVN, preCommitPVN, aggPrecomitR1PVN, preCommitR2PVN},
			},
			outCome: false,
		},
		{
			index: 31,
			// vote signers does not contain offender idx.
			// vote signers does not contain offender idx.
			proof: Proof{
				Rule:          PVO,
				Message:       fakedVote3,
				OffenderIndex: proposerIdx + 1,
				Evidences:     []message.Msg{proposalPVN, preCommitPVN, aggPrecomitR1PVN, preCommitR2PVN},
			},
			outCome: false,
		},
		{
			index: 32,
			// vote for nil cannot be accountable
			proof: Proof{
				Rule:          PVO,
				Message:       fakedVote3,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{proposalPVN, preCommitPVN, aggPrecomitR1PVN, preCommitR2PVN},
			},
			outCome: false,
		},
		{
			index: 33,
			// there is no corresponding proposal in the proof.
			proof: Proof{
				Rule:          PVO,
				Message:       fakedVote2,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{preCommitPVN, aggPrecomitR1PVN, preCommitR2PVN},
			},
			outCome: false,
		},
		{
			index: 34,
			// there is no corresponding proposal in the proof.
			proof: Proof{
				Rule:          PVO,
				Message:       fakedVote2,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{preCommitPVN, aggPrecomitR1PVN, preCommitR2PVN},
			},
			outCome: false,
		},
		{
			index: 35,
			// there is invalid proposal in the proof.
			proof: Proof{
				Rule:          PVO,
				Message:       maliciousPreVotePVO,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{oldLightProposal2, aggVotePVO},
			},
			outCome: false,
		},
		{
			index: 36,
			// there is invalid prevotes in the proof
			proof: Proof{
				Rule:          PVO,
				Message:       maliciousPreVotePVO,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{correspondingProposalPVO, aggPrevote},
			},
			outCome: false,
		},
		{
			index: 37,
			// there is duplicated vote in the proof.
			proof: Proof{
				Rule:          PVO,
				Message:       maliciousPreVotePVO,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{correspondingProposalPVO, aggVotePVO, aggVotePVO},
			},
			outCome: false,
		},
		{
			index: 38,
			// there is less than quorum prevotes in the proof.
			proof: Proof{
				Rule:          PVO,
				Message:       maliciousPreVotePVO,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{correspondingProposalPVO, aggVotePVONoQuorum},
			},
			outCome: false,
		},
		{
			index: 39,
			proof: Proof{
				Rule:          PVO,
				Message:       maliciousPreVotePVO,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{correspondingProposalPVO, aggVotePVO},
			},
			outCome: true,
		},
		// PVO12 tests comes here:
		{
			index: 40,
			// no evidence.
			proof: Proof{
				Rule: PVO12,
			},
			outCome: false,
		},
		{
			index: 41,
			// wrong msg type
			proof: Proof{
				Rule:      PVO12,
				Message:   liteOldP,
				Evidences: []message.Msg{correspondingProposalPVO},
			},
			outCome: false,
		},
		{
			index: 42,
			// wrong offender index
			proof: Proof{
				Rule:          PVO12,
				Message:       preVotePVO12,
				OffenderIndex: proposerIdx + 1,
				Evidences:     []message.Msg{correspondingProposalPVO},
			},
			outCome: false,
		},
		{
			index: 43,
			// prevote for nil is not accountable
			proof: Proof{
				Rule:          PVO12,
				Message:       fakedVote3,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{correspondingProposalPVO},
			},
			outCome: false,
		},
		{
			// there is no corresponding proposal from the proof
			index: 44,
			proof: Proof{
				Rule:          PVO12,
				Message:       preVotePVO12,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{pcForVPVO12},
			},
			outCome: false,
		},
		{
			index: 45,
			// there is invalid proposal from the proof
			proof: Proof{
				Rule:          PVO12,
				Message:       preVotePVO12,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{liteOldP},
			},
			outCome: false,
		},
		{
			index: 46,
			// there is invalid precommits from the proof
			proof: Proof{
				Rule:               PVO12,
				Message:            preVotePVO12,
				OffenderIndex:      proposerIdx,
				DistinctPrecommits: invalidHighlyAggPrecommitPVO12,
				Evidences:          []message.Msg{correspondingProposalPVO},
			},
			outCome: false,
		},
		{
			index: 47,
			// there is missing round of precommits from the proof
			proof: Proof{
				Rule:               PVO12,
				Message:            preVotePVO12,
				OffenderIndex:      proposerIdx,
				DistinctPrecommits: missingPrecommitPVO12,
				Evidences:          []message.Msg{correspondingProposalPVO},
			},
			outCome: false,
		},
		{
			index: 48,
			proof: Proof{
				Rule:               PVO12,
				Message:            preVotePVO12,
				OffenderIndex:      proposerIdx,
				DistinctPrecommits: highlyAggPrecommitPVO12,
				Evidences:          []message.Msg{correspondingProposalPVO},
			},
			outCome: true,
		},
		// C1 misbehaviour proof handling starts from here:
		{
			index: 49,
			// no evidence
			proof: Proof{
				Rule: C,
			},
			outCome: false,
		},
		{
			index: 50,
			// wrong message type.
			proof: Proof{
				Rule:      C,
				Evidences: []message.Msg{aggVoteC},
			},
			outCome: false,
		},
		{
			index: 51,
			// msg signer does not contain offender.
			proof: Proof{
				Rule:          C,
				Message:       preCommitC,
				OffenderIndex: proposerIdx + 1,
				Evidences:     []message.Msg{aggVoteC},
			},
			outCome: false,
		},
		{
			index: 52,
			// precommit for nil is not accountable.
			proof: Proof{
				Rule:          C,
				Message:       preCommitNilC,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{aggVoteC},
			},
			outCome: false,
		},
		{
			index: 53,
			// there is invalid msg in the evidence.
			proof: Proof{
				Rule:          C,
				Message:       preCommitC,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{aggVoteC, liteOldP, preCommitC},
			},
			outCome: false,
		},
		{
			index: 54,
			// there is duplicated msg in the evidence.
			proof: Proof{
				Rule:          C,
				Message:       preCommitC,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{aggVoteC, aggVoteC},
			},
			outCome: false,
		},
		{
			index: 55,
			// there is less quorum prevotes in the evidence.
			proof: Proof{
				Rule:          C,
				Message:       preCommitC,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{aggVoteCNoQuorum},
			},
			outCome: false,
		},
		{
			index: 56,
			proof: Proof{
				Rule:          C,
				Message:       preCommitC,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{aggVoteC},
			},
			outCome: true,
		},
	}
	for _, tc := range tests {
		proof := tc.proof
		ret := misbehaviourVerifier{}.validateFault(&proof, committee)
		if tc.outCome != ret {
			t.Log("TestMisbehaviourVerifier", "case", tc.index, "config", tc, "expected", tc.outCome, "actual", ret)
		}
		assert.Equal(t, tc.outCome, ret)
		// the exported entry point gives the same answer.
		assert.Equal(t, tc.outCome, VerifyMisbehaviour(&proof, committee), "VerifyMisbehaviour, case %d", tc.index)
	}
}

func TestInnocenceVerifier(t *testing.T) {
	proposalPO := newValidatedLightProposal(height, 1, 0, signer, committee, nil, proposerIdx)
	votesPO := make([]message.Vote, committee.Len())
	for i := range committee.Members {
		votesPO[i] = newValidatedPrevote(0, height, proposalPO.Value(), makeSigner(keys[i]), &committee.Members[i], cSize)
	}
	aggVotesPO := message.AggregatePrevotesSingle(votesPO)
	aggVotesPONoQuorum := message.AggregatePrevotesSingle(votesPO[2:3])
	votesForOtherValue := newValidatedPrevote(0, height, noneNilValue, signer, self, cSize)

	nilPrevote := newValidatedPrevote(1, height, cmn.NilValue, signer, self, cSize)

	// PVN settings
	lightProposalPVN := newValidatedLightProposal(height, 1, -1, signer, committee, nil, proposerIdx)

	// PVO settings
	proposalPVO := newValidatedLightProposal(height, 1, 0, signer, committee, nil, proposerIdx)
	preVotePVO := newValidatedPrevote(1, height, proposalPVO.Value(), signer, self, cSize)
	preVoteNilPVO := newValidatedPrevote(1, height, cmn.NilValue, signer, self, cSize)
	// prepare quorum prevotes at valid round.
	votesPVO := make([]message.Vote, committee.Len())
	for i := range committee.Members {
		votesPVO[i] = newValidatedPrevote(0, height, proposalPVO.Value(), makeSigner(keys[i]), &committee.Members[i], cSize)
	}
	aggVotePVO := message.AggregatePrevotesSingle(votesPVO)
	aggVotePVONoQuorum := message.AggregatePrevotesSingle(votesPVO[2:3])

	// C1 settings
	preCommitC1 := newValidatedPrecommit(1, height, noneNilValue, signer, self, cSize)
	preCommitC1Nil := newValidatedPrecommit(1, height, cmn.NilValue, signer, self, cSize)
	votesC1 := make([]message.Vote, committee.Len())
	for i := range committee.Members {
		votesC1[i] = newValidatedPrevote(1, height, noneNilValue, makeSigner(keys[i]), &committee.Members[i], cSize)
	}
	aggVoteC1 := message.AggregatePrevotesSingle(votesC1)
	preVoteC1ForOtherV := newValidatedPrevote(1, height, proposalPO.Value(), signer, self, cSize)
	aggVoteC1NoQuorum := message.AggregatePrevotesSingle(votesC1[2:3])

	t.Run("Test innocence verifier decode with nil bytes", func(t *testing.T) {
		p, err := DecodeProof(nil)
		assert.Nil(t, p)
		assert.True(t, errors.Is(err, ErrProofSize))
	})

	t.Run("Test validate innocence Proof with invalid Signature() of message", func(t *testing.T) {
		invalidCommittee, iKeys, _ := generateCommittee()
		p := &Proof{
			Type:          Innocence,
			Rule:          PO,
			OffenderIndex: proposerIdx,
			Message:       newValidatedLightProposal(height, 1, 0, makeSigner(iKeys[0]), invalidCommittee, nil, 0),
		}
		raw, err := EncodeProof(p)
		require.NoError(t, err)
		decoded, err := DecodeProof(raw)
		require.NoError(t, err)
		require.Error(t, VerifyProofSignatures(committee, decoded))
	})

	t.Run("Test validate innocence Proof, with invalid Signature() of evidence msgs", func(t *testing.T) {
		var p Proof
		p.Type = Innocence
		p.Rule = PO
		p.OffenderIndex = proposerIdx
		invalidCommittee, iKeys, _ := generateCommittee()
		proposal := newValidatedLightProposal(height, 1, 0, signer, committee, nil, proposerIdx)
		p.Message = proposal
		invalidPreVote := newValidatedPrevote(1, height, proposal.Value(), makeSigner(iKeys[0]),
			&invalidCommittee.Members[0], invalidCommittee.Len())
		p.Evidences = append(p.Evidences, invalidPreVote)

		raw, err := EncodeProof(&p)
		require.NoError(t, err)
		decoded, err := DecodeProof(raw)
		require.NoError(t, err)
		require.Error(t, VerifyProofSignatures(committee, decoded))
	})

	tests := []testCase{
		// Innocence proof of PO test comes here:
		{
			// wrong msg provided in the proof.
			proof: Proof{
				Rule:          PO,
				Message:       newValidatedPrevote(1, height, noneNilValue, signer, self, cSize),
				OffenderIndex: proposerIdx,
			},
			outCome: false,
		},
		{
			// wrong proposal provided in the proof.
			proof: Proof{
				Rule:          PO,
				Message:       newValidatedLightProposal(height, 1, -1, signer, committee, nil, proposerIdx),
				OffenderIndex: proposerIdx,
			},
			outCome: false,
		},
		{
			// have preVote of different value than proposal
			proof: Proof{
				Rule:          PO,
				Message:       newValidatedLightProposal(height, 1, 0, signer, committee, nil, proposerIdx),
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{newValidatedPrevote(0, height, noneNilValue, signer, self, cSize)},
			},
			outCome: false,
		},
		{
			// have prevotes for other value
			proof: Proof{
				Rule:          PO,
				Message:       proposalPO,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{votesForOtherValue},
			},
			outCome: false,
		},
		{
			// have no quorum prevotes from proof
			proof: Proof{
				Rule:          PO,
				Message:       proposalPO,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{aggVotesPONoQuorum},
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:          PO,
				Message:       proposalPO,
				OffenderIndex: proposerIdx,
				Evidences:     []message.Msg{aggVotesPO},
			},
			outCome: true,
		},
		// Innocence proof of PVN test comes here:
		{
			// wrong msg provided in the proof.
			proof: Proof{
				Rule: PVN,
			},
			outCome: false,
		},
		{
			// prevote for nil is not accountable.
			proof: Proof{
				Rule:          PVN,
				OffenderIndex: proposerIdx,
				Message:       nilPrevote,
			},
			outCome: false,
		},
		{
			// no evidence
			proof: Proof{
				Rule:          PVN,
				OffenderIndex: proposerIdx,
				Message:       aggVotesPO,
			},
			outCome: false,
		},
		{
			// wrong msg in evidence.
			proof: Proof{
				Rule:          PVN,
				OffenderIndex: proposerIdx,
				Message:       aggVotesPO,
				Evidences:     []message.Msg{aggVotesPO},
			},
			outCome: false,
		},
		{
			// wrong msg in evidence.
			proof: Proof{
				Rule:          PVN,
				OffenderIndex: proposerIdx,
				Message:       newValidatedPrevote(1, height, lightProposalPVN.Value(), signer, self, cSize),
				Evidences:     []message.Msg{lightProposalPVN},
			},
			outCome: true,
		},
		// Innocence proof of PVO test comes here:
		{
			// wrong message
			proof: Proof{
				Rule:          PVO,
				OffenderIndex: proposerIdx,
				Message:       lightProposalPVN,
			},
			outCome: false,
		},
		{
			// prevote nil is not accountable
			proof: Proof{
				Rule:          PVO,
				Evidences:     []message.Msg{proposalPVO, aggVotePVO},
				OffenderIndex: proposerIdx,
				Message:       preVoteNilPVO,
			},
			outCome: false,
		},
		{
			// no evidence
			proof: Proof{
				Rule:          PVO,
				OffenderIndex: proposerIdx,
				Message:       preVotePVO,
			},
			outCome: false,
		},
		{
			// there is no corresponding proposal in the evidence.
			proof: Proof{
				Rule:          PVO,
				Evidences:     []message.Msg{aggVotePVO},
				OffenderIndex: proposerIdx,
				Message:       preVotePVO,
			},
			outCome: false,
		},
		{
			// there is votes for other value in the evidence.
			proof: Proof{
				Rule:          PVO,
				Evidences:     []message.Msg{proposalPVO, aggVotePVO, votesForOtherValue},
				OffenderIndex: proposerIdx,
				Message:       preVotePVO,
			},
			outCome: false,
		},
		{
			// there are duplicated votes in evidence.
			proof: Proof{
				Rule:          PVO,
				Evidences:     []message.Msg{proposalPVO, aggVotePVO, aggVotePVO},
				OffenderIndex: proposerIdx,
				Message:       preVotePVO,
			},
			outCome: false,
		},
		{
			// there are less quorum votes in evidence.
			proof: Proof{
				Rule:          PVO,
				Evidences:     []message.Msg{proposalPVO, aggVotePVONoQuorum},
				OffenderIndex: proposerIdx,
				Message:       preVotePVO,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:          PVO,
				Evidences:     []message.Msg{proposalPVO, aggVotePVO},
				OffenderIndex: proposerIdx,
				Message:       preVotePVO,
			},
			outCome: true,
		},
		// Innocence proof of C1 test comes here:
		{
			// wrong message type.
			proof: Proof{
				Rule:          C1,
				Evidences:     []message.Msg{aggVoteC1},
				OffenderIndex: proposerIdx,
				Message:       prevote2,
			},
			outCome: false,
		},
		{
			// precomit for nil is not accountable.
			proof: Proof{
				Rule:          C1,
				Evidences:     []message.Msg{aggVoteC1},
				OffenderIndex: proposerIdx,
				Message:       preCommitC1Nil,
			},
			outCome: false,
		},
		{
			// votes for other value.
			proof: Proof{
				Rule:          C1,
				Evidences:     []message.Msg{aggVoteC1NoQuorum, preVoteC1ForOtherV},
				OffenderIndex: proposerIdx,
				Message:       preCommitC1,
			},
			outCome: false,
		},
		{
			// duplicated msg in evidence.
			proof: Proof{
				Rule:          C1,
				Evidences:     []message.Msg{aggVoteC1, aggVoteC1},
				OffenderIndex: proposerIdx,
				Message:       preCommitC1,
			},
			outCome: false,
		},
		{
			proof: Proof{
				Rule:          C1,
				Evidences:     []message.Msg{aggVoteC1},
				OffenderIndex: proposerIdx,
				Message:       preCommitC1,
			},
			outCome: true,
		},
	}

	for i, tc := range tests {
		proof := tc.proof
		ret := verifyInnocenceProof(&proof, committee)
		if ret != tc.outCome {
			t.Log("TestInnocenceVerifier", "case", i, "config", tc, "expected", tc.outCome, "actual", ret)
		}
		assert.Equal(t, tc.outCome, ret)
		assert.Equal(t, tc.outCome, VerifyInnocence(&proof, committee), "VerifyInnocence, case %d", i)
	}
}

// mirrors what happens in Accountability.sol when range changes
func computeGracePeriod(oldRange uint64, newRange uint64) uint64 {
	gracePeriod := uint64(0)
	if newRange > oldRange {
		diff := newRange - oldRange
		gracePeriod = diff - diff/4
	}
	return gracePeriod
}

func msgForHeight(height uint64) message.Msg {
	return newValidatedPrecommit(0, height, cmn.NilValue, signer, self, cSize)
}

func effectiveRange(accountabilityRange uint64, gracePeriod uint64) uint64 {
	return accountabilityRange - accountabilityRange/4 - gracePeriod
}

func TestPreverifyAccusationWithRangeChange(t *testing.T) {
	lastMinedBlock := uint64(1000)
	currentCoreHeight := lastMinedBlock + 1
	accountabilityRange := uint64(256)
	accountabilityDelta := uint64(10)
	gracePeriod := uint64(0)
	offset := uint64(100)

	// standard case, accusation should be allowed in the window
	// (lastMinedBlock - effectiveRange,lastMinedBlock-delta]
	leftBoundary := lastMinedBlock - effectiveRange(accountabilityRange, gracePeriod)
	rightBoundary := lastMinedBlock - accountabilityDelta
	t.Logf("lastMinedBlock: %d, leftBoundary: %d, right boundary: %d", lastMinedBlock, leftBoundary, rightBoundary)
	for accusationHeight := leftBoundary - offset; accusationHeight <= rightBoundary+offset; accusationHeight++ {
		err := preVerifyAccusation(msgForHeight(accusationHeight), currentCoreHeight, accountabilityRange, accountabilityDelta, gracePeriod)
		switch {
		case accusationHeight <= leftBoundary:
			t.Logf("height %d, before left boundary, expecting err: %v", accusationHeight, err)
			require.Error(t, err)
		case accusationHeight > leftBoundary && accusationHeight <= rightBoundary:
			t.Logf("height %d, inside boundary, err should be nil: %v", accusationHeight, err)
			require.NoError(t, err)
		case accusationHeight > rightBoundary:
			t.Logf("height %d, after right boundary, expecting err: %v", accusationHeight, err)
			require.Error(t, err)
		default:
			t.Fatalf("should not happen")
		}
	}

	// range decrease, shouldn't affect
	newAccountabilityRange := accountabilityRange - 20
	t.Logf("decreasing range from %d to %d", accountabilityRange, newAccountabilityRange)
	gracePeriod = computeGracePeriod(accountabilityRange, newAccountabilityRange)
	t.Logf("oldRange: %d, newRange: %d, gracePeriod: %d", accountabilityRange, newAccountabilityRange, gracePeriod)
	// (lastMinedBlock - effectiveRange,lastMinedBlock-delta]
	leftBoundary = lastMinedBlock - effectiveRange(newAccountabilityRange, gracePeriod)
	rightBoundary = lastMinedBlock - accountabilityDelta
	t.Logf("lastMinedBlock: %d, leftBoundary: %d, right boundary: %d", lastMinedBlock, leftBoundary, rightBoundary)
	for accusationHeight := leftBoundary - offset; accusationHeight <= rightBoundary+offset; accusationHeight++ {
		err := preVerifyAccusation(msgForHeight(accusationHeight), currentCoreHeight, newAccountabilityRange, accountabilityDelta, gracePeriod)
		switch {
		case accusationHeight <= leftBoundary:
			t.Logf("height %d, before left boundary, expecting err: %v", accusationHeight, err)
			require.Error(t, err)
		case accusationHeight > leftBoundary && accusationHeight <= rightBoundary:
			t.Logf("height %d, inside boundary, err should be nil: %v", accusationHeight, err)
			require.NoError(t, err)
		case accusationHeight > rightBoundary:
			t.Logf("height %d, after right boundary, expecting err: %v", accusationHeight, err)
			require.Error(t, err)
		default:
			t.Fatalf("should not happen")
		}
	}

	// range increase, grace period should come into play
	newAccountabilityRange = accountabilityRange + 20
	t.Logf("increasing range from %d to %d", accountabilityRange, newAccountabilityRange)
	gracePeriod = computeGracePeriod(accountabilityRange, newAccountabilityRange)
	t.Logf("oldRange: %d, newRange: %d, gracePeriod: %d", accountabilityRange, newAccountabilityRange, gracePeriod)
	// (lastMinedBlock - effectiveRange,lastMinedBlock-delta]
	leftBoundary = lastMinedBlock - effectiveRange(newAccountabilityRange, gracePeriod)
	rightBoundary = lastMinedBlock - accountabilityDelta
	t.Logf("lastMinedBlock: %d, leftBoundary: %d, right boundary: %d", lastMinedBlock, leftBoundary, rightBoundary)
	for accusationHeight := leftBoundary - offset; accusationHeight <= rightBoundary+offset; accusationHeight++ {
		err := preVerifyAccusation(msgForHeight(accusationHeight), currentCoreHeight, newAccountabilityRange, accountabilityDelta, gracePeriod)
		switch {
		case accusationHeight <= leftBoundary:
			t.Logf("height %d, before left boundary, expecting err: %v", accusationHeight, err)
			require.Error(t, err)
		case accusationHeight > leftBoundary && accusationHeight <= rightBoundary:
			t.Logf("height %d, inside boundary, err should be nil: %v", accusationHeight, err)
			require.NoError(t, err)
		case accusationHeight > rightBoundary:
			t.Logf("height %d, after right boundary, expecting err: %v", accusationHeight, err)
			require.Error(t, err)
		default:
			t.Fatalf("should not happen")
		}
	}

	// simulate the mining of 1 block, grace period decreases
	lastMinedBlock++
	currentCoreHeight = lastMinedBlock + 1
	t.Logf("mining one block. last mined block %d, current core height %d", lastMinedBlock, currentCoreHeight)
	gracePeriod--
	// (lastMinedBlock - effectiveRange,lastMinedBlock-delta]
	leftBoundary = lastMinedBlock - effectiveRange(newAccountabilityRange, gracePeriod)
	rightBoundary = lastMinedBlock - accountabilityDelta
	t.Logf("lastMinedBlock: %d, leftBoundary: %d, right boundary: %d", lastMinedBlock, leftBoundary, rightBoundary)
	for accusationHeight := leftBoundary - offset; accusationHeight <= rightBoundary+offset; accusationHeight++ {
		err := preVerifyAccusation(msgForHeight(accusationHeight), currentCoreHeight, newAccountabilityRange, accountabilityDelta, gracePeriod)
		switch {
		case accusationHeight <= leftBoundary:
			t.Logf("height %d, before left boundary, expecting err: %v", accusationHeight, err)
			require.Error(t, err)
		case accusationHeight > leftBoundary && accusationHeight <= rightBoundary:
			t.Logf("height %d, inside boundary, err should be nil: %v", accusationHeight, err)
			require.NoError(t, err)
		case accusationHeight > rightBoundary:
			t.Logf("height %d, after right boundary, expecting err: %v", accusationHeight, err)
			require.Error(t, err)
		default:
			t.Fatalf("should not happen")
		}
	}
}

// The rules which the verifiers of this package refuse (they are verified by other means). The original TestCheckEquivocation checked that
// the Equivocation of the precompile was valid; here the same proofs are refused by VerifyMisbehaviour, as are the other refused rules.
func TestRefusedRules(t *testing.T) {
	round := int64(0)
	refused := []Rule{ruleInvalidProposal, ruleInvalidProposer, ruleEquivocation, C1, Rule(200)}

	proposalEquivocation := func() *Proof {
		p := &Proof{Message: newValidatedLightProposal(height, round, -1, signer, committee, nil, proposerIdx), OffenderIndex: proposerIdx}
		p.Evidences = append(p.Evidences, newValidatedLightProposal(height, round, 1, signer, committee, nil, proposerIdx))
		return p
	}
	prevoteEquivocation := func() *Proof {
		p := &Proof{Message: newValidatedPrevote(round, height, cmn.NilValue, signer, self, cSize), OffenderIndex: proposerIdx}
		p.Evidences = append(p.Evidences, newValidatedPrevote(round, height, common.Hash{0x1}, signer, self, cSize))
		return p
	}
	precommitEquivocation := func() *Proof {
		p := &Proof{Message: newValidatedPrecommit(round, height, cmn.NilValue, signer, self, cSize), OffenderIndex: proposerIdx}
		p.Evidences = append(p.Evidences, newValidatedPrecommit(round, height, common.Hash{0x1}, signer, self, cSize))
		return p
	}
	for name, build := range map[string]func() *Proof{
		"proposal equivocation":  proposalEquivocation,
		"prevote equivocation":   prevoteEquivocation,
		"precommit equivocation": precommitEquivocation,
	} {
		for _, rule := range refused {
			p := build()
			p.Rule = rule
			require.False(t, VerifyMisbehaviour(p, committee), "%s with rule %v is refused", name, rule)
			require.False(t, misbehaviourVerifier{}.validateFault(p, committee), "%s with rule %v is refused", name, rule)
		}
	}

	// rules which have no accusation are refused by VerifyAccusation too.
	for _, rule := range []Rule{PN, PVO12, C, ruleInvalidProposal, ruleInvalidProposer, ruleEquivocation, Rule(200)} {
		p := prevoteEquivocation()
		p.Rule = rule
		require.False(t, VerifyAccusation(p, committee), "accusation of rule %v", rule)
	}
}

func TestProofRoundTrip(t *testing.T) {
	prop := newValidatedLightProposal(height, 1, 0, signer, committee, nil, proposerIdx)
	prevote := newValidatedPrevote(1, height, noneNilValue, signer, self, cSize)
	precommit := newValidatedPrecommit(1, height, noneNilValue, signer, self, cSize)
	aggVotes := message.AggregatePrevotesSingle([]message.Vote{prevote, newValidatedPrevote(1, height, noneNilValue, makeSigner(keys[1]), &committee.Members[1], cSize)})
	aggCommits := message.AggregatePrecommitsSingle([]message.Vote{precommit, newValidatedPrecommit(1, height, noneNilValue, makeSigner(keys[1]), &committee.Members[1], cSize)})
	distinct := randomHighlyAggregatedPrecommits(height, r)

	cases := map[string]Proof{
		"light proposal message":   {Type: Misbehaviour, Rule: PO, Message: prop, OffenderIndex: proposerIdx, Evidences: []message.Msg{aggVotes}},
		"prevote message":          {Type: Accusation, Rule: PVN, Message: prevote, OffenderIndex: proposerIdx},
		"precommit message":        {Type: Accusation, Rule: C1, Message: precommit, OffenderIndex: proposerIdx},
		"aggregated prevote":       {Type: Innocence, Rule: PVO, Message: aggVotes, OffenderIndex: 1, Evidences: []message.Msg{prop}},
		"aggregated precommit":     {Type: Misbehaviour, Rule: C, Message: aggCommits, OffenderIndex: 1, Evidences: []message.Msg{aggVotes}},
		"all three as evidences":   {Type: Misbehaviour, Rule: PVO12, Message: prevote, Evidences: []message.Msg{prop, prevote, precommit}, DistinctPrecommits: distinct},
		"offender at the end":      {Type: Misbehaviour, Rule: PN, Message: prop, OffenderIndex: committee.Len() - 1},
		"distinct precommits only": {Type: Misbehaviour, Rule: PVN, Message: prevote, DistinctPrecommits: distinct},
	}
	for name, p := range cases {
		p := p
		t.Run(name, func(t *testing.T) {
			raw, err := EncodeProof(&p)
			require.NoError(t, err)
			require.LessOrEqual(t, len(raw), MaxProofSize)

			got, err := DecodeProof(raw)
			require.NoError(t, err)
			require.Equal(t, p.Type, got.Type)
			require.Equal(t, p.Rule, got.Rule)
			require.Equal(t, p.OffenderIndex, got.OffenderIndex)
			require.Equal(t, p.Message.Code(), got.Message.Code())
			require.Equal(t, p.Message.Hash(), got.Message.Hash())
			require.Equal(t, p.Message.Signature().Marshal(), got.Message.Signature().Marshal())
			require.Len(t, got.Evidences, len(p.Evidences))
			for i := range p.Evidences {
				require.Equal(t, p.Evidences[i].Code(), got.Evidences[i].Code())
				require.Equal(t, p.Evidences[i].Hash(), got.Evidences[i].Hash())
			}
			require.Equal(t, p.DistinctPrecommits.Len(), got.DistinctPrecommits.Len())

			// the encoding is deterministic: encoding the decoded proof gives the same bytes.
			again, err := EncodeProof(got)
			require.NoError(t, err)
			require.Equal(t, raw, again)

			// rlp.EncodeToBytes of the value and of the pointer agree with EncodeProof.
			viaRlp, err := rlp.EncodeToBytes(&p)
			require.NoError(t, err)
			require.Equal(t, raw, viaRlp)
		})
	}

	t.Run("a full proposal is not encoded", func(t *testing.T) {
		p := Proof{Rule: PO, Message: defNewProposal}
		_, err := EncodeProof(&p)
		require.Error(t, err)
	})
}

func TestDecodeProofBounds(t *testing.T) {
	prevote := newValidatedPrevote(1, height, noneNilValue, signer, self, cSize)
	precommit := newValidatedPrecommit(1, height, noneNilValue, signer, self, cSize)
	proofWith := func(n int) []byte {
		p := Proof{Type: Misbehaviour, Rule: C, Message: precommit}
		for i := 0; i < n; i++ {
			p.Evidences = append(p.Evidences, prevote)
		}
		raw, err := EncodeProof(&p)
		require.NoError(t, err)
		return raw
	}

	t.Run("empty", func(t *testing.T) {
		for _, b := range [][]byte{nil, {}} {
			p, err := DecodeProof(b)
			require.Nil(t, p)
			require.True(t, errors.Is(err, ErrProofSize))
		}
	})

	t.Run("oversize input", func(t *testing.T) {
		for _, n := range []int{MaxProofSize + 1, MaxProofSize + 100, 10 * MaxProofSize} {
			p, err := DecodeProof(make([]byte, n))
			require.Nil(t, p)
			require.True(t, errors.Is(err, ErrProofSize), "size %d", n)
		}
		// a valid proof padded above the limit is refused by its size, before it is decoded.
		padded := append(proofWith(1), make([]byte, MaxProofSize)...)
		p, err := DecodeProof(padded)
		require.Nil(t, p)
		require.True(t, errors.Is(err, ErrProofSize))
	})

	t.Run("evidence count", func(t *testing.T) {
		raw := proofWith(MaxEvidences)
		require.LessOrEqual(t, len(raw), MaxProofSize)
		p, err := DecodeProof(raw)
		require.NoError(t, err)
		require.Len(t, p.Evidences, MaxEvidences)

		raw = proofWith(MaxEvidences + 1)
		require.LessOrEqual(t, len(raw), MaxProofSize, "the proof is refused by its evidence count, not by its size")
		p, err = DecodeProof(raw)
		require.Nil(t, p)
		require.True(t, errors.Is(err, errMaxEvidences), "got %v", err)
	})

	t.Run("VerifyProofSignatures bounds the evidence of a proof built in memory", func(t *testing.T) {
		p := &Proof{Type: Misbehaviour, Rule: C, Message: precommit}
		for i := 0; i < MaxEvidences+1; i++ {
			p.Evidences = append(p.Evidences, prevote)
		}
		require.True(t, errors.Is(VerifyProofSignatures(committee, p), errMaxEvidences))
	})

	t.Run("VerifyProofSignatures refuses nil arguments", func(t *testing.T) {
		require.Error(t, VerifyProofSignatures(nil, &Proof{Message: precommit}))
		require.Error(t, VerifyProofSignatures(committee, nil))
		require.Error(t, VerifyProofSignatures(committee, &Proof{}))
		require.Error(t, VerifyProofSignatures(&types.Committee{}, &Proof{Message: precommit}))
		require.False(t, VerifyMisbehaviour(&Proof{Rule: PN}, committee))
		require.False(t, VerifyAccusation(&Proof{Rule: PO}, committee))
		require.False(t, VerifyInnocence(&Proof{Rule: PO}, committee))
	})

	t.Run("garbage", func(t *testing.T) {
		valid := proofWith(2)
		garbage := map[string][]byte{
			"one zero byte":      {0x00},
			"a string":           []byte("not a proof at all"),
			"empty list":         {0xc0},
			"list of one byte":   {0xc1, 0x00},
			"truncated proof":    valid[:len(valid)/2],
			"proof less a byte":  valid[:len(valid)-1],
			"proof plus a byte":  append(append([]byte{}, valid...), 0x00),
			"huge declared list": {0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff},
			"nested lists":       {0xc3, 0xc2, 0xc1, 0xc0},
			"all 0xff":           bytes.Repeat([]byte{0xff}, 512),
		}
		for name, b := range garbage {
			require.NotPanics(t, func() {
				p, err := DecodeProof(b)
				require.Error(t, err, name)
				require.Nil(t, p, name)
			}, name)
		}
	})

	t.Run("a message with an unknown type code or without message", func(t *testing.T) {
		valid := proofWith(1)
		// the code of the message type is the first byte of the typed message: the first occurrence of the precommit code is changed.
		bad := append([]byte{}, valid...)
		idx := bytes.IndexByte(bad, message.PrecommitCode)
		require.GreaterOrEqual(t, idx, 0)
		bad[idx] = 0x7f
		require.NotPanics(t, func() {
			p, err := DecodeProof(bad)
			require.Error(t, err)
			require.Nil(t, p)
		})
	})
}

// randomInputs are the inputs of the decoding tests: random bytes, random bytes with a proper RLP list header, and mutations of valid proofs.
func randomInputs(rng *rand.Rand, n int) [][]byte {
	valid := make([][]byte, 0, 4)
	prop := newValidatedLightProposal(height, 1, 0, signer, committee, nil, proposerIdx)
	prevote := newValidatedPrevote(1, height, noneNilValue, signer, self, cSize)
	precommit := newValidatedPrecommit(1, height, noneNilValue, signer, self, cSize)
	for _, p := range []Proof{
		{Rule: PO, Message: prop, Evidences: []message.Msg{precommit}},
		{Rule: PVN, Message: prevote},
		{Rule: C, Message: precommit, Evidences: []message.Msg{prevote, prevote}, DistinctPrecommits: randomHighlyAggregatedPrecommits(height, r)},
	} {
		p := p
		raw, err := EncodeProof(&p)
		if err != nil {
			panic(err)
		}
		valid = append(valid, raw)
	}

	inputs := make([][]byte, 0, n)
	for len(inputs) < n {
		switch len(inputs) % 3 {
		case 0: // random bytes of random length.
			b := make([]byte, rng.Intn(600))
			rng.Read(b)
			inputs = append(inputs, b)
		case 1: // random content under a valid list header.
			b := make([]byte, 1+rng.Intn(300))
			rng.Read(b)
			inputs = append(inputs, append([]byte{0xf8, byte(len(b))}, b...))
		default: // a valid proof with a few bytes changed, or cut.
			b := append([]byte{}, valid[rng.Intn(len(valid))]...)
			for k := rng.Intn(4); k >= 0; k-- {
				b[rng.Intn(len(b))] = byte(rng.Intn(256))
			}
			if rng.Intn(4) == 0 {
				b = b[:rng.Intn(len(b))]
			}
			inputs = append(inputs, b)
		}
	}
	return inputs
}

// decodeAndVerify takes an input through every entry point: none of them may panic, whatever the input.
func decodeAndVerify(b []byte) {
	p, err := DecodeProof(b)
	if err != nil || p == nil {
		return
	}
	_ = VerifyProofSignatures(committee, p)
	_ = VerifyMisbehaviour(p, committee)
	_ = VerifyAccusation(p, committee)
	_ = VerifyInnocence(p, committee)
	_, _ = EncodeProof(p)
}

func TestDecodeProofNeverPanics(t *testing.T) {
	rng := rand.New(rand.NewSource(20261214))
	for i, b := range randomInputs(rng, 2000) {
		b := b
		require.NotPanics(t, func() { decodeAndVerify(b) }, "input %d: %x", i, b)
	}
}

func FuzzDecodeProof(f *testing.F) {
	rng := rand.New(rand.NewSource(1))
	for _, b := range randomInputs(rng, 30) {
		f.Add(b)
	}
	f.Fuzz(func(t *testing.T, b []byte) {
		decodeAndVerify(b)
	})
}

func TestPreVerifyHeights(t *testing.T) {
	const maxU = ^uint64(0)
	var (
		errRecent = errTooRecentAccusation
		errOld    = errTooOldAccusation
	)
	// range 256: the room is 192 blocks (256 - 64), the delta 10 and the current height 1000: the window of the accusation is [808, 990)
	// less the grace period at the left.
	cases := []struct {
		name                                             string
		height, current, heightRange, delta, gracePeriod uint64
		want                                             error
	}{
		{"inside", 900, 1000, 256, 10, 0, nil},
		{"just inside on the right: delta blocks old plus one", 989, 1000, 256, 10, 0, nil},
		{"exactly delta blocks old is too recent", 990, 1000, 256, 10, 0, errRecent},
		{"too recent", 995, 1000, 256, 10, 0, errRecent},
		{"the current height", 1000, 1000, 256, 10, 0, errRecent},
		{"a future height", 1100, 1000, 256, 10, 0, errRecent},
		{"a height of the maximum", maxU, 1000, 256, 10, 0, errRecent},
		{"the oldest accepted: the room old", 808, 1000, 256, 10, 0, nil},
		{"just too old: the room plus one", 807, 1000, 256, 10, 0, errOld},
		{"too old", 100, 1000, 256, 10, 0, errOld},
		{"height zero", 0, 1000, 256, 10, 0, errOld},
		{"a grace period shortens the room: oldest accepted", 858, 1000, 256, 10, 50, nil},
		{"a grace period shortens the room: too old", 857, 1000, 256, 10, 50, errOld},
		{"the grace period is the room less one: only the youngest", 989, 1000, 256, 10, 191, errOld},
		{"the grace period is the room less one: edge", 809, 1000, 256, 10, 191, errOld},
		{"the grace period is the room: refused, no wrap-around", 989, 1000, 256, 10, 192, errOld},
		{"the grace period above the room: refused, no wrap-around", 989, 1000, 256, 10, 193, errOld},
		{"the grace period is the range: refused", 900, 1000, 256, 10, 256, errOld},
		{"the grace period of the maximum: refused", 900, 1000, 256, 10, maxU, errOld},
		{"the grace period of the maximum, an old height", 1, 1000, 256, 10, maxU, errOld},
		{"the range zero", 900, 1000, 0, 10, 0, errOld},
		{"the range zero with a grace period", 900, 1000, 0, 10, 5, errOld},
		{"the range one: the room is one", 989, 1000, 1, 10, 0, errOld},
		{"the range three: the room is three", 989, 1000, 3, 10, 0, errOld},
		{"the range three, three blocks old", 997, 1000, 3, 0, 0, nil},
		{"the range of the maximum", 900, 1000, maxU, 10, 0, nil},
		{"the current height is delta + 1", 0, 11, 256, 10, 0, errRecent},
		{"the current height is delta", 0, 10, 256, 10, 0, errRecent},
		{"the current height is below delta", 0, 5, 256, 10, 0, errRecent},
		{"the current height is delta + 2", 0, 12, 256, 10, 0, nil},
		{"the current height is zero", 0, 0, 256, 10, 0, errRecent},
		{"the current height is zero, delta zero", 0, 0, 256, 0, 0, errRecent},
		{"the current height is one, delta zero", 0, 1, 256, 0, 0, errRecent},
		{"the current height is two, delta zero", 0, 2, 256, 0, 0, nil},
		{"delta zero, the previous block", 999, 1000, 256, 0, 0, nil},
		{"delta zero, the current block", 1000, 1000, 256, 0, 0, errRecent},
		{"a young chain, a grace period", 1, 100, 256, 10, 0, nil},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			got := preVerifyHeights(tc.height, tc.current, tc.heightRange, tc.delta, tc.gracePeriod)
			require.Equal(t, tc.want, got)
			// the exported function is the same check.
			require.Equal(t, tc.want, PreVerifyAccusation(tc.height, tc.current, tc.heightRange, tc.delta, tc.gracePeriod))
		})
	}

	// no unsigned wrap-around: with a grace period at or above the room nothing is accepted, whatever the heights.
	for _, grace := range []uint64{192, 193, 255, 256, 1 << 32, maxU - 1, maxU} {
		for _, h := range []uint64{0, 1, 500, 808, 900, 989} {
			require.Equal(t, errOld, preVerifyHeights(h, 1000, 256, 10, grace), "grace %d height %d", grace, h)
		}
	}
}
