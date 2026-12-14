package faults

import (
	"errors"
	"testing"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/bft"
	engineCore "go-smilo/src/blockchain/smilobft/consensus/zbft/core"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/rules"
	"go-smilo/src/blockchain/smilobft/core/types"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"
)

func newBlock(height uint64) *types.Block {
	return types.NewBlockWithHeader(newBlockHeader(height, committee))
}

func requireIs(t *testing.T, err, target error) {
	t.Helper()
	require.True(t, errors.Is(err, target), "error %v is not %v", err, target)
}

func memberSigner(i int) message.Signer { return makeSigner(keys[i]) }

func prevoteBy(i int, r int64, h uint64, v common.Hash) *message.Prevote {
	return newValidatedPrevote(r, h, v, memberSigner(i), &committee.Members[i], cSize)
}

func precommitBy(i int, r int64, h uint64, v common.Hash) *message.Precommit {
	return newValidatedPrecommit(r, h, v, memberSigner(i), &committee.Members[i], cSize)
}

func proposalBy(i int, r, vr int64, h uint64, b *types.Block) *message.Propose {
	return newValidatedProposalMessage(h, r, vr, memberSigner(i), committee, b, i)
}

// quorumPrevotes saves one prevote for each of the n first members, the store takes them one by one.
func quorumPrevotes(t *testing.T, ms *engineCore.MsgStore, n int, r int64, h uint64, v common.Hash) {
	t.Helper()
	for i := 0; i < n; i++ {
		require.NoError(t, ms.Save(prevoteBy(i, r, h, v)))
	}
}

func quorumOf() int { return int(bft.Quorum(committee.TotalVotingPower()).Int64()) }

// run runs the rules over the store at the height with the quorum of the committee.
func run(ms *engineCore.MsgStore, h uint64, opts ...Option) []*rules.Proof {
	return RunRules(ms, h, bft.Quorum(committee.TotalVotingPower()), committee, log.Root(), opts...)
}

func only(proofs []*rules.Proof, rule rules.Rule, typ rules.EventType) (out []*rules.Proof) {
	for _, p := range proofs {
		if p.Rule == rule && p.Type == typ {
			out = append(out, p)
		}
	}
	return out
}

// checkProof is the contract between the engine and the chain: the proof must pass the verifiers of consensus/zbft/rules, as it is and after
// the round trip of its RLP encoding (what the chain gets).
func checkProof(t *testing.T, p *rules.Proof) {
	t.Helper()
	check := func(p *rules.Proof) {
		t.Helper()
		require.NoError(t, rules.VerifyProofSignatures(committee, p), "signatures of the %s %s", p.Rule, p.Type)
		switch p.Type {
		case rules.Misbehaviour:
			require.True(t, rules.VerifyMisbehaviour(p, committee), "verifier refuses misbehaviour %s", p.Rule)
		case rules.Accusation:
			require.True(t, rules.VerifyAccusation(p, committee), "verifier refuses accusation %s", p.Rule)
		case rules.Innocence:
			require.True(t, rules.VerifyInnocence(p, committee), "verifier refuses innocence %s", p.Rule)
		}
	}
	check(p)
	b, err := rules.EncodeProof(p)
	require.NoError(t, err)
	decoded, err := rules.DecodeProof(b)
	require.NoError(t, err)
	check(decoded)
}

func TestGenerateOnChainProof(t *testing.T) {
	height := uint64(100)
	proposal := newValidatedLightProposal(height, 3, -1, signer, committee, nil, proposerIdx)
	precommit := newValidatedPrecommit(1, height, common.Hash{0x1}, signer, self, cSize)
	p := rules.Proof{
		OffenderIndex: proposerIdx,
		Type:          rules.Misbehaviour,
		Rule:          rules.PN,
		Message:       proposal,
		Evidences:     []message.Msg{precommit},
	}

	b, err := rules.EncodeProof(&p)
	require.NoError(t, err)
	decoded, err := rules.DecodeProof(b)
	require.NoError(t, err)
	require.Equal(t, p.Type, decoded.Type)
	require.Equal(t, p.Rule, decoded.Rule)
	require.Equal(t, p.OffenderIndex, decoded.OffenderIndex)
	require.Equal(t, p.Message.Value(), decoded.Message.Value())
	require.Equal(t, proposal.H(), decoded.Message.H())
	require.Equal(t, proposal.R(), decoded.Message.R())
	require.Equal(t, precommit.H(), decoded.Evidences[0].H())
	require.Equal(t, precommit.R(), decoded.Evidences[0].R())
}

