package backend

import (
	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/interfaces"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/events"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/golang/mock/gomock"
)

// Close is what the node calls when it shuts down: the engine which is not running is not an error there (Stop reports
// it, for the callers which care).
func TestClose(t *testing.T) {
	t.Run("engine is not running, no error", func(t *testing.T) {
		b := &Backend{}
		if err := b.Close(); err != nil {
			t.Fatalf("expected <nil>, got %v", err)
		}
	})

	t.Run("engine is running, stopped", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		defer ctrl.Finish()

		tendermintC := interfaces.NewMockCore(ctrl)
		tendermintC.EXPECT().Stop().MaxTimes(1)
		mockRouter := interfaces.NewMockRouter(ctrl)
		mockRouter.EXPECT().Stop().MaxTimes(1)

		b := &Backend{
			core:       tendermintC,
			router:     mockRouter,
			aggregator: fakeAggregator(),
			stopped:    make(chan struct{}),
		}
		b.coreStarting.Store(true)
		b.coreRunning.Store(true)

		if err := b.Close(); err != nil {
			t.Fatalf("expected <nil>, got %v", err)
		}
		assertNotCoreStarted(t, b)
		// once more: nothing to stop, no error
		if err := b.Close(); err != nil {
			t.Fatalf("expected <nil>, got %v", err)
		}
	})
}

// The message of the off chain accountability protocol goes to the fault detector as an event, with the sender and
// the error channel; the engine which is not running ignores it without closing the connection.
func TestAccountabilityMessage(t *testing.T) {
	payload := []byte{1, 2, 3}
	sender := common.BytesToAddress([]byte("address"))

	t.Run("engine not running, ignored", func(t *testing.T) {
		eventMux := new(cmn.TypeMux)
		sub := eventMux.Subscribe(events.AccountabilityEvent{})
		b := &Backend{logger: log.New("backend", "test"), eventMux: eventMux}
		if res, err := b.HandleMsg(sender, makeMsg(message.AccountabilityNetworkMsg, payload), make(chan error, 1)); !res || err != nil {
			t.Fatalf("HandleMsg: handled %v, error %v", res, err)
		}
		select {
		case <-sub.Chan():
			t.Fatalf("an event was posted by an engine which is not running")
		case <-time.After(time.Second):
		}
	})

	t.Run("engine running, event posted", func(t *testing.T) {
		eventMux := new(cmn.TypeMux)
		sub := eventMux.Subscribe(events.AccountabilityEvent{})
		b := &Backend{logger: log.New("backend", "test"), eventMux: eventMux}
		b.coreRunning.Store(true)
		errCh := make(chan error, 1)
		if res, err := b.HandleMsg(sender, makeMsg(message.AccountabilityNetworkMsg, payload), errCh); !res || err != nil {
			t.Fatalf("HandleMsg: handled %v, error %v", res, err)
		}
		select {
		case ev := <-sub.Chan():
			event, ok := ev.Data.(events.AccountabilityEvent)
			if !ok {
				t.Fatalf("unexpected event %T", ev.Data)
			}
			if event.Sender != sender || string(event.Payload) != string(payload) {
				t.Fatalf("event: sender %v payload %x", event.Sender, event.Payload)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("accountability message not posted")
		}
	})

	t.Run("a payload which does not decode closes nothing and posts nothing", func(t *testing.T) {
		eventMux := new(cmn.TypeMux)
		sub := eventMux.Subscribe(events.AccountabilityEvent{})
		b := &Backend{logger: log.New("backend", "test"), eventMux: eventMux}
		b.coreRunning.Store(true)
		// a list, not bytes
		if res, err := b.HandleMsg(sender, makeMsg(message.AccountabilityNetworkMsg, []uint{1, 2}), make(chan error, 1)); !res || err != errDecodeFailed {
			t.Fatalf("HandleMsg: handled %v, error %v, want the decode error", res, err)
		}
		select {
		case <-sub.Chan():
			t.Fatalf("an event was posted for a payload which does not decode")
		case <-time.After(time.Second):
		}
	})
}

func TestProtocol(t *testing.T) {
	b := &Backend{}
	name, code := b.Protocol()
	if name != "tendermint" {
		t.Fatalf("expected 'tendermint', got %v", name)
	}
	// the messages of the consensus go over the consensus network (ACN): no capability next to eth
	if code != 0 {
		t.Fatalf("expected 0, got %v", code)
	}
}
