package backend

import (
	"context"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/cmn/fixsizecache"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/interfaces"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/events"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
)

// Tests of the aggregator of Autonity 0.14.0 (upstream left them as a TODO): the votes of a round are verified in
// batches with one aggregate verification and handed to the core as aggregates; an invalid signature is found and
// its sender is told, and what the aggregator does not need to verify it skips.

type aggregatorEnv struct {
	a         *aggregator
	backend   *interfaces.MockBackend
	core      *interfaces.MockCore
	committee types.Committee
	keys      []blst.SecretKey
	posted    chan interface{}
}

func newAggregatorEnv(t *testing.T, size int, inCore []message.Msg) *aggregatorEnv {
	t.Helper()
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)

	header, keys := headerAndBlsKeys(size)
	env := &aggregatorEnv{committee: header.Committee, keys: keys, posted: make(chan interface{}, 64)}
	env.backend = interfaces.NewMockBackend(ctrl)
	env.backend.EXPECT().Post(gomock.Any()).Do(func(ev interface{}) { env.posted <- ev }).AnyTimes()
	env.core = interfaces.NewMockCore(ctrl)
	env.core.EXPECT().CurrentHeightMessages().Return(inCore).AnyTimes()
	env.a = newAggregator(env.backend, env.core, log.Root(), fixsizecache.New(499, 10, fixsizecache.HashKey))
	return env
}

// prevote is the prevote of member `member` for the value, signed by the key of `signer` (the same, unless a test
// wants an invalid signature).
func (e *aggregatorEnv) prevote(member, signer int, value common.Hash) *message.Prevote {
	return e.prevoteAt(5, 1, member, signer, value)
}

func (e *aggregatorEnv) prevoteAt(height uint64, round int64, member, signer int, value common.Hash) *message.Prevote {
	return message.NewPrevote(round, height, value, makeSigner(e.keys[signer]), &e.committee[member], len(e.committee))
}

func (e *aggregatorEnv) event(msg message.Msg, sender byte) (events.UnverifiedMessageEvent, chan error) {
	errCh := make(chan error, 1)
	return events.UnverifiedMessageEvent{Message: msg, ErrCh: errCh, Sender: common.Address{sender}}, errCh
}

// signersPosted collects the members covered by the messages posted to the core (until nothing comes for a while).
func (e *aggregatorEnv) signersPosted() map[int]bool {
	covered := map[int]bool{}
	for {
		select {
		case ev := <-e.posted:
			event, ok := ev.(events.MessageEvent)
			if !ok {
				continue
			}
			for index := range event.Message.(message.Vote).Signers().Powers() {
				covered[index] = true
			}
		case <-time.After(300 * time.Millisecond):
			return covered
		}
	}
}

func TestProcessBatchesSendsTheVerifiedVotesAsAggregates(t *testing.T) {
	env := newAggregatorEnv(t, 4, nil)
	value := common.HexToHash("0x1234")

	var batch []events.UnverifiedMessageEvent
	var errChs []chan error
	for i := 0; i < 4; i++ {
		ev, errCh := env.event(env.prevote(i, i, value), byte(i+1))
		batch = append(batch, ev)
		errChs = append(errChs, errCh)
	}
	env.a.processBatches([][]events.UnverifiedMessageEvent{batch}, currentHeightEventBuilder)

	require.Equal(t, map[int]bool{0: true, 1: true, 2: true, 3: true}, env.signersPosted())
	for i, errCh := range errChs {
		require.Len(t, errCh, 0, "validator %d was told of an error", i)
	}
}

// One bad signature in a batch: the others are not lost, the sender of the bad one gets the error (the p2p layer then
// suspends it) and what it sent before is ignored from then on.
func TestProcessBatchesFindsTheInvalidSignature(t *testing.T) {
	env := newAggregatorEnv(t, 5, nil)
	value := common.HexToHash("0x1234")

	var batch []events.UnverifiedMessageEvent
	var errChs []chan error
	for i := 0; i < 5; i++ {
		signer := i
		if i == 3 {
			signer = 0 // member 3's vote carries the signature of member 0
		}
		ev, errCh := env.event(env.prevote(i, signer, value), byte(i+1))
		batch = append(batch, ev)
		errChs = append(errChs, errCh)
	}
	// the aggregator knows another message of the sender of the bad one
	other := env.prevote(3, 3, common.HexToHash("0x99"))
	env.a.messagesFrom[common.Address{4}] = []common.Hash{other.Hash()}

	env.a.processBatches([][]events.UnverifiedMessageEvent{batch}, currentHeightEventBuilder)

	require.Equal(t, map[int]bool{0: true, 1: true, 2: true, 4: true}, env.signersPosted(), "the valid votes, and only them")
	for i, errCh := range errChs {
		if i == 3 {
			require.Len(t, errCh, 1)
			require.Equal(t, message.ErrBadSignature, <-errCh)
			continue
		}
		require.Len(t, errCh, 0, "validator %d was told of an error", i)
	}
	require.True(t, env.a.toSkip(other), "the earlier message of the sender of an invalid vote is ignored")
	require.False(t, env.a.toSkip(env.prevote(2, 2, value)))
}

