package core

import (
	"context"
	"math/big"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/config"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/events"
	ethcore "go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// The event loop schedules a new timeout while it works. Stop used to stop the
// timeouts first and wait for the loop second, which left that one running.
func TestStopLeavesNoTimeout(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	self := common.HexToAddress("0x1")
	// another node proposes, so every round starts a propose timeout
	head := types.NewBlockWithHeader(&types.Header{
		Number:     big.NewInt(0),
		Difficulty: big.NewInt(1),
		Committee:  types.Committee{{Address: common.HexToAddress("0x2"), VotingPower: big.NewInt(1)}},
	})

	var hold int32
	held, release := make(chan struct{}), make(chan struct{})

	mux := cmn.NewTypeMuxSilent(nil)
	backendMock := NewMockBackend(ctrl)
	backendMock.EXPECT().Address().AnyTimes().Return(self)
	backendMock.EXPECT().BlockChain().AnyTimes().Return(&ethcore.BlockChain{})
	backendMock.EXPECT().Subscribe(gomock.Any()).AnyTimes().DoAndReturn(mux.Subscribe)
	backendMock.EXPECT().Post(gomock.Any()).AnyTimes().Do(mux.Post)
	backendMock.EXPECT().LastCommittedProposal().AnyTimes().DoAndReturn(func() (*types.Block, common.Address) {
		if atomic.CompareAndSwapInt32(&hold, 1, 0) {
			close(held)
			<-release
			// a block was committed, so the engine starts a new round
			return types.NewBlockWithHeader(&types.Header{Number: big.NewInt(1), Difficulty: big.NewInt(1)}), common.Address{}
		}
		return head, common.Address{}
	})
	backendMock.EXPECT().HandleUnhandledMsgs(gomock.Any()).AnyTimes()
	backendMock.EXPECT().AskSync(gomock.Any()).AnyTimes()

	c := New(backendMock, config.DefaultConfig())
	require.NoError(t, c.Start(context.Background(), nil, nil, nil))
	require.Eventually(t, c.proposeTimeout.timerStarted, 5*time.Second, time.Millisecond)

	// the event loop is busy starting the next round
	atomic.StoreInt32(&hold, 1)
	require.NoError(t, mux.TypeMux.Post(events.CommitEvent{}))
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		t.Fatal("no new round")
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		assert.NoError(t, c.Stop())
	}()
	select {
	case <-stopped:
		t.Fatal("Stop did not wait for the event loop")
	case <-time.After(500 * time.Millisecond):
	}
	close(release)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the engine did not stop")
	}

	timeouts := mux.Subscribe(TimeoutEvent{})
	defer timeouts.Unsubscribe()
	select {
	case <-timeouts.Chan():
		t.Fatal("a stopped engine raised a timeout")
	case <-time.After(c.timeoutPropose(0) + time.Second):
	}
}
