package core

import (
	"go-smilo/src/blockchain/smilobft/cmn"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/core/types"

	"github.com/ethereum/go-ethereum/common"
)

var NilValue = common.Hash{}

type committeeProviderHelper struct {
	committee *types.Committee
}

func (cp *committeeProviderHelper) CommitteeByHeight(_ uint64) (*types.Committee, error) {
	return cp.committee, nil
}

func TestMsgStore(t *testing.T) {
	height := uint64(100)
	round := int64(0)

	cSize := 5
	proposerIdx := 0
	committee, keys := GenerateCommittee(cSize)
	proposer := committee.Members[proposerIdx].Address
	proposerKey := keys[proposer].consensus
	cp := &committeeProviderHelper{committee: committee}

	indexBob := 1
	addrBob := committee.Members[indexBob].Address
	keyBob := keys[addrBob].consensus
	notNilValue := common.Hash{0x1}

	t.Run("query msg store when msg store is empty", func(t *testing.T) {
		ms := NewMsgStore()
		ms.SetCommitteeProvider(cp)

		proposals := ms.GetProposals(height, func(_ *message.Propose) bool {
			return true
		})
		assert.Equal(t, 0, len(proposals))
	})

	t.Run("save equivocation msgs in msg store", func(t *testing.T) {
		ms := NewMsgStore()
		ms.SetCommitteeProvider(cp)
		preVoteNil := message.NewPrevote(round, height, cmn.NilValue, makeSigner(proposerKey), &committee.Members[proposerIdx], cSize)
		ms.Save(preVoteNil)

		preVoteNoneNil := message.NewPrevote(round, height, notNilValue, makeSigner(proposerKey), &committee.Members[proposerIdx], cSize)
		ms.Save(preVoteNoneNil)
		// check equivocated msg is also stored at msg store.
		votes := ms.GetPrevotes(height, func(m *message.Prevote) bool {
			return m.R() == round && m.Signers().Contains(proposerIdx)
		})
		assert.Equal(t, 2, len(votes))
		assert.Equal(t, 1, votes[0].Signers().Len())
		require.Equal(t, common.Big1, ms.PrevotesPowerFor(height, round, cmn.NilValue))
		require.Equal(t, common.Big1, ms.PrevotesPowerFor(height, round, notNilValue))
	})

	t.Run("Save aggregated votes in msg store", func(t *testing.T) {
		ms := NewMsgStore()
		ms.SetCommitteeProvider(cp)
		var prevotes []message.Vote
		for _, member := range committee.Members {
			m := member
			preVoteNil := message.NewPrevote(round, height, cmn.NilValue, makeSigner(keys[member.Address].consensus), &m, cSize)
			prevotes = append(prevotes, preVoteNil)
		}

		aggVote := message.AggregatePrevotesSingle(prevotes)
		ms.Save(aggVote)

		// for every account, they have the prevote saved.
		for i, member := range committee.Members {
			m := member
			votes := ms.GetPrevotes(height, func(msg *message.Prevote) bool {
				return msg.R() == round && msg.Value() == cmn.NilValue && msg.Signers().Contains(int(m.Index))
			})
			require.Equal(t, 1, len(votes))
			require.Equal(t, true, votes[0].Signers().Contains(i))
		}

		// query for the target aggregated prevote, only 1 prevote is returned.
		votes := ms.GetPrevotes(height, func(m *message.Prevote) bool {
			return m.R() == round && m.Value() == cmn.NilValue
		})

		require.Equal(t, 1, len(votes))
		require.Equal(t, cmn.Big5, ms.PrevotesPowerFor(height, round, cmn.NilValue))
	})

	t.Run("query a presented preVote from msg store", func(t *testing.T) {
		ms := NewMsgStore()
		ms.SetCommitteeProvider(cp)
		preVote := message.NewPrevote(round, height, cmn.NilValue, makeSigner(proposerKey), &committee.Members[proposerIdx], cSize)
		ms.Save(preVote)

		votes := ms.GetPrevotes(height, func(m *message.Prevote) bool {
			return m.R() == round && m.Value() == cmn.NilValue && m.Signers().Contains(proposerIdx)
		})

		assert.Equal(t, 1, len(votes))
		assert.Equal(t, message.PrevoteCode, votes[0].Code())
		assert.Equal(t, height, votes[0].H())
		assert.Equal(t, round, votes[0].R())
		assert.Equal(t, 1, votes[0].Signers().Len())
		assert.Equal(t, true, votes[0].Signers().Contains(proposerIdx))
		assert.Equal(t, cmn.NilValue, votes[0].Value())
	})

	t.Run("query multiple presented preVote from msg store", func(t *testing.T) {
		ms := NewMsgStore()
		ms.SetCommitteeProvider(cp)
		preVoteNil := message.NewPrevote(round, height, cmn.NilValue, makeSigner(proposerKey), &committee.Members[proposerIdx], cSize)
		ms.Save(preVoteNil)

		preVoteNoneNil := message.NewPrevote(round, height, notNilValue, makeSigner(keyBob), &committee.Members[1], cSize)
		ms.Save(preVoteNoneNil)

		votes := ms.GetPrevotes(height, func(m *message.Prevote) bool {
			return m.R() == round
		})

		assert.Equal(t, 2, len(votes))
		assert.Equal(t, message.PrevoteCode, votes[0].Code())
		assert.Equal(t, message.PrevoteCode, votes[1].Code())
		assert.Equal(t, height, votes[0].H())
		assert.Equal(t, round, votes[0].R())
		assert.Equal(t, height, votes[1].H())
		assert.Equal(t, round, votes[1].R())
		assert.Equal(t, 1, votes[0].Signers().Len())
		assert.Equal(t, 1, votes[1].Signers().Len())
	})

	t.Run("delete msgs at a specific height", func(t *testing.T) {
		ms := NewMsgStore()
		ms.SetCommitteeProvider(cp)
		preVoteNil := message.NewPrevote(round, height, cmn.NilValue, makeSigner(proposerKey), &committee.Members[proposerIdx], cSize)
		ms.Save(preVoteNil)
		preVoteNoneNil := message.NewPrevote(round, height, notNilValue, makeSigner(keyBob), &committee.Members[1], cSize)
		ms.Save(preVoteNoneNil)
		ms.DeleteOlds(height + 1)
		prevotes := ms.GetPrevotes(height, func(m *message.Prevote) bool {
			return true
		})
		assert.Equal(t, 0, len(prevotes))
		require.Equal(t, uint64(0), ms.PrevotesPowerFor(height, round, cmn.NilValue).Uint64())
	})

	t.Run("get equivocated votes", func(t *testing.T) {
		ms := NewMsgStore()
		ms.SetCommitteeProvider(cp)
		preVoteNil := message.NewPrevote(round, height, cmn.NilValue, makeSigner(proposerKey), &committee.Members[proposerIdx], cSize)
		ms.Save(preVoteNil)

		preVoteNoneNil := message.NewPrevote(round, height, notNilValue, makeSigner(proposerKey), &committee.Members[proposerIdx], cSize)
		ms.Save(preVoteNoneNil)

		v := common.Hash{0x23}
		votes := ms.GetPrevotes(height, func(m *message.Prevote) bool {
			return m.R() == round && m.Signers().Contains(proposerIdx) && m.Value() != v
		})
		assert.Equal(t, 2, len(votes))
		assert.Equal(t, height, votes[0].H())
		assert.Equal(t, height, votes[1].H())
		assert.Equal(t, round, votes[0].R())
		assert.Equal(t, round, votes[1].R())
		assert.Equal(t, message.PrevoteCode, votes[0].Code())
		assert.Equal(t, message.PrevoteCode, votes[1].Code())
		assert.NotEqual(t, v, votes[0].Value())
		assert.NotEqual(t, v, votes[1].Value())
		assert.Equal(t, 1, votes[0].Signers().Len())
		assert.Equal(t, 1, votes[1].Signers().Len())
	})
	t.Run("SearchQuorum correctly detects quorum of prevotes", func(t *testing.T) {
		ms := NewMsgStore()
		ms.SetCommitteeProvider(cp)
		preVoteNil := message.NewPrevote(round, height, cmn.NilValue, makeSigner(proposerKey), &committee.Members[proposerIdx], cSize)
		ms.Save(preVoteNil)

		require.Equal(t, 0, len(ms.SearchQuorum(height, round, cmn.NilValue, common.Big1)))

		preVoteNotNil := message.NewPrevote(round, height, notNilValue, makeSigner(proposerKey), &committee.Members[proposerIdx], cSize)
		ms.Save(preVoteNotNil)

		require.Equal(t, 1, len(ms.SearchQuorum(height, round, cmn.NilValue, common.Big1)))
		require.Equal(t, preVoteNotNil.Hash(), ms.SearchQuorum(height, round, cmn.NilValue, common.Big1)[0].Hash())

		preVoteNotNil = message.NewPrevote(round, height, notNilValue, makeSigner(keyBob), &committee.Members[indexBob], cSize)
		ms.Save(preVoteNotNil)

		require.Equal(t, 2, len(ms.SearchQuorum(height, round, cmn.NilValue, common.Big1)))
		require.Equal(t, 2, len(ms.SearchQuorum(height, round, cmn.NilValue, common.Big2)))
		require.Equal(t, 0, len(ms.SearchQuorum(height, round, cmn.NilValue, common.Big3)))

		require.Equal(t, 1, len(ms.SearchQuorum(height, round, notNilValue, common.Big1)))
		require.Equal(t, 0, len(ms.SearchQuorum(height, round, notNilValue, common.Big2)))
	})
}

