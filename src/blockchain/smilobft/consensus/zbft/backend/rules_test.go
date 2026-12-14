package backend

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/rules"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

func prevoteAt(sb *Backend, h uint64, r int64, v byte) *message.Prevote {
	committee := sb.blockchain.CurrentBlock().Epoch.Committee
	bk, _ := blst.RandKey()
	return message.NewPrevote(r, h, common.Hash{v}, func(x common.Hash) blst.Signature { return bk.Sign(x[:]) }, &committee.Members[0], committee.Len())
}

// The node keeps messages for the rules only on a chain which enforces them, only of the range of heights, and a round has its limit.
func TestRecordForRulesIsGatedAndBounded(t *testing.T) {
	chain, sb := newBlockChain(4)
	defer chain.Stop()
	sb.zbft = &params.ZBFTConfig{TermLength: 100, SlashRuleBps: 500, UnbondingPeriod: 1000, EpochPeriod: 30, TermFreeze: 60}
	require.Equal(t, uint64(0), sb.MsgStore.FirstHeightBuffered())
	count := func(h uint64) int {
		return len(sb.MsgStore.GetPrevotes(h, func(*message.Prevote) bool { return true }))
	}

	m := prevoteAt(sb, 5, 0, 1)
	sb.recordForRules(m) // the rules are off
	require.Equal(t, 0, count(5))

	sb.rules.Store(true)
	sb.MsgStore.SetRoundLimit(2)
	sb.recordForRules(m)
	sb.recordForRules(m) // the same message again: once
	require.Equal(t, 1, count(5))
	sb.recordForRules(prevoteAt(sb, 5, 0, 2))
	sb.recordForRules(prevoteAt(sb, 5, 0, 3)) // the round is full
	require.Equal(t, 2, count(5))
	sb.recordForRules(prevoteAt(sb, 5, 1, 3)) // another round
	require.Equal(t, 3, count(5))

	// a nil message and a message of a round the store can not hold are not kept (the store panics on them)
	sb.recordForRules(nil)
	sb.recordForRules(prevoteAt(sb, 6, 100000, 1))
	require.Equal(t, 0, count(6))
}

// A proof is sent once for what it accuses; a send which failed is tried again.
func TestRuleSendsAreClaimedOnce(t *testing.T) {
	_, sb := newBlockChain(1)
	k1, k2 := [32]byte{1}, [32]byte{2}
	require.True(t, sb.claimRule(k1))
	require.False(t, sb.claimRule(k1))
	require.True(t, sb.claimRule(k2))
	sb.releaseRule(k1)
	require.True(t, sb.claimRule(k1), "released after a failed send")
	for i := 0; i < maxRuleSent+10; i++ {
		sb.claimRule([32]byte{byte(i), byte(i >> 8), 9})
	}
	require.LessOrEqual(t, len(sb.ruleSent), maxRuleSent, "what was sent is bounded")
}

// An answer is sent once per accusation, sent again when the accusation is still open some blocks later (the transaction was dropped), and
// the same message accused again (another report block) is answered again.
func TestInnocenceAnswerIsResentAndAnsweredAgain(t *testing.T) {
	_, sb := newBlockChain(1)
	k := [32]byte{1}
	require.True(t, sb.claimAnswer(k, 100))
	require.False(t, sb.claimAnswer(k, 100), "sent")
	require.False(t, sb.claimAnswer(k, 100+answerResend-1), "still waiting for it to be mined")
	require.True(t, sb.claimAnswer(k, 100+answerResend), "still open: again")
	sb.releaseAnswer(k)
	require.True(t, sb.claimAnswer(k, 100+answerResend), "a failed send is tried at once")
	// a second accusation of the same statement has another key (the block of its report): see answerAccusations
	k2 := [32]byte{2}
	require.True(t, sb.claimAnswer(k2, 100))
	for i := 0; i < maxRuleSent+5; i++ {
		sb.claimAnswer([32]byte{byte(i), byte(i >> 8), 7}, 1)
	}
	require.LessOrEqual(t, len(sb.answerSent), maxRuleSent)
}

// The store keeps the heights which can be accused and answered; a chain without the rules keeps what the activity proof needs.
func TestKeepHeights(t *testing.T) {
	_, sb := newBlockChain(1)
	require.Equal(t, uint64(proofKeepHeights), sb.keepHeights())
	sb.zbft = &params.ZBFTConfig{TermLength: 100, SlashRuleBps: 500, UnbondingPeriod: 1000, EpochPeriod: 30, TermFreeze: 60}
	require.Equal(t, uint64(proofKeepHeights), sb.keepHeights(), "the rules are not on in this backend")
	sb.rules.Store(true)
	require.Equal(t, uint64(128+120), sb.keepHeights(), "the range and the window")
	sb.zbft.AccountabilityRange, sb.zbft.InnocenceWindow = 200, 50
	require.Equal(t, uint64(250), sb.keepHeights())
}

// The accused node answers with its own vote: the store holds the vote (and the aggregates of others which have it in), and the statement
// of the accusation finds the vote of the fewest signers which has the accused in it, not the aggregate of the accuser.
func TestFindStatementFindsTheVoteOfTheAccused(t *testing.T) {
	chain, sb := newBlockChain(4)
	defer chain.Stop()
	committee := sb.blockchain.CurrentBlock().Epoch.Committee
	keys := make([]blst.SecretKey, 2)
	votes := make([]message.Vote, 2)
	for i := range keys {
		keys[i], _ = blst.RandKey()
		k := keys[i]
		votes[i] = message.NewPrevote(2, 9, common.Hash{7}, func(x common.Hash) blst.Signature { return k.Sign(x[:]) }, &committee.Members[i], committee.Len())
	}
	aggregate := message.AggregatePrevotesSingle(votes)
	statement := rules.Statement(votes[0])
	require.Equal(t, statement, rules.Statement(aggregate))
	require.NotEqual(t, votes[0].Hash(), aggregate.Hash())

	require.Nil(t, sb.findStatement(9, statement, 0), "nothing in the store")
	require.NoError(t, sb.MsgStore.Save(aggregate))
	got := sb.findStatement(9, statement, 0)
	require.NotNil(t, got, "an aggregate which has the accused in it carries the statement")
	require.NoError(t, sb.MsgStore.Save(votes[0]))
	got = sb.findStatement(9, statement, 0)
	require.Equal(t, votes[0].Hash(), got.Hash(), "the vote of the accused, the smaller message")
	require.Nil(t, sb.findStatement(9, statement, 3), "a member which did not sign it")
	require.Nil(t, sb.findStatement(9, rules.Statement(message.NewPrevote(3, 9, common.Hash{7}, func(x common.Hash) blst.Signature { return keys[0].Sign(x[:]) }, &committee.Members[0], committee.Len())), 0), "another round")
	require.Nil(t, sb.findStatement(10, statement, 0), "another height")
}