// TestAccusationProvers is the port of the original test of the innocence proofs, over the real store.
func TestAccusationProvers(t *testing.T) {
	height := uint64(100)
	round := int64(3)
	validRound := int64(1)
	noneNilValue := common.Hash{0x1}

	t.Run("innocenceProofPO have quorum preVotes", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		proposal := newValidatedProposalMessage(height, round, validRound, signer, committee, nil, proposerIdx)
		require.NoError(t, ms.Save(proposal))
		require.NoError(t, ms.Save(aggregatedPreVote(committee.Len(), height, validRound, proposal.Value(), keys, committee)))

		accusation := &rules.Proof{OffenderIndex: proposerIdx, Type: rules.Accusation, Rule: rules.PO, Message: proposal.ToLight()}
		proof, err := InnocenceProof(ms, accusation, committee)
		require.NoError(t, err)
		require.Equal(t, rules.Innocence, proof.Type)
		require.Equal(t, rules.PO, proof.Rule)
		checkProof(t, proof)
	})

	t.Run("innocenceProofPO no quorum preVotes", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		proposal := newValidatedProposalMessage(height, round, validRound, signer, committee, nil, proposerIdx)
		require.NoError(t, ms.Save(proposal))
		require.NoError(t, ms.Save(newValidatedPrevote(validRound, height, proposal.Value(), signer, self, cSize)))

		accusation := &rules.Proof{Type: rules.Accusation, Rule: rules.PO, OffenderIndex: proposerIdx, Message: message.NewLightProposal(proposal)}
		_, err := InnocenceProof(ms, accusation, committee)
		require.Equal(t, errNoEvidenceForPO, err)
		require.True(t, errors.Is(err, ErrNoInnocence))
	})

	t.Run("innocenceProofPVN have corresponding proposal", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		proposal := newValidatedProposalMessage(height, round, -1, signer, committee, nil, proposerIdx)
		require.NoError(t, ms.Save(proposal))
		require.NoError(t, ms.Save(aggregatedPreVote(committee.Len(), height, round, proposal.Value(), keys, committee)))
		preVote := newValidatedPrevote(round, height, proposal.Value(), signer, self, cSize)

		accusation := &rules.Proof{OffenderIndex: proposerIdx, Type: rules.Accusation, Rule: rules.PVN, Message: preVote}
		proof, err := InnocenceProof(ms, accusation, committee)
		require.NoError(t, err)
		require.Equal(t, rules.Innocence, proof.Type)
		checkProof(t, proof)
	})

	t.Run("innocenceProofPVN have no corresponding proposal", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		preVote := newValidatedPrevote(round, height, noneNilValue, signer, self, cSize)
		require.NoError(t, ms.Save(preVote))

		accusation := &rules.Proof{OffenderIndex: proposerIdx, Type: rules.Accusation, Rule: rules.PVN, Message: preVote}
		_, err := InnocenceProof(ms, accusation, committee)
		require.Equal(t, errNoEvidenceForPVN, err)
	})

	t.Run("innocenceProofPVO have no quorum preVotes", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		oldProposal := newValidatedProposalMessage(height, 1, 0, signer, committee, nil, proposerIdx)
		preVote := newValidatedPrevote(1, height, oldProposal.Value(), signer, self, cSize)
		p := &rules.Proof{Type: rules.Accusation, Rule: rules.PVO, OffenderIndex: proposerIdx, Message: preVote,
			Evidences: []message.Msg{oldProposal.ToLight()}}

		_, err := InnocenceProof(ms, p, committee)
		require.Equal(t, errNoEvidenceForPVO, err)
	})

	t.Run("innocenceProofPVO have quorum preVotes", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		oldProposal := newValidatedProposalMessage(height, 1, 0, signer, committee, nil, proposerIdx)
		preVote := newValidatedPrevote(1, height, oldProposal.Value(), signer, self, cSize)
		p := &rules.Proof{Type: rules.Accusation, Rule: rules.PVO, OffenderIndex: proposerIdx, Message: preVote,
			Evidences: []message.Msg{message.NewLightProposal(oldProposal)}}
		require.NoError(t, ms.Save(aggregatedPreVote(committee.Len(), height, 0, oldProposal.Value(), keys, committee)))

		onChainProof, err := InnocenceProof(ms, p, committee)
		require.NoError(t, err)
		require.Equal(t, rules.Innocence, onChainProof.Type)
		// the accusation is not changed by the builder
		require.Len(t, p.Evidences, 1)
		checkProof(t, onChainProof)
	})

	t.Run("innocenceProofC1 have quorum preVotes", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		require.NoError(t, ms.Save(aggregatedPreVote(committee.Len(), height, round, noneNilValue, keys, committee)))
		preCommit := newValidatedPrecommit(round, height, noneNilValue, signer, self, cSize)
		require.NoError(t, ms.Save(preCommit))

		accusation := &rules.Proof{OffenderIndex: proposerIdx, Type: rules.Accusation, Rule: rules.C1, Message: preCommit}
		proof, err := InnocenceProof(ms, accusation, committee)
		require.NoError(t, err)
		require.Equal(t, rules.Innocence, proof.Type)
		checkProof(t, proof)
	})

	t.Run("innocenceProofC1 have no quorum preVotes", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		preCommit := newValidatedPrecommit(round, height, noneNilValue, signer, self, cSize)
		require.NoError(t, ms.Save(preCommit))

		accusation := &rules.Proof{OffenderIndex: proposerIdx, Type: rules.Accusation, Rule: rules.C1, Message: preCommit}
		_, err := InnocenceProof(ms, accusation, committee)
		require.Equal(t, errNoEvidenceForC1, err)
	})

	t.Run("not an accusation which can be answered", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		preCommit := newValidatedPrecommit(round, height, noneNilValue, signer, self, cSize)
		for _, p := range []*rules.Proof{
			nil,
			{Type: rules.Accusation, Rule: rules.C1}, // no message
			{Type: rules.Misbehaviour, Rule: rules.C1, Message: preCommit},                               // not an accusation
			{Type: rules.Accusation, Rule: rules.PN, Message: preCommit},                                 // no accusation of PN
			{Type: rules.Accusation, Rule: rules.C1, Message: preCommit, OffenderIndex: committee.Len()}, // offender out of the committee
			{Type: rules.Accusation, Rule: rules.C1, Message: preCommit, OffenderIndex: -1},
			{Type: rules.Accusation, Rule: rules.PO, Message: preCommit},  // wrong message type
			{Type: rules.Accusation, Rule: rules.PVO, Message: preCommit}, // PVO without the old proposal
			{Type: rules.Accusation, Rule: rules.PVN, Message: newValidatedLightProposal(1, 0, -1, signer, committee, nil, 0)},
		} {
			_, err := InnocenceProof(ms, p, committee)
			requireIs(t, err, ErrBadAccusation)
		}
		_, err := InnocenceProof(ms, &rules.Proof{Type: rules.Accusation, Rule: rules.C1, Message: preCommit}, nil)
		requireIs(t, err, ErrBadAccusation)
	})
}

