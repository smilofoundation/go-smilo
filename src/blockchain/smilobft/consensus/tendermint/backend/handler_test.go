package backend

import (
	"bytes"
	"context"
	"errors"
	"go-smilo/src/blockchain/smilobft/cmn"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/cmn/fixsizecache"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/constants"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/interfaces"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/helpers"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/params"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rlp"
)

func setupMocks(backend *Backend, ctrl *gomock.Controller, t *testing.T) {
	if err := backend.Close(); err != nil { // close engine to avoid race while updating the broadcaster
		t.Fatalf("can't stop the engine")
	}
	member := backend.blockchain.Genesis().Header().Epoch.Committee.Members[0]
	sender := consensus.NewMockPeer(ctrl)
	committeeMember := consensus.NewMockPeer(ctrl)
	broadcaster := consensus.NewMockBroadcaster(ctrl)
	addressCache := fixsizecache.New(1997, 10, fixsizecache.HashKey)
	sender.EXPECT().Cache().Return(addressCache).AnyTimes()
	committeeMember.EXPECT().Cache().Return(addressCache).AnyTimes()
	broadcaster.EXPECT().FindPeer(testAddress).Return(sender, true).AnyTimes()
	broadcaster.EXPECT().FindPeer(member.Address).Return(committeeMember, true).AnyTimes()
	committeeMember.EXPECT().SendRaw(gomock.Any(), gomock.Any()).AnyTimes()

	backend.SetBroadcaster(broadcaster)

	if err := backend.Start(context.Background(), backend.blockchain, backend.blockchain.CurrentFullBlock, backend.blockchain.HasBadBlock); err != nil {
		t.Fatalf("could not restart core")
	}
}

func TestTendermintMessage(t *testing.T) {
	_, backend := newBlockChain(1)
	// generate one msg
	data := message.NewPrevote(1, 2, common.Hash{}, testSigner, testCommitteeMember, 1)
	msg := p2p.Msg{Code: message.PrevoteNetworkMsg, Size: uint32(len(data.Payload())), Payload: bytes.NewReader(data.Payload())} // #nosec

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	setupMocks(backend, ctrl, t)

	// 1. this message should not be in cache
	// for peers
	if peer, ok := backend.Broadcaster.FindPeer(testAddress); ok {
		if peer.Cache().Contains(data.Hash()) {
			t.Fatalf("the cache of messages for this peer should be empty")
		}
	}

	// for self
	if _, ok := backend.knownMessages.Get(data.Hash()); ok {
		t.Fatalf("the cache of messages should be nil")
	}

	// 2. this message should be in cache after we handle it
	errCh := make(chan error, 1)
	_, err := backend.HandleMsg(testAddress, msg, errCh)
	if err != nil {
		t.Fatalf("handle message failed: %v", err)
	}
	// for peers
	if peer, ok := backend.Broadcaster.FindPeer(testAddress); ok {
		cache := peer.Cache()
		if !cache.Contains(data.Hash()) {
			t.Fatalf("the cache of messages for this peer cannot be found")
		}
	}

	// for self
	if _, ok := backend.knownMessages.Get(data.Hash()); !ok {
		t.Fatalf("the cache of messages cannot be found")
	}
	require.NoError(t, backend.Close(), "failed to close backend")
}
func TestSynchronisationMessage(t *testing.T) {
	t.Run("engine not running, ignored", func(t *testing.T) {
		b := &Backend{
			database: rawdb.NewMemoryDatabase(),
			logger:   log.New("backend", "test", "id", 0),
		}
		msg := makeMsg(message.SyncNetworkMsg, []byte{})
		addr := common.BytesToAddress([]byte("address"))
		errCh := make(chan error, 1)
		if res, err := b.HandleMsg(addr, msg, errCh); !res || err != nil {
			t.Fatalf("HandleMsg unexpected return")
		}
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-errCh:
			t.Fatalf("not expected message")
		case <-timer.C:
		}
	})

	t.Run("engine running, msg cannot be decoded", func(t *testing.T) {
		b := &Backend{
			database:           rawdb.NewMemoryDatabase(),
			logger:             log.New("backend", "test", "id", 0),
			askSyncRateLimiter: helpers.NewTimeWindowLimiter(constants.AskSyncInterval, 2),
		}
		b.coreStarting.Store(true)
		b.coreRunning.Store(true)
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockedPeer := consensus.NewMockPeer(ctrl)
		broadcaster := consensus.NewMockBroadcaster(ctrl)
		broadcaster.EXPECT().FindPeer(testAddress).Return(mockedPeer, true).AnyTimes()
		b.Broadcaster = broadcaster

		b.coreStarting.Store(true)
		b.coreRunning.Store(true)
		msg := makeMsg(message.SyncNetworkMsg, []byte{})
		errCh := make(chan error, 1)
		if res, err := b.HandleMsg(testAddress, msg, errCh); !res || err != nil {
			t.Fatalf("HandleMsg unexpected return")
		}
		select {
		case err := <-errCh:
			require.NotNil(t, err)
		}
	})
}

