package core

import (
	"context"
	"math/big"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	tdmcommittee "go-smilo/src/blockchain/smilobft/consensus/tendermint/core/committee"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/interfaces"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/events"
	autonity "go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0130"
	ethcore "go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

// The event loop schedules a new timeout while it works. Stop used to stop the
// timeouts first and wait for the loop second, which left that one running.
func TestStopLeavesNoTimeout(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	self := common.HexToAddress("0x1")
	// another node proposes, so every round starts a propose timeout
	// The committee is a round robin one (no contract or state is needed to pick a proposer), set after Start.
	committee := types.Committee{{Address: common.HexToAddress("0x2"), VotingPower: big.NewInt(1)}}
	head := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(0), Difficulty: big.NewInt(1), Committee: committee})
	next := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(1), Difficulty: big.NewInt(1), Committee: committee})

	// Core.Start reads the head of the chain.
	db := rawdb.NewMemoryDatabase()
	genesis := &ethcore.Genesis{Config: params.AllEthashProtocolChanges, Committee: committee}
	genesis.MustCommit(db)
	chain, err := ethcore.NewBlockChain(db, nil, genesis.Config, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()

	key, err := blst.RandKey()
	require.NoError(t, err)

	var hold int32
	held, release := make(chan struct{}), make(chan struct{})

	mux := cmn.NewTypeMuxSilent(nil)
	backendMock := interfaces.NewMockBackend(ctrl)
	backendMock.EXPECT().Address().AnyTimes().Return(self)
	backendMock.EXPECT().Logger().AnyTimes().Return(log.New())
	backendMock.EXPECT().BlockChain().AnyTimes().Return(chain)
	backendMock.EXPECT().Subscribe(gomock.Any()).AnyTimes().DoAndReturn(mux.Subscribe)
	backendMock.EXPECT().Post(gomock.Any()).AnyTimes().Do(mux.Post)
	backendMock.EXPECT().HeadBlock().AnyTimes().DoAndReturn(func() *types.Block {
		if atomic.CompareAndSwapInt32(&hold, 1, 0) {
			close(held)
			<-release
			// a block was committed, so the engine starts a new round
			return next
		}
		return head
	})
	backendMock.EXPECT().HandleUnhandledMsgs(gomock.Any()).AnyTimes()
	backendMock.EXPECT().AskSync(gomock.Any()).AnyTimes()
	backendMock.EXPECT().ProcessFutureMsgs(gomock.Any()).AnyTimes()
	backendMock.EXPECT().Sign(gomock.Any()).AnyTimes().DoAndReturn(func(h common.Hash) blst.Signature { return key.Sign(h[:]) })

	c := New(backendMock, nil, self, log.New(), false)
	// the proposer of the first round is elected from the committee of the genesis header, with the contract
	contracts, err := autonity.NewProtocolContracts(&params.ChainConfig{AutonityContractConfig: &params.AutonityContractGenesis{}}, db, nil, nil)
	require.NoError(t, err)
	c.Start(context.Background(), contracts)
	require.Eventually(t, c.proposeTimeout.TimerStarted, 5*time.Second, time.Millisecond)
	roundRobin, err := tdmcommittee.NewRoundRobinSet(committee, common.Address{})
	require.NoError(t, err)
	c.setCommitteeSet(roundRobin)

	// the event loop is busy starting the next round
	atomic.StoreInt32(&hold, 1)
	c.Post(events.CommitEvent{})
	select {
	case <-held:
	case <-time.After(5 * time.Second):
		t.Fatal("no new round")
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		c.Stop()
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