// ---- the proofs of misbehaviour of the engine are accepted by the verifiers of the chain ----

func TestMisbehaviourProofsVerify(t *testing.T) {
	h := uint64(10)
	blockV, blockW := newBlock(h), newBlock(h)
	V, W := blockV.Hash(), blockW.Hash()
	q := quorumOf()

	t.Run("PN", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		require.NoError(t, ms.Save(proposalBy(0, 3, -1, h, blockV)))
		require.NoError(t, ms.Save(precommitBy(0, 1, h, W)))
		ps := only(run(ms, h), rules.PN, rules.Misbehaviour)
		require.Len(t, ps, 1)
		require.Equal(t, 0, ps[0].OffenderIndex)
		checkProof(t, ps[0])
	})

	t.Run("PO precommit for another value in the valid round", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		require.NoError(t, ms.Save(proposalBy(0, 3, 0, h, blockV)))
		require.NoError(t, ms.Save(precommitBy(0, 0, h, W)))
		ps := only(run(ms, h), rules.PO, rules.Misbehaviour)
		require.Len(t, ps, 1)
		checkProof(t, ps[0])
	})

	t.Run("PO precommit between the valid round and the round", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		require.NoError(t, ms.Save(proposalBy(0, 3, 0, h, blockV)))
		require.NoError(t, ms.Save(precommitBy(0, 1, h, V)))
		ps := only(run(ms, h), rules.PO, rules.Misbehaviour)
		require.Len(t, ps, 1)
		checkProof(t, ps[0])
	})

	t.Run("PO quorum of prevotes for another value in the valid round", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		require.NoError(t, ms.Save(proposalBy(0, 3, 0, h, blockV)))
		quorumPrevotes(t, ms, q, 0, h, W)
		ps := only(run(ms, h), rules.PO, rules.Misbehaviour)
		require.Len(t, ps, 1)
		checkProof(t, ps[0])
	})

	t.Run("PVN single precommit", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		require.NoError(t, ms.Save(proposalBy(1, 5, -1, h, blockV)))
		require.NoError(t, ms.Save(prevoteBy(0, 5, h, V)))
		require.NoError(t, ms.Save(precommitBy(0, 4, h, W)))
		ps := only(run(ms, h), rules.PVN, rules.Misbehaviour)
		require.Len(t, ps, 1)
		require.Equal(t, 0, ps[0].OffenderIndex)
		require.Len(t, ps[0].Evidences, 2)
		checkProof(t, ps[0])
	})

	t.Run("PVN distinct precommits", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		require.NoError(t, ms.Save(proposalBy(1, 5, -1, h, blockV)))
		require.NoError(t, ms.Save(prevoteBy(0, 5, h, V)))
		require.NoError(t, ms.Save(precommitBy(0, 2, h, W)))
		for r := int64(3); r < 5; r++ {
			require.NoError(t, ms.Save(precommitBy(0, r, h, cmn.NilValue)))
		}
		ps := only(run(ms, h), rules.PVN, rules.Misbehaviour)
		require.Len(t, ps, 1)
		require.Greater(t, ps[0].DistinctPrecommits.Len(), 0)
		checkProof(t, ps[0])
	})

	t.Run("PVO quorum of prevotes for another value in the valid round", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		require.NoError(t, ms.Save(proposalBy(1, 10, 5, h, blockV)))
		require.NoError(t, ms.Save(prevoteBy(0, 10, h, V)))
		quorumPrevotes(t, ms, q, 5, h, W)
		ps := only(run(ms, h), rules.PVO, rules.Misbehaviour)
		require.Len(t, ps, 1)
		require.Equal(t, 0, ps[0].OffenderIndex)
		checkProof(t, ps[0])
	})

	t.Run("PVO12 single precommit", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		require.NoError(t, ms.Save(proposalBy(1, 5, 3, h, blockV)))
		require.NoError(t, ms.Save(prevoteBy(0, 5, h, V)))
		quorumPrevotes(t, ms, q, 3, h, V)
		require.NoError(t, ms.Save(precommitBy(0, 4, h, W)))
		ps := only(run(ms, h), rules.PVO12, rules.Misbehaviour)
		require.Len(t, ps, 1)
		require.Len(t, ps[0].Evidences, 2)
		checkProof(t, ps[0])
	})

	t.Run("PVO12 distinct precommits", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		require.NoError(t, ms.Save(proposalBy(1, 10, 5, h, blockV)))
		require.NoError(t, ms.Save(prevoteBy(0, 10, h, V)))
		quorumPrevotes(t, ms, q, 5, h, V)
		require.NoError(t, ms.Save(precommitBy(0, 6, h, cmn.NilValue)))
		require.NoError(t, ms.Save(precommitBy(0, 7, h, W)))
		for r := int64(8); r < 10; r++ {
			require.NoError(t, ms.Save(precommitBy(0, r, h, cmn.NilValue)))
		}
		ps := only(run(ms, h), rules.PVO12, rules.Misbehaviour)
		require.Len(t, ps, 1)
		require.Greater(t, ps[0].DistinctPrecommits.Len(), 0)
		checkProof(t, ps[0])
	})

	t.Run("C", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		require.NoError(t, ms.Save(precommitBy(0, 2, h, V)))
		quorumPrevotes(t, ms, q, 2, h, W)
		ps := only(run(ms, h), rules.C, rules.Misbehaviour)
		require.Len(t, ps, 1)
		require.Equal(t, 0, ps[0].OffenderIndex)
		checkProof(t, ps[0])
	})
}