func TestNewChainHead(t *testing.T) {
	t.Run("engine not started, error returned", func(t *testing.T) {
		b := &Backend{
			database: rawdb.NewMemoryDatabase()}

		err := b.NewChainHead()
		if err != ErrStoppedEngine {
			t.Fatalf("expected %v, got %v", ErrStoppedEngine, err)
		}
	})

	t.Run("engine is running, no errors", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		ctx := context.Background()
		tendermintC := interfaces.NewMockCore(ctrl)
		tendermintC.EXPECT().Start(gomock.Any(), gomock.Any()).MaxTimes(1)
		tendermintC.EXPECT().Height().Return(common.Big1).AnyTimes()
		evDispathcer := interfaces.NewMockEventDispatcher(ctrl)
		evDispathcer.EXPECT().Post(gomock.Any()).MaxTimes(1)
		chain, _ := newBlockChain(1)
		g := interfaces.NewMockGossiper(ctrl)
		g.EXPECT().UpdateStopChannel(gomock.Any())
		mockRouter := interfaces.NewMockRouter(ctrl)
		mockRouter.EXPECT().Start(gomock.Any(), gomock.Any()).MaxTimes(1)

		b := &Backend{
			database:            rawdb.NewMemoryDatabase(),
			core:                tendermintC,
			coreEventDispatcher: evDispathcer,
			gossiper:            g,
			blockchain:          chain,
			eventMux:            new(cmn.TypeMux),
			askSyncRateLimiter:  helpers.NewTimeWindowLimiter(constants.AskSyncInterval, 2),
			logger:              log.Root(),
			router:              mockRouter,
		}
		b.aggregator = &aggregator{logger: log.Root(), backend: b, core: tendermintC}
		b.Start(ctx, b.blockchain, b.blockchain.CurrentFullBlock, b.blockchain.HasBadBlock)

		err := b.NewChainHead()
		if err != nil {
			t.Fatalf("expected <nil>, got %v", err)
		}
		tendermintC.EXPECT().Stop().MaxTimes(1)
		mockRouter.EXPECT().Stop().MaxTimes(1)
		require.NoError(t, b.Close())
	})
}

func makeMsg(msgcode uint64, data interface{}) p2p.Msg {
	size, r, _ := rlp.EncodeToReader(data)
	var buff bytes.Buffer
	io.Copy(&buff, r)
	return p2p.Msg{Code: msgcode, Size: uint32(size), Payload: bytes.NewReader(buff.Bytes())}
}

func TestSignerJailed(t *testing.T) {
	chain, backend := newBlockChain(1)

	member := chain.Genesis().Header().Epoch.Committee.Members[0]

	// generate one msg
	data := message.NewPrevote(0, 1, common.Hash{}, testSigner, &member, 1)
	msg := p2p.Msg{Code: message.PrevoteNetworkMsg, Size: uint32(len(data.Payload())), Payload: bytes.NewReader(data.Payload())} // #nosec

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	setupMocks(backend, ctrl, t)

	backend.jailed.Lock()
	backend.jailed.validators[member.Address] = 0
	backend.jailed.Unlock()

	errCh := make(chan error, 1)
	_, err := backend.HandleMsg(testAddress, msg, errCh)
	require.Equal(t, ErrJailed, err)

	// same should happen for an aggregate containing a single jailed signer

	data = message.NewPrevote(0, 1, common.Hash{0xca, 0xfe}, testSigner, &member, 2)
	data.Signers().AddSigner(makeBogusMember(1))
	msg = p2p.Msg{Code: message.PrevoteNetworkMsg, Size: uint32(len(data.Payload())), Payload: bytes.NewReader(data.Payload())} // #nosec
	errCh = make(chan error, 1)
	_, err = backend.HandleMsg(testAddress, msg, errCh)
	require.Equal(t, ErrJailed, err)
	require.NoError(t, backend.Close())
}

