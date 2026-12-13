package message

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"

	"github.com/ethereum/go-ethereum/common"
)

func TestMapReset(t *testing.T) {
	messages := NewMap()
	messages.GetOrCreate(0).AddPrevote(NewPrevote(1, 2, common.Hash{}, defaultSigner, testCommitteeMember, 1))
	messages.GetOrCreate(1).AddPrecommit(NewPrecommit(1, 2, common.Hash{}, defaultSigner, testCommitteeMember, 1))
	messages.Reset()
	require.Equal(t, 0, len(messages.All()))
}

func TestGetOrCreate(t *testing.T) {
	messages := NewMap()
	rm0 := messages.GetOrCreate(0)
	rm1 := messages.GetOrCreate(1)
	rm1.AddPrevote(NewPrevote(1, 2, common.Hash{}, defaultSigner, testCommitteeMember, 1))
	require.Equal(t, rm0, messages.GetOrCreate(0))
	require.Equal(t, rm1, messages.GetOrCreate(1))
}

func TestGetMessages(t *testing.T) {
	messages := NewMap()

	rm0 := messages.GetOrCreate(0)
	rm1 := messages.GetOrCreate(1)
	// let round jump happens.
	rm2 := messages.GetOrCreate(4)

	require.Equal(t, 3, len(messages.internal))
	require.Equal(t, 0, len(messages.All()))

	prevoteHash := common.HexToHash("prevoteHash")
	precommitHash := common.HexToHash("precommitHash")
	block := types.NewBlockWithHeader(&types.Header{Number: common.Big1})

	proposal := NewPropose(1, 2, -1, block, defaultSigner, testCommitteeMember)
	prevote := NewPrevote(1, 2, prevoteHash, defaultSigner, testCommitteeMember, 1)
	precommit := NewPrecommit(1, 2, precommitHash, defaultSigner, testCommitteeMember, 1)

	rm0.SetProposal(proposal, false)
	rm0.AddPrevote(prevote)
	rm0.AddPrecommit(precommit)

	rm1.SetProposal(proposal, false)
	rm1.AddPrevote(prevote)
	rm1.AddPrecommit(precommit)

	rm2.SetProposal(proposal, false)
	rm2.AddPrevote(prevote)
	rm2.AddPrecommit(precommit)

	allMessages := messages.All()
	require.Equal(t, 9, len(allMessages))

	for _, m := range allMessages {
		switch m.Code() {
		case ProposalCode:
			r := bytes.Compare(proposal.Payload(), m.Payload())
			require.Equal(t, 0, r)
		case PrevoteCode:
			r := bytes.Compare(prevote.Payload(), m.Payload())
			require.Equal(t, 0, r)
		case PrecommitCode:
			r := bytes.Compare(precommit.Payload(), m.Payload())
			require.Equal(t, 0, r)
		}
	}
}

// A round can hold several proposals (the winners of a lottery): by the hash of the block, with their own verified flag; the
// primary one is what the single-proposal code reads; a signer has one proposal in a round.
func TestRoundMessagesSeveralProposals(t *testing.T) {
	rm := NewRoundMessages()
	blockA := types.NewBlockWithHeader(&types.Header{Number: common.Big1, Extra: []byte("a")})
	blockB := types.NewBlockWithHeader(&types.Header{Number: common.Big1, Extra: []byte("b")})
	blockC := types.NewBlockWithHeader(&types.Header{Number: common.Big1, Extra: []byte("c")})
	a := NewPropose(1, 2, -1, blockA, defaultSigner, testCommitteeMember)
	b := NewPropose(1, 2, -1, blockB, defaultSigner, testCommitteeMember)
	require.Nil(t, rm.Proposal())
	require.Empty(t, rm.Proposals())

	require.True(t, rm.AddProposal(a, false))
	require.Equal(t, a, rm.Proposal(), "the first one is the primary")
	require.False(t, rm.IsProposalVerified())
	// the same signer (the test signer is one) has another block: refused, the first is the only one considered
	require.False(t, rm.AddProposal(b, true))
	require.Len(t, rm.Proposals(), 1)
	require.Nil(t, rm.ProposalFor(blockB.Hash()))
	// the same block again is stored again: the verified flag is the new one
	require.True(t, rm.AddProposal(a, true))
	require.True(t, rm.IsProposalVerifiedFor(blockA.Hash()))
	require.False(t, rm.IsProposalVerifiedFor(blockC.Hash()), "unknown block is not verified")
	// the old API sets the primary one and keeps the others
	rm.SetProposal(b, true)
	require.Equal(t, b, rm.Proposal())
	require.Len(t, rm.Proposals(), 2)
	require.Equal(t, a, rm.ProposalFor(blockA.Hash()))
	require.True(t, rm.IsProposalVerifiedFor(blockB.Hash()))
	// every proposal is in the messages of the round, once
	count := 0
	for _, m := range rm.AllMessages() {
		if _, ok := m.(*Propose); ok {
			count++
		}
	}
	require.Equal(t, 2, count)
}