// ---- the accusations of the engine, and their answer ----

func TestAccusationsAreAnsweredByInnocence(t *testing.T) {
	h := uint64(10)
	blockV := newBlock(h)
	V := blockV.Hash()
	q := quorumOf()

	// answer asks the engine for the accusation of the rule against the member, then builds the innocence from the store where the
	// justifying messages are added, which must be accepted by the verifiers, and must not be possible from the store without them.
	answer := func(t *testing.T, ms *engineCore.MsgStore, rule rules.Rule, offender int, justify func(ms *engineCore.MsgStore)) {
		t.Helper()
		var acc *rules.Proof
		for _, p := range only(run(ms, h), rule, rules.Accusation) {
			if p.OffenderIndex == offender {
				acc = p
			}
		}
		require.NotNil(t, acc, "no accusation %s of member %d", rule, offender)
		checkProof(t, acc)

		_, err := InnocenceProof(ms, acc, committee)
		requireIs(t, err, ErrNoInnocence)

		justify(ms)
		inn, err := InnocenceProof(ms, acc, committee)
		require.NoError(t, err)
		require.Equal(t, rules.Innocence, inn.Type)
		require.Equal(t, acc.Rule, inn.Rule)
		require.Equal(t, acc.OffenderIndex, inn.OffenderIndex)
		checkProof(t, inn)

		// once the store justifies the message the engine makes no accusation any more
		require.Empty(t, only(run(ms, h), rule, rules.Accusation))
	}

	t.Run("PO", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		require.NoError(t, ms.Save(proposalBy(0, 3, 1, h, blockV)))
		answer(t, ms, rules.PO, 0, func(ms *engineCore.MsgStore) { quorumPrevotes(t, ms, q, 1, h, V) })
	})

	t.Run("PVN", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		require.NoError(t, ms.Save(prevoteBy(0, 5, h, V)))
		answer(t, ms, rules.PVN, 0, func(ms *engineCore.MsgStore) { require.NoError(t, ms.Save(proposalBy(1, 5, -1, h, blockV))) })
	})

	// the accuser had no proposal: the voter saw an old one, and a quorum of prevotes at its valid round justifies the prevote
	t.Run("PVN answered by an old proposal", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		require.NoError(t, ms.Save(prevoteBy(0, 5, h, V)))
		answer(t, ms, rules.PVN, 0, func(ms *engineCore.MsgStore) {
			require.NoError(t, ms.Save(proposalBy(1, 5, 2, h, blockV)))
			quorumPrevotes(t, ms, q, 2, h, V)
		})
	})

	t.Run("PVO", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		require.NoError(t, ms.Save(proposalBy(1, 5, 2, h, blockV)))
		require.NoError(t, ms.Save(prevoteBy(0, 5, h, V)))
		answer(t, ms, rules.PVO, 0, func(ms *engineCore.MsgStore) { quorumPrevotes(t, ms, q, 2, h, V) })
	})

	t.Run("C1", func(t *testing.T) {
		ms := engineCore.NewMsgStore()
		require.NoError(t, ms.Save(precommitBy(0, 2, h, V)))
		answer(t, ms, rules.C1, 0, func(ms *engineCore.MsgStore) { quorumPrevotes(t, ms, q, 2, h, V) })
	})
}

