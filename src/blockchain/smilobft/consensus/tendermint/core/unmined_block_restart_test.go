package core

import (
	"context"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/config"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/events"
	ethcore "go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// The engine is stopped while it waits for a block to propose, and started
// again, which the miner does around every sync. The next block must not hang
// it: it used to be handed to the wait which was given up, and then neither the
// next proposal nor Stop ever returned.
func TestRestartAfterWaitingForUnminedBlock(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	self := common.HexToAddress("0x1")
	other := common.HexToAddress("0x2")
	headWithProposer := func(proposer common.Address) *types.Block {
		return types.NewBlockWithHeader(&types.Header{
			Number:     big.NewInt(0),
			Difficulty: big.NewInt(1),
			Committee:  types.Committee{{Address: proposer, VotingPower: big.NewInt(1)}},
		})
	}
	head := headWithProposer(self)

	mux := cmn.NewTypeMuxSilent(nil)
	backendMock := NewMockBackend(ctrl)
	backendMock.EXPECT().Address().AnyTimes().Return(self)
	backendMock.EXPECT().BlockChain().AnyTimes().Return(&ethcore.BlockChain{})
	backendMock.EXPECT().Subscribe(gomock.Any()).AnyTimes().DoAndReturn(mux.Subscribe)
	backendMock.EXPECT().LastCommittedProposal().AnyTimes().DoAndReturn(func() (*types.Block, common.Address) {
		return head, common.Address{}
	})
	backendMock.EXPECT().HandleUnhandledMsgs(gomock.Any()).AnyTimes()
	backendMock.EXPECT().AskSync(gomock.Any()).AnyTimes()

	c := New(backendMock, config.DefaultConfig())
	waiting := func() bool {
		c.pendingUnminedBlocksMu.Lock()
		defer c.pendingUnminedBlocksMu.Unlock()
		return c.isWaitingForUnminedBlock
	}
	stop := func() {
		t.Helper()
		stopped := make(chan error, 1)
		go func() { stopped <- c.Stop() }()
		select {
		case err := <-stopped:
			require.NoError(t, err)
		case <-time.After(10 * time.Second):
			t.Fatal("the engine did not stop")
		}
	}

	// the proposer, with no block to propose yet
	require.NoError(t, c.Start(context.Background(), nil, nil, nil))
	require.Eventually(t, waiting, 5*time.Second, time.Millisecond, "the engine does not wait for a block")
	stop()

	// another node proposes now, so nothing asks for the block which arrives
	head = headWithProposer(other)
	require.NoError(t, c.Start(context.Background(), nil, nil, nil))
	block := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(1), Difficulty: big.NewInt(1)})
	require.NoError(t, mux.TypeMux.Post(events.NewUnminedBlockEvent{NewUnminedBlock: *block}))
	stop()

	require.NotNil(t, c.getUnminedBlock(), "the block was not kept")
}

// A wait which was given up can still be handed a block. A later wait must not
// take that one for the block it asked for.
func TestUnminedBlockOfAbandonedWaitIsDropped(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	backendMock := NewMockBackend(ctrl)
	backendMock.EXPECT().Address().AnyTimes().Return(common.HexToAddress("0x1"))

	c := New(backendMock, config.DefaultConfig())
	c.height = big.NewInt(1)
	block := func(number int64) *types.Block {
		return types.NewBlockWithHeader(&types.Header{Number: big.NewInt(number)})
	}

	require.Nil(t, c.getUnminedBlock())
	c.updatePendingUnminedBlocks(block(1)) // nobody receives it

	c.height = big.NewInt(2)
	require.Nil(t, c.getUnminedBlock())
	select {
	case b := <-c.pendingUnminedBlockCh:
		t.Fatalf("a wait for block 2 got block %d", b.NumberU64())
	default:
	}
	c.updatePendingUnminedBlocks(block(2))
	require.Equal(t, uint64(2), (<-c.pendingUnminedBlockCh).NumberU64())
}
