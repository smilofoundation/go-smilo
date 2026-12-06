package backend

import (
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/events"
)

// Tests of go-smilo for the aggregator (the ones of Autonity do not cover them).

// One bad signature in a batch: the others are not lost, the sender of the bad one gets the error (the p2p layer then
// suspends it) and what it sent before is ignored from then on.
func TestProcessBatchesFindsTheInvalidSignature(t *testing.T) {
	ctrl, a, backendMock, _, _ := setupTestAggregator(t)
	defer ctrl.Finish()
	backendMock.EXPECT().Address().Return(testAddress).AnyTimes()

	mc := fromCommittee(committee)
	h, r := uint64(5), int64(1)
	value := common.HexToHash("0x1234")
	a.signerSetCache.markCommittee(h, mockCommittee(mc).ToCommittee())

	var batch []events.UnverifiedMessageEvent
	var errChs []chan error
	for i := 0; i < 5; i++ {
		signer := i
		if i == 3 {
			signer = 0 // member 3's vote carries the signature of member 0
		}
		errCh := make(chan error, 1)
		errChs = append(errChs, errCh)
		vote := message.NewPrevote(r, h, value, mc[signer].Sign, &mc[i].CommitteeMember, csize)
		batch = append(batch, events.UnverifiedMessageEvent{Message: vote, ErrCh: errCh, Sender: common.Address{byte(i + 1)}})
	}
	// the aggregator knows another message of the sender of the bad one
	other := message.NewPrevote(r, h, common.HexToHash("0x99"), mc[3].Sign, &mc[3].CommitteeMember, csize)
	a.messagesFrom[common.Address{4}] = []common.Hash{other.Hash()}

	a.processBatches([][]events.UnverifiedMessageEvent{batch}, currentHeightEventBuilder)

	covered := map[int]bool{}
	for len(a.internalCoreCh) > 0 {
		ev := <-a.internalCoreCh
		for index := range ev.Message().(message.Vote).Signers().Powers() {
			covered[index] = true
		}
	}
	require.Equal(t, map[int]bool{0: true, 1: true, 2: true, 4: true}, covered, "the valid votes, and only them")
	for i, errCh := range errChs {
		if i == 3 {
			require.Len(t, errCh, 1)
			require.Equal(t, message.ErrBadSignature, <-errCh)
			continue
		}
		require.Len(t, errCh, 0, "validator %d was told of an error", i)
	}
	require.True(t, a.toSkip(other), "the earlier message of the sender of an invalid vote is ignored")
}

// What the aggregator keeps has to leave it (Autonity 0.14.1: the maps of heights and rounds grew for ever): the cleanup
// drops the heights the core has passed.
func TestAggregatorCleanUpDropsThePassedHeights(t *testing.T) {
	ctrl, a, _, _, _ := setupTestAggregator(t)
	defer ctrl.Finish()

	mc := fromCommittee(committee)
	value := common.HexToHash("0x1234")
	for _, h := range []uint64{4, 5, 6} {
		vote := message.NewPrevote(0, h, value, mc[0].Sign, &mc[0].CommitteeMember, csize)
		a.signerSetCache.markCommittee(h, mockCommittee(mc).ToCommittee())
		a.saveMessage(events.UnverifiedMessageEvent{Message: vote, Sender: common.Address{1}, Posted: time.Now()})
	}
	require.Len(t, a.messages, 3)

	a.cleanUp(5)

	require.NotContains(t, a.messages, uint64(4), "the passed height is still in the aggregator")
	require.Contains(t, a.messages, uint64(5))
	require.Contains(t, a.messages, uint64(6))
	_ = big.NewInt
}