// A value which got committed is not accused.
func TestAccusationOfCommittedValueIsSkipped(t *testing.T) {
	h := uint64(10)
	blockV := newBlock(h)
	V := blockV.Hash()
	committed := WithCommitted(func(hash common.Hash, height uint64) bool { return hash == V && height == h })

	ms := engineCore.NewMsgStore()
	require.NoError(t, ms.Save(proposalBy(0, 3, 1, h, blockV))) // PO
	require.NoError(t, ms.Save(prevoteBy(1, 7, h, V)))          // PVN
	require.NoError(t, ms.Save(proposalBy(2, 9, 4, h, blockV))) // PVO of the prevote below
	require.NoError(t, ms.Save(prevoteBy(3, 9, h, V)))          // PVO
	require.NoError(t, ms.Save(precommitBy(4, 11, h, V)))       // C1

	require.NotEmpty(t, only(run(ms, h), rules.PO, rules.Accusation))
	require.NotEmpty(t, only(run(ms, h), rules.PVN, rules.Accusation))
	require.NotEmpty(t, only(run(ms, h), rules.PVO, rules.Accusation))
	require.NotEmpty(t, only(run(ms, h), rules.C1, rules.Accusation))
	require.Empty(t, run(ms, h, committed))
}

// ---- the result is deterministic ----