func TestProcessBatchesSkipsTheIgnoredAndTheKnownVotes(t *testing.T) {
	value := common.HexToHash("0x1234")
	known := newAggregatorEnv(t, 4, nil)
	inCore := known.prevote(0, 0, value)
	env := newAggregatorEnv(t, 4, []message.Msg{inCore})
	env.committee, env.keys = known.committee, known.keys
	ignored := env.prevote(1, 1, value)
	env.a.toIgnore[ignored.Hash()] = struct{}{}

	var batch []events.UnverifiedMessageEvent
	for _, vote := range []*message.Prevote{inCore, ignored, env.prevote(2, 2, value), env.prevote(3, 3, value)} {
		ev, _ := env.event(vote, 1)
		batch = append(batch, ev)
	}
	env.a.processBatches([][]events.UnverifiedMessageEvent{batch}, currentHeightEventBuilder)
	require.Equal(t, map[int]bool{2: true, 3: true}, env.signersPosted(), "what is in the core or ignored is not sent again")

	// a batch which is skipped entirely is not verified and sends nothing
	ev, _ := env.event(ignored, 1)
	env.a.processBatches([][]events.UnverifiedMessageEvent{{ev}}, currentHeightEventBuilder)
	require.Empty(t, env.signersPosted())
}

// The power the aggregator has is what decides when it verifies: it has to follow the messages saved, and what is
// processed has to leave it.
func TestAggregatorKeepsThePowerOfWhatItSaved(t *testing.T) {
	env := newAggregatorEnv(t, 4, nil)
	value := common.HexToHash("0x1234")
	other := common.HexToHash("0x4321")

	for i := 0; i < 2; i++ {
		ev, _ := env.event(env.prevote(i, i, value), byte(i+1))
		env.a.saveMessage(ev)
	}
	ev, _ := env.event(env.prevote(2, 2, other), 3)
	env.a.saveMessage(ev)

	require.Equal(t, int64(2), env.a.votesPowerFor(5, 1, message.PrevoteCode, value).Power().Int64())
	require.Equal(t, int64(1), env.a.votesPowerFor(5, 1, message.PrevoteCode, other).Power().Int64())
	require.Equal(t, int64(3), env.a.votesPower(5, 1, message.PrevoteCode).Power().Int64())
	require.Equal(t, int64(3), env.a.power(5, 1).Power().Int64())
	require.Equal(t, int64(0), env.a.votesPower(5, 1, message.PrecommitCode).Power().Int64())
	require.Equal(t, int64(0), env.a.power(6, 1).Power().Int64(), "another height has nothing")
	require.True(t, env.a.empty(6, 1))
	require.False(t, env.a.empty(5, 1))

	// the votes for a value are verified and leave the aggregator, the others stay
	env.a.processVotesFor(5, 1, message.PrevoteCode, value)
	require.Equal(t, map[int]bool{0: true, 1: true}, env.signersPosted())
	require.Equal(t, int64(0), env.a.votesPowerFor(5, 1, message.PrevoteCode, value).Power().Int64())
	require.Equal(t, int64(1), env.a.votesPower(5, 1, message.PrevoteCode).Power().Int64())
	require.Equal(t, int64(1), env.a.power(5, 1).Power().Int64())
}

// Only the signers which the core does not have yet add power.
func TestPowerContribution(t *testing.T) {
	committee := types.Committee{
		{VotingPower: big.NewInt(1)}, {VotingPower: big.NewInt(2)}, {VotingPower: big.NewInt(3)}, {VotingPower: big.NewInt(4)},
	}
	aggregator := big.NewInt(0b1011) // members 0, 1 and 3
	core := big.NewInt(0b0010)       // member 1
	require.Equal(t, int64(1+4), powerContribution(aggregator, core, committee).Int64())
	require.Equal(t, int64(0), powerContribution(aggregator, aggregator, committee).Int64(), "nothing new")
	require.Equal(t, int64(1+2+4), powerContribution(aggregator, big.NewInt(0), committee).Int64())
}

// What the aggregator keeps has to leave it (Autonity 0.14.1: the maps of heights and rounds grew for ever): on its tick
// the messages of the heights the core has passed move to the stale messages, the ones of the current height are
// processed and their rounds leave the map.
func TestAggregatorDropsTheHeightsAndRoundsItProcessed(t *testing.T) {
	env := newAggregatorEnv(t, 4, nil)
	value := common.HexToHash("0x1234")
	env.core.EXPECT().Height().Return(big.NewInt(5)).AnyTimes()
	env.backend.EXPECT().MessageCh().Return(make(chan events.UnverifiedMessageEvent)).AnyTimes()

	old, _ := env.event(env.prevoteAt(4, 0, 0, 0, value), 1)
	env.a.saveMessage(old)
	for round := int64(0); round < 3; round++ {
		ev, _ := env.event(env.prevoteAt(5, round, 1, 1, value), 2)
		env.a.saveMessage(ev)
	}
	require.Len(t, env.a.messages, 2)
	require.Len(t, env.a.messages[5], 3)

	// the events of the core (start subscribes to them)
	env.a.coreSub = new(cmn.TypeMux).Subscribe(events.RoundChangeEvent{})
	ctx, cancel := context.WithCancel(context.Background())
	env.a.wg.Add(1)
	go env.a.loop(ctx)
	time.Sleep(3 * aggregationPeriod)
	cancel()
	env.a.wg.Wait()

	require.NotContains(t, env.a.messages, uint64(4), "the old height is still in the aggregator")
	require.Empty(t, env.a.messages[5], "the rounds of the current height were processed and are still in the aggregator")
	require.True(t, env.a.empty(5, 1))
	require.Len(t, env.a.staleMessages, 1, "the message of the old height is kept for the fault detector")
	// the processed rounds were sent to the core: one aggregate for each
	require.Equal(t, map[int]bool{1: true}, env.signersPosted())
}