func TestFutureHeightMessage(t *testing.T) {
	t.Run("received future height message is buffered", func(t *testing.T) {
		chain, backend := newBlockChain(1)

		member := chain.Genesis().Header().Epoch.Committee.Members[0]

		// generate one msg
		futureHeight := uint64(20)
		data := message.NewPrevote(0, futureHeight, common.Hash{}, testSigner, &member, 1)
		msg := p2p.Msg{Code: message.PrevoteNetworkMsg, Size: uint32(len(data.Payload())), Payload: bytes.NewReader(data.Payload())} // #nosec

		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		setupMocks(backend, ctrl, t)

		errCh := make(chan error, 1)
		_, err := backend.HandleMsg(testAddress, msg, errCh)
		require.NoError(t, err)

		backend.future.RLock()
		defer backend.future.RUnlock()
		require.Equal(t, 1, len(backend.future.messages[futureHeight]))
		require.Equal(t, data.Hash(), backend.future.messages[futureHeight][0].Message.Hash())
		require.Equal(t, futureHeight, backend.future.maxHeight)
		require.Equal(t, uint64(1), backend.future.size)

		require.NoError(t, backend.Close(), "failed to close backend")
	})
	t.Run("if future message buffer is full, messages farther in the future are dropped", func(t *testing.T) {
		chain, backend := newBlockChain(1)

		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		setupMocks(backend, ctrl, t)

		member := chain.Genesis().Header().Epoch.Committee.Members[0]
		// a message is told from another one of the same height by its value
		handleMsg := func(msgData int, msgHeight uint64) {
			hash := make([]byte, 32)
			for i := 31; i >= 0 && msgData > 0; i-- {
				hash[i] = byte(msgData & 255)
				msgData = msgData >> 8
			}
			data := message.NewPrevote(0, msgHeight, common.BytesToHash(hash), testSigner, &member, 1)
			msg := p2p.Msg{Code: message.PrevoteNetworkMsg, Size: uint32(len(data.Payload())), Payload: bytes.NewReader(data.Payload())} // #nosec
			errCh := make(chan error, 1)
			_, err := backend.HandleMsg(testAddress, msg, errCh)
			require.NoError(t, err)
		}

		myHeight := backend.core.Height().Uint64()
		extraMsgs := 100
		largerHeight := myHeight + 5
		smallerHeight := largerHeight - 1
		for i := 0; i < extraMsgs; i++ {
			handleMsg(i, largerHeight)
		}
		// fill the buffer
		for i := 0; i < maxFutureMsgs; i++ {
			handleMsg(i, smallerHeight)
		}

		backend.future.RLock()
		defer backend.future.RUnlock()
		require.Equal(t, 0, len(backend.future.messages[largerHeight]))
		require.Equal(t, uint64(maxFutureMsgs), backend.future.size)
		require.Equal(t, smallerHeight, backend.future.maxHeight)

		require.NoError(t, backend.Close(), "failed to close backend")
	})
	t.Run("When processing future height messages, future height messages are re-injected", func(t *testing.T) {
		chain, backend := newBlockChain(1)

		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		setupMocks(backend, ctrl, t)

		member := chain.Genesis().Header().Epoch.Committee.Members[0]

		vote := message.NewPrevote(0, 1, common.Hash{}, testSigner, &member, 1)
		errCh := make(chan error, 1)
		backend.saveFutureMsg(backend.core.Height().Uint64(), vote, errCh, common.Address{})
		backend.saveFutureMsg(backend.core.Height().Uint64(), vote, errCh, common.Address{})
		backend.saveFutureMsg(backend.core.Height().Uint64(), vote, errCh, common.Address{})
		backend.saveFutureMsg(backend.core.Height().Uint64(), vote, errCh, common.Address{})

		backend.future.RLock()
		require.Equal(t, uint64(4), backend.future.size)
		backend.future.RUnlock()

		backend.ProcessFutureMsgs(1)

		backend.future.RLock()
		require.Equal(t, uint64(0), backend.future.size)
		backend.future.RUnlock()

		require.NoError(t, backend.Close(), "failed to close backend")
	})

	t.Run("messages too far in future are not buffered", func(t *testing.T) {
		chain, backend := newBlockChainWithConfig(1, func(config *params.ChainConfig) {
			config.AutonityContractConfig.EpochPeriod = 200
		})
		member := chain.Genesis().Header().Epoch.Committee.Members[0]
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		setupMocks(backend, ctrl, t)

		handleMsg := func(futureHeight uint64, tooFarInFuture bool) {
			var (
				heightMsgLen    = len(backend.future.messages[futureHeight])
				size            = backend.future.size
				maxFutureHeight = backend.future.maxHeight
			)

			data := message.NewPrevote(0, futureHeight, common.Hash{}, testSigner, &member, 1)
			msg := p2p.Msg{Code: message.PrevoteNetworkMsg, Size: uint32(len(data.Payload())), Payload: bytes.NewReader(data.Payload())} // #nosec
			errCh := make(chan error, 1)
			_, err := backend.HandleMsg(testAddress, msg, errCh)
			if tooFarInFuture {
				require.Equal(t, ErrTooFarInFuture, err)
			} else {
				require.NoError(t, err)
			}

			backend.future.RLock()
			defer backend.future.RUnlock()

			if !tooFarInFuture {
				size++
				heightMsgLen++
				if futureHeight > maxFutureHeight {
					maxFutureHeight = futureHeight
				}
				require.Equal(t, data.Hash(), backend.future.messages[futureHeight][heightMsgLen-1].Message.Hash())
			}

			require.Equal(t, heightMsgLen, len(backend.future.messages[futureHeight]))
			require.Equal(t, maxFutureHeight, backend.future.maxHeight)
			require.Equal(t, size, backend.future.size)
		}

		myHeight := backend.core.Height().Uint64()
		require.Equal(t, uint64(params.BootingTime/time.Second), backend.future.heightThreshold, "the test chain has a block period of one second")
		// a message beyond the threshold is read against the epoch: it creates the cache of the epoch info
		handleMsg(myHeight+backend.future.heightThreshold+1, false)
		// the epoch of the genesis ends at the epoch period, and the next one 200 blocks later
		require.Equal(t, uint64(200), backend.future.nextEpochBlock)
		require.Equal(t, uint64(200), backend.future.epochPeriod)
		maxMsgHeight := backend.future.nextEpochBlock + backend.future.epochPeriod
		handleMsg(maxMsgHeight+1, true)
		handleMsg(maxMsgHeight, false)
		// the closest messages are not checked against the epoch
		handleMsg(myHeight+1, false)
		handleMsg(myHeight+backend.future.heightThreshold, false)
		require.NoError(t, backend.Close(), "failed to close backend")
	})
	t.Run("a message too far in the future which the buffer would drop later does not stall the node", func(t *testing.T) {
		// before the check of the height, a message of height 2^40 followed by a message which overflowed the buffer
		// left maxHeight at 2^40-1 and the next overflow counted it down one by one, holding the lock of the buffer
		chain, backend := newBlockChain(1)
		member := chain.Genesis().Header().Epoch.Committee.Members[0]
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		setupMocks(backend, ctrl, t)

		myHeight := backend.core.Height().Uint64()
		save := func(h uint64, expected error) {
			vote := message.NewPrevote(0, h, common.Hash{}, testSigner, &member, 1)
			require.Equal(t, expected, backend.saveFutureMsg(myHeight, vote, make(chan error, 1), common.Address{}))
		}
		for i := uint64(1); i < maxFutureMsgs; i++ {
			save(myHeight+1+i%uint64(backend.future.heightThreshold), nil)
		}
		// an attacker message, much farther than the epoch after the current one
		save(1<<40, ErrTooFarInFuture)

		// the same without the check of the epoch, to test the buffer on its own
		backend.future.Lock()
		backend.future.heightThreshold = 1 << 41
		backend.future.Unlock()
		save(1<<40, nil)
		save(myHeight+2, nil) // overflow: the message of 2^40 is dropped
		done := make(chan struct{})
		go func() {
			save(myHeight+3, nil) // overflow again
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Fatal("the future buffer is still looking for its highest height")
		}
		backend.future.RLock()
		// a whole height is dropped at once: the buffer is back under its limit and holds no height beyond the threshold
		require.LessOrEqual(t, backend.future.size, uint64(maxFutureMsgs))
		require.Greater(t, backend.future.size, uint64(maxFutureMsgs)/2)
		require.LessOrEqual(t, backend.future.maxHeight, myHeight+backend.future.heightThreshold)
		backend.future.RUnlock()
		require.NoError(t, backend.Close(), "failed to close backend")
	})
	t.Run("a buffer filled with one height is emptied without a crash", func(t *testing.T) {
		chain, backend := newBlockChain(1)
		member := chain.Genesis().Header().Epoch.Committee.Members[0]
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		setupMocks(backend, ctrl, t)
		myHeight := backend.core.Height().Uint64()
		for i := 0; i <= maxFutureMsgs; i++ {
			vote := message.NewPrevote(0, myHeight+1, common.Hash{}, testSigner, &member, 1)
			require.NoError(t, backend.saveFutureMsg(myHeight, vote, make(chan error, 1), common.Address{}))
		}
		backend.future.RLock()
		require.Equal(t, uint64(0), backend.future.size)
		require.Equal(t, 0, len(backend.future.messages))
		backend.future.RUnlock()
		// and the buffer keeps working after that
		vote := message.NewPrevote(0, myHeight+2, common.Hash{}, testSigner, &member, 1)
		require.NoError(t, backend.saveFutureMsg(myHeight, vote, make(chan error, 1), common.Address{}))
		backend.future.RLock()
		require.Equal(t, uint64(1), backend.future.size)
		require.Equal(t, myHeight+2, backend.future.maxHeight)
		require.Equal(t, myHeight+2, backend.future.minHeight)
		backend.future.RUnlock()
		require.NoError(t, backend.Close(), "failed to close backend")
	})
	t.Run("messages are checked against the epoch from many peers at once", func(t *testing.T) {
		// the epoch info cache is written by the first message which needs it: run with -race
		chain, backend := newBlockChainWithConfig(1, func(config *params.ChainConfig) {
			config.AutonityContractConfig.EpochPeriod = 200
		})
		member := chain.Genesis().Header().Epoch.Committee.Members[0]
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		setupMocks(backend, ctrl, t)
		myHeight := backend.core.Height().Uint64()
		var wg sync.WaitGroup
		for g := 0; g < 8; g++ {
			wg.Add(1)
			go func(g int) {
				defer wg.Done()
				for i := 0; i < 50; i++ {
					h := myHeight + backend.future.heightThreshold + 1 + uint64(i)
					vote := message.NewPrevote(int64(g), h, common.Hash{}, testSigner, &member, 1)
					_ = backend.saveFutureMsg(myHeight, vote, make(chan error, 1), common.Address{})
				}
			}(g)
		}
		wg.Wait()
		require.NoError(t, backend.Close(), "failed to close backend")
	})
	t.Run("the height threshold follows the block period", func(t *testing.T) {
		config := func(period uint64) *params.ChainConfig {
			return &params.ChainConfig{AutonityContractConfig: &params.AutonityContractGenesis{BlockPeriod: period}}
		}
		require.Equal(t, uint64(120), futureHeightThreshold(config(1)))
		require.Equal(t, uint64(60), futureHeightThreshold(config(2)))
		require.Equal(t, uint64(1), futureHeightThreshold(config(120)))
		require.Equal(t, uint64(0), futureHeightThreshold(config(121)))
		// a block period which is not set does not divide by zero
		require.Equal(t, uint64(120), futureHeightThreshold(config(0)))
		require.Equal(t, uint64(120), futureHeightThreshold(&params.ChainConfig{}))
		require.Equal(t, uint64(120), futureHeightThreshold(nil))
	})
}

// invalid proposal should be caught at handler level
func TestInvalidProposal(t *testing.T) {
	t.Run("handler rejects invalid proposal", func(t *testing.T) {
		_, backend := newBlockChain(1)

		propose := message.NewFakePropose(message.Fake{
			FakeSignatureInput: common.Hash{0xca, 0xfe},
			FakeSignerKey:      testKey.PublicKey(),
			FakeSignature:      testKey.Sign([]byte{0xff, 0xff}), // signature is not on FakeSignatureInput --> invalid
			FakeVerified:       false,
			FakeHash:           common.Hash{0xee, 0xee},
		})

		handled, err := backend.handleDecodedMsg(propose, nil, common.Address{})
		require.True(t, handled)
		t.Logf("proposal failed with error: %v", err)
		require.Error(t, err)
		require.True(t, errors.Is(err, message.ErrBadSignature))
	})
}