// busyStore has proofs of every rule at one height, from several offenders.
func busyStore(t *testing.T, h uint64) *engineCore.MsgStore {
	blockV, blockW := newBlock(h), newBlock(h)
	V, W := blockV.Hash(), blockW.Hash()
	ms := engineCore.NewMsgStore()
	save := func(m message.Msg) { require.NoError(t, ms.Save(m)) }

	save(proposalBy(0, 3, -1, h, blockV)) // PN
	save(precommitBy(0, 1, h, W))
	save(proposalBy(2, 6, 0, h, blockV)) // PO misbehaviour by precommit
	save(precommitBy(2, 0, h, W))
	save(proposalBy(3, 8, 2, h, blockW)) // PO accusation
	save(prevoteBy(1, 12, h, V))         // PVN accusation, no proposal
	save(prevoteBy(4, 12, h, V))
	save(precommitBy(1, 14, h, V)) // C1 accusations
	save(precommitBy(3, 14, h, V))
	save(proposalBy(1, 20, 17, h, blockV)) // PVO accusation and PVO12
	save(prevoteBy(0, 20, h, V))
	save(prevoteBy(4, 20, h, V))
	save(precommitBy(4, 18, h, W))
	save(precommitBy(4, 19, h, cmn.NilValue))
	quorumPrevotes(t, ms, quorumOf(), 17, h, V)
	quorumPrevotes(t, ms, quorumOf(), 30, h, W) // C misbehaviour
	save(precommitBy(0, 30, h, V))
	save(precommitBy(2, 30, h, V))
	save(proposalBy(3, 22, 19, h, blockW)) // PVO accusation
	save(prevoteBy(2, 22, h, W))
	save(proposalBy(1, 35, 30, h, blockV)) // PVO misbehaviour
	save(prevoteBy(3, 35, h, V))
	return ms
}

func summary(t *testing.T, proofs []*rules.Proof) [][]byte {
	out := make([][]byte, len(proofs))
	for i, p := range proofs {
		b, err := rules.EncodeProof(p)
		require.NoError(t, err)
		out[i] = b
	}
	return out
}

func TestRunRulesIsDeterministic(t *testing.T) {
	h := uint64(7)
	ms := busyStore(t, h)
	first := run(ms, h)
	require.Greater(t, len(first), 6, "the store must have many proofs")

	seen := map[rules.Rule]bool{}
	for _, p := range first {
		seen[p.Rule] = true
	}
	for _, r := range []rules.Rule{rules.PN, rules.PO, rules.PVN, rules.PVO, rules.PVO12, rules.C, rules.C1} {
		require.True(t, seen[r], "no proof of %s in the busy store", r)
	}

	// the order is (rule, offender, type, hash of the message)
	for i := 1; i < len(first); i++ {
		a, b := first[i-1], first[i]
		if a.Rule != b.Rule {
			require.Less(t, uint8(a.Rule), uint8(b.Rule))
			continue
		}
		if a.OffenderIndex != b.OffenderIndex {
			require.Less(t, a.OffenderIndex, b.OffenderIndex)
			continue
		}
		if a.Type != b.Type {
			require.Less(t, uint8(a.Type), uint8(b.Type))
			continue
		}
		ha, hb := a.Message.Hash(), b.Message.Hash()
		require.LessOrEqual(t, common.Hash(ha).Hex(), common.Hash(hb).Hex())
	}

	want := summary(t, first)
	for i := 0; i < 20; i++ {
		got := run(ms, h)
		require.Equal(t, want, summary(t, got), "run %d", i)
	}
}

// ---- honest messages make no proof ----

