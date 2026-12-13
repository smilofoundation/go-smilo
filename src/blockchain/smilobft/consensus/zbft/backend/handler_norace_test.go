// we're disabling race flag due to oom issues with travis CI
//go:build !race
// +build !race

package backend

import (
	"bytes"
	"context"
	"io"
	"math/big"
	"reflect"
	"testing"
	"time"

	"github.com/golang/mock/gomock"

	"go-smilo/src/blockchain/smilobft/cmn/fixsizecache"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/interfaces"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/events"
	"go-smilo/src/blockchain/smilobft/p2p"

	"github.com/ethereum/go-ethereum/common"
)

func TestUnhandledMsgs(t *testing.T) {
	t.Run("core not running, unhandled messages are saved", func(t *testing.T) {
		blockchain, backend := newBlockChain(1)
		engine := blockchain.Engine().(consensus.BFT)

		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		broadcaster := consensus.NewMockBroadcaster(ctrl)
		backend.SetBroadcaster(broadcaster)
		// we close the engine for enabling cache storing
		if err := engine.Close(); err != nil {
			t.Fatalf("can't stop the engine")
		}
		// a bunch of messages overflowing the capacity: valid prevotes of heights far ahead (the node keeps them without relaying: it
		// checks on the engine channel that a message decodes, and the committee of such a height is not known)
		member := blockchain.Genesis().Header().Epoch.Committee.Members[0]
		payloads := make([][]byte, 2*ringCapacity)
		for i := int64(0); i < 2*ringCapacity; i++ {
			vote := message.NewPrevote(0, uint64(1_000_000+i), common.Hash{}, backend.Sign, &member, 1)
			payloads[i] = vote.Payload()
			msg := p2p.Msg{Code: message.PrevoteNetworkMsg, Size: uint32(len(vote.Payload())), Payload: bytes.NewReader(vote.Payload())} // #nosec
			addr := common.BytesToAddress(append(big.NewInt(i).Bytes(), []byte("addr")...))
			if result, err := backend.HandleMsg(addr, msg, nil); !result || err != nil {
				t.Fatalf("handleMsg should have been successful: %v", err)
			}
		}

		for i := int64(0); i < ringCapacity; i++ {
			counter := big.NewInt(i + ringCapacity).Bytes() // messages i < ringCapacity should have been discarded
			savedMsg := backend.pendingMessages.Dequeue()
			if savedMsg == nil {
				t.Fatalf("missing message")
			}
			addr := savedMsg.(UnhandledMsg).addr
			expectedAddr := common.BytesToAddress(append(counter, []byte("addr")...))
			if savedMsg.(UnhandledMsg).msg.Code != message.PrevoteNetworkMsg {
				t.Fatalf("wrong msg code")
			}
			payload, err := io.ReadAll(savedMsg.(UnhandledMsg).msg.Payload)
			if err != nil {
				t.Fatalf("couldnt read payload")
			}
			if !reflect.DeepEqual(addr, expectedAddr) || !bytes.Equal(payload, payloads[i+ringCapacity]) {
				t.Fatalf("message lost or not expected")
			}
		}
		//ring should be empty at this point
		for i := int64(0); i < 2*ringCapacity; i++ {
			payload := backend.pendingMessages.Dequeue()
			if payload != nil {
				t.Fatalf("ring not empty")
			}
		}

	})

	t.Run("core running, unhandled messages are processed", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()
		mockedPeer := consensus.NewMockPeer(ctrl)
		broadcaster := consensus.NewMockBroadcaster(ctrl)
		addressCache := fixsizecache.New(1997, 10, fixsizecache.HashKey)
		mockedPeer.EXPECT().Cache().Return(addressCache).AnyTimes()
		broadcaster.EXPECT().FindPeer(gomock.Any()).Return(mockedPeer, true).AnyTimes()
		mc := interfaces.NewMockEventDispatcher(ctrl)

		afdDispatchChan := make(chan events.MessageEventer, ringCapacity)
		blockchain, backend := newBlockChain(1)

		backend.afdDispatchCh = afdDispatchChan
		backend.coreEventDispatcher = mc
		backend.SetBroadcaster(broadcaster)
		engine := blockchain.Engine().(consensus.BFT)
		// we close the engine for enabling cache storing
		if err := engine.Close(); err != nil {
			t.Fatalf("can't stop the engine")
		}

		for i := int64(0); i < ringCapacity; i++ {
			counter := big.NewInt(i).Bytes()
			vote := message.NewPrevote(1, 1, common.BigToHash(big.NewInt(i)), backend.Sign, &blockchain.Genesis().Header().Epoch.Committee.Members[0], 1)
			msg := p2p.Msg{Code: message.PrevoteNetworkMsg, Size: uint32(len(vote.Payload())), Payload: bytes.NewReader(vote.Payload())} // #nosec
			addr := common.BytesToAddress(append(counter, []byte("addr")...))
			if result, err := backend.HandleMsg(addr, msg, nil); !result || err != nil {
				t.Fatalf("handleMsg should have been successful")
			}
		}

		testCh := make(chan events.MessageEvent, ringCapacity)
		mc.EXPECT().Post(gomock.Any()).Do(func(ev interface{}) {
			if _, ok := ev.(events.MessageEvent); !ok {
				t.Fatalf("expected MessageEvent")
			}
			testCh <- ev.(events.MessageEvent)
		}).AnyTimes()

		if err := backend.Start(context.Background(), backend.blockchain, backend.blockchain.CurrentFullBlock, backend.blockchain.HasBadBlock); err != nil {
			t.Fatalf("could not restart core")
		}
		backend.HandleUnhandledMsgs(context.Background())
		// every message is verified (BLS), about 1.5 ms of a core: 4.5 s alone, more when the machine is busy
		timer := time.NewTimer(60 * time.Second)
		i := 0
		var received [ringCapacity]bool
		// events can come out of order so we track them using an array.
	LOOP:
		for i < ringCapacity {
			select {
			case eve := <-testCh:
				msg := eve.Message()
				if msg.R() != 1 || msg.H() != 1 {
					t.Fatalf("msg not expected")
				}
				i++
				received[msg.Value().Big().Uint64()] = true

			case <-timer.C:
				t.Fatalf("timeout receiving events, got %d of %d", i, ringCapacity)
				break LOOP
			}
		}

		for _, msg := range received {
			if !msg {
				t.Fatalf("message lost")
			}
		}
	})
}