func TestMsgStoreRoundLimitAndSkip(t *testing.T) {
	ms := NewMsgStore()
	ms.SetRoundLimit(3)
	committee, keys := GenerateCommittee(4)
	member := &committee.Members[0]
	key := keys[member.Address].consensus
	var saved []message.Msg
	for i := 0; i < 4; i++ {
		saved = append(saved, message.NewPrevote(0, 7, common.Hash{byte(i + 1)}, makeSigner(key), member, committee.Len()))
	}
	all := func(*message.Prevote) bool { return true }
	require.NoError(t, ms.Save(saved[0]))
	require.NoError(t, ms.Save(saved[0]), "a message seen before is skipped")
	require.Len(t, ms.GetPrevotes(7, all), 1)
	require.NoError(t, ms.Save(saved[1]))
	require.NoError(t, ms.Save(saved[2]))
	require.Equal(t, ErrRoundFull, ms.Save(saved[3]), "the round has the messages it keeps")
	require.Len(t, ms.GetPrevotes(7, all), 3)
	// another round has its own room; a store without a limit keeps all, as before
	other := message.NewPrevote(1, 7, common.Hash{9}, makeSigner(key), member, committee.Len())
	require.NoError(t, ms.Save(other))
	plain := NewMsgStore()
	for _, m := range saved {
		require.NoError(t, plain.Save(m))
	}
	require.NoError(t, plain.Save(saved[0]))
	require.Len(t, plain.GetPrevotes(7, all), 5, "no limit: nothing is skipped")
}