func TestNoProofForHonestMessagesOfTwoHeights(t *testing.T) {
	ms := engineCore.NewMsgStore()
	save := func(m message.Msg) { require.NoError(t, ms.Save(m)) }

	// height 1: round 0 times out (everybody precommits nil), round 1 decides a new value
	h1 := uint64(1)
	b0, b1 := newBlock(h1), newBlock(h1)
	save(proposalBy(1, 0, -1, h1, b0))
	for i := 0; i < cSize; i++ {
		save(prevoteBy(i, 0, h1, b0.Hash()))
		save(precommitBy(i, 0, h1, cmn.NilValue))
	}
	save(proposalBy(2, 1, -1, h1, b1))
	for i := 0; i < cSize; i++ {
		save(prevoteBy(i, 1, h1, b1.Hash()))
		save(precommitBy(i, 1, h1, b1.Hash()))
	}

	// height 2: round 0 times out, round 1 proposes again the value of round 0 (the valid round is 0), and decides it
	h2 := uint64(2)
	c0 := newBlock(h2)
	save(proposalBy(0, 0, -1, h2, c0))
	for i := 0; i < cSize; i++ {
		save(prevoteBy(i, 0, h2, c0.Hash()))
		save(precommitBy(i, 0, h2, cmn.NilValue))
	}
	save(proposalBy(1, 1, 0, h2, c0))
	for i := 0; i < cSize; i++ {
		save(prevoteBy(i, 1, h2, c0.Hash()))
		save(precommitBy(i, 1, h2, c0.Hash()))
	}

	// height 3: one round, the quorum only
	h3 := uint64(3)
	d0 := newBlock(h3)
	save(proposalBy(3, 0, -1, h3, d0))
	for i := 0; i < quorumOf(); i++ {
		save(prevoteBy(i, 0, h3, d0.Hash()))
		save(precommitBy(i, 0, h3, d0.Hash()))
	}

	for _, h := range []uint64{h1, h2, h3, 4} {
		require.Empty(t, run(ms, h), "height %d", h)
	}
}

// ---- other behaviours of the original which the port keeps or fixes ----

// A prevote is valid if one of the proposals of the round for its value justifies it: the proposer may equivocate (a new proposal and an old
// one for the same value), the voter cannot be punished for the one it did not see. The original code appended only non-nil results and then
// looked for a nil one among them, so that a justified prevote still got the proof of the other proposal.
func TestPrevoteJustifiedByOneOfTheProposalsHasNoProof(t *testing.T) {
	h := uint64(10)
	blockV, blockW := newBlock(h), newBlock(h)
	V, W := blockV.Hash(), blockW.Hash()
	q := quorumOf()

	ms := engineCore.NewMsgStore()
	save := func(m message.Msg) { require.NoError(t, ms.Save(m)) }
	save(proposalBy(1, 5, -1, h, blockV)) // new
	save(proposalBy(1, 5, 3, h, blockV))  // old, valid round 3
	quorumPrevotes(t, ms, q, 3, h, V)
	save(prevoteBy(0, 5, h, V))
	save(precommitBy(0, 3, h, W))
	save(precommitBy(0, 4, h, cmn.NilValue))

	fd := &ruleEngine{msgStore: ms, logger: log.Root()}
	quorum := bft.Quorum(committee.TotalVotingPower())

	// the new proposal alone: a misbehaviour PVN of member 0
	only1 := engineCore.NewMsgStore()
	require.NoError(t, only1.Save(proposalBy(1, 5, -1, h, blockV)))
	require.NoError(t, only1.Save(prevoteBy(0, 5, h, V)))
	require.NoError(t, only1.Save(precommitBy(0, 3, h, W)))
	require.NoError(t, only1.Save(precommitBy(0, 4, h, cmn.NilValue)))
	alone := (&ruleEngine{msgStore: only1, logger: log.Root()}).prevotesAccountabilityCheck(h, quorum, committee)
	require.Len(t, only(alone, rules.PVN, rules.Misbehaviour), 1)

	// with the old proposal which justifies the prevote: no proof against member 0
	for _, p := range fd.prevotesAccountabilityCheck(h, quorum, committee) {
		require.NotEqual(t, 0, p.OffenderIndex, "proof rule %d type %d against the member justified by the old proposal", uint8(p.Rule), uint8(p.Type))
	}
}

