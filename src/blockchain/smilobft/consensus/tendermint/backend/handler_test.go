package backend

import (
	"bytes"
	"testing"
	"time"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/events"
	"go-smilo/src/blockchain/smilobft/p2p"

	"github.com/hashicorp/golang-lru"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rlp"
)

func TestTendermintMessage(t *testing.T) {
	_, backend := newBlockChain(1)
	// generate one msg
	data := message.NewPrevote(1, 2, common.Hash{}, testSigner)
	msg := p2p.Msg{Code: PrevoteNetworkMsg, Size: uint32(len(data.Payload())), Payload: bytes.NewReader(data.Payload())}

	// 1. this message should not be in cache
	// for peers
	if _, ok := backend.recentMessages.Get(testAddress); ok {
		t.Fatalf("the cache of messages for this peer should be nil")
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
	if ms, ok := backend.recentMessages.Get(testAddress); ms == nil || !ok {
		t.Fatalf("the cache of messages for this peer cannot be nil")
	} else if m, ok := ms.(*lru.ARCCache); !ok {
		t.Fatalf("the cache of messages for this peer cannot be casted")
	} else if _, ok := m.Get(data.Hash()); !ok {
		t.Fatalf("the cache of messages for this peer cannot be found")
	}

	// for self
	if _, ok := backend.knownMessages.Get(data.Hash()); !ok {
		t.Fatalf("the cache of messages cannot be found")
	}
}

func TestSynchronisationMessage(t *testing.T) {
	t.Run("engine not running, ignored", func(t *testing.T) {
		eventMux := new(cmn.TypeMux)
		sub := eventMux.Subscribe(events.SyncEvent{})
		b := &Backend{
			coreStarted: false,
			logger:      log.New("backend", "test", "id", 0),
			eventMux:    eventMux,
		}
		msg := makeMsg(SyncNetworkMsg, []byte{})
		addr := common.BytesToAddress([]byte("address"))
		errCh := make(chan error, 1)
		if res, err := b.HandleMsg(addr, msg, errCh); !res || err != nil {
			t.Fatalf("HandleMsg unexpected return")
		}
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-sub.Chan():
			t.Fatalf("not expected message")
		case <-timer.C:
		}
	})

	t.Run("engine running, sync returned", func(t *testing.T) {
		eventMux := new(cmn.TypeMux)
		sub := eventMux.Subscribe(events.SyncEvent{})
		b := &Backend{
			coreStarted: true,
			logger:      log.New("backend", "test", "id", 0),
			eventMux:    eventMux,
		}
		msg := makeMsg(SyncNetworkMsg, []byte{})
		addr := common.BytesToAddress([]byte("address"))
		errCh := make(chan error, 1)
		if res, err := b.HandleMsg(addr, msg, errCh); !res || err != nil {
			t.Fatalf("HandleMsg unexpected return")
		}
		timer := time.NewTimer(2 * time.Second)
		select {
		case <-timer.C:
			t.Fatalf("sync message not posted")
		case <-sub.Chan():
		}
	})
}

// The message of the off chain accountability protocol (0x13) goes to the fault detector as an event, with the
// sender and the error channel; the engine which is not running ignores it without closing the connection.
func TestAccountabilityMessage(t *testing.T) {
	payload := []byte{1, 2, 3}
	sender := common.BytesToAddress([]byte("address"))

	t.Run("engine not running, ignored", func(t *testing.T) {
		eventMux := new(cmn.TypeMux)
		sub := eventMux.Subscribe(events.AccountabilityEvent{})
		b := &Backend{coreStarted: false, logger: log.New("backend", "test"), eventMux: eventMux}
		if res, err := b.HandleMsg(sender, makeMsg(AccountabilityNetworkMsg, payload), make(chan error, 1)); !res || err != nil {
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
		b := &Backend{coreStarted: true, logger: log.New("backend", "test"), eventMux: eventMux}
		errCh := make(chan error, 1)
		if res, err := b.HandleMsg(sender, makeMsg(AccountabilityNetworkMsg, payload), errCh); !res || err != nil {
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
		b := &Backend{coreStarted: true, logger: log.New("backend", "test"), eventMux: eventMux}
		// a list, not bytes
		if res, err := b.HandleMsg(sender, makeMsg(AccountabilityNetworkMsg, []uint{1, 2}), make(chan error, 1)); !res || err != errDecodeFailed {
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
	if code != 5 {
		t.Fatalf("expected 2, got %v", code)
	}
}

func TestNewChainHead(t *testing.T) {
	t.Run("engine not started, error returned", func(t *testing.T) {
		b := &Backend{}

		err := b.NewChainHead()
		if err != ErrStoppedEngine {
			t.Fatalf("expected %v, got %v", ErrStoppedEngine, err)
		}
	})

	t.Run("engine is running, no errors", func(t *testing.T) {
		b := &Backend{
			coreStarted: true,
			eventMux:    new(cmn.TypeMux),
		}

		err := b.NewChainHead()
		if err != nil {
			t.Fatalf("expected <nil>, got %v", err)
		}
	})
}

func makeMsg(msgcode uint64, data interface{}) p2p.Msg {
	size, r, _ := rlp.EncodeToReader(data)
	return p2p.Msg{Code: msgcode, Size: uint32(size), Payload: r}
}