// An equivocated proposal is skipped by the rules of proposals.
func TestEquivocatedProposalsAreSkipped(t *testing.T) {
	h := uint64(10)
	blockV, blockW := newBlock(h), newBlock(h)
	ms := engineCore.NewMsgStore()
	require.NoError(t, ms.Save(proposalBy(0, 3, -1, h, blockV)))
	require.NoError(t, ms.Save(proposalBy(0, 3, -1, h, blockW)))
	require.NoError(t, ms.Save(precommitBy(0, 1, h, blockV.Hash())))
	require.Empty(t, only(run(ms, h), rules.PN, rules.Misbehaviour))
}

// Two proposers in one round (a lottery of proposers) are judged apart: no rule assumes one proposer for the round (the lottery of ZBFT).
func TestTwoProposersInOneRound(t *testing.T) {
	h := uint64(10)
	blockV, blockW := newBlock(h), newBlock(h)
	ms := engineCore.NewMsgStore()
	require.NoError(t, ms.Save(proposalBy(0, 3, -1, h, blockV)))
	require.NoError(t, ms.Save(proposalBy(1, 3, -1, h, blockW)))
	require.NoError(t, ms.Save(precommitBy(0, 1, h, blockV.Hash())))
	ps := only(run(ms, h), rules.PN, rules.Misbehaviour)
	require.Len(t, ps, 1)
	require.Equal(t, 0, ps[0].OffenderIndex)
	checkProof(t, ps[0])
}

func TestRunRulesEmptyStoreAndNilLogger(t *testing.T) {
	ms := engineCore.NewMsgStore()
	require.Empty(t, RunRules(ms, 5, bft.Quorum(committee.TotalVotingPower()), committee, nil))
}

// The accused node answers from the statement of its own vote: the accusation of a PVO is not at hand, and the old proposal which
// justifies the prevote is found in the store.
func TestPVOInnocenceWithoutTheEvidenceOfTheAccusation(t *testing.T) {
	h := uint64(10)
	blockV := newBlock(h)
	V := blockV.Hash()
	ms := engineCore.NewMsgStore()
	require.NoError(t, ms.Save(proposalBy(1, 5, 2, h, blockV)))
	own := prevoteBy(0, 5, h, V)
	require.NoError(t, ms.Save(own))
	acc := &rules.Proof{Type: rules.Accusation, Rule: rules.PVO, Message: own, OffenderIndex: 0}

	_, err := InnocenceProof(ms, acc, committee)
	requireIs(t, err, ErrNoInnocence)
	quorumPrevotes(t, ms, quorumOf(), 2, h, V)
	inn, err := InnocenceProof(ms, acc, committee)
	require.NoError(t, err)
	checkProof(t, inn)
	// a proposal for another value does not do
	ms2 := engineCore.NewMsgStore()
	require.NoError(t, ms2.Save(proposalBy(1, 5, 2, h, newBlock(h+1))))
	quorumPrevotes(t, ms2, quorumOf(), 2, h, V)
	_, err = InnocenceProof(ms2, acc, committee)
	requireIs(t, err, ErrNoInnocence)
}

// A PVO accusation is made with a proposal signed by any member (the chain does not know the proposer of a round): the voter which saw a
// new proposal of the round answers it with that proposal.
func TestPVOAccusationIsAnsweredByTheNewProposalTheVoterSaw(t *testing.T) {
	h := uint64(10)
	blockV := newBlock(h)
	V := blockV.Hash()
	own := prevoteBy(0, 5, h, V)
	fake := proposalBy(2, 5, 2, h, blockV) // an old proposal of the round, signed by another member
	acc := &rules.Proof{Type: rules.Accusation, Rule: rules.PVO, Message: own, OffenderIndex: 0, Evidences: []message.Msg{message.NewLightProposal(fake)}}
	checkProof(t, acc)

	ms := engineCore.NewMsgStore()
	require.NoError(t, ms.Save(own))
	_, err := InnocenceProof(ms, acc, committee)
	requireIs(t, err, ErrNoInnocence)
	require.NoError(t, ms.Save(proposalBy(1, 5, -1, h, blockV)))
	inn, err := InnocenceProof(ms, acc, committee)
	require.NoError(t, err)
	checkProof(t, inn)
	require.Len(t, inn.Evidences, 1)
	require.Equal(t, int64(-1), inn.Evidences[0].(*message.LightProposal).ValidRound())
}
