package backend

import (
	"bytes"
	"context"
	"errors"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/events"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/p2p"
	"io"
	"io/ioutil"
	"math/big"
	"reflect"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	lru "github.com/hashicorp/golang-lru"
)

const (
	TendermintMsg     = 0x11
	SyncMsg           = 0x12
	AccountabilityMsg = 0x13
	NewBlockMsg       = 0x07
)

type UnhandledMsg struct {
	addr common.Address
	msg  p2p.Msg
}

var (
	// errDecodeFailed is returned when decode message fails
	errDecodeFailed = errors.New("fail to decode tendermint message")
)

// Protocol implements consensus.Handler.Protocol
func (sb *Backend) Protocol() (protocolName string, extraMsgCodes uint64) {
	return "tendermint", 3 //nolint
}

func (sb *Backend) HandleUnhandledMsgs(ctx context.Context) {
	// Checked before a message is taken out of the queue: a drain which is told to
	// stop, for example the one of an earlier start of the engine, must not drop it.
	for ctx.Err() == nil {
		unhandled := sb.pendingMessages.Dequeue()
		if unhandled == nil {
			return
		}

		addr := unhandled.(UnhandledMsg).addr
		msg := unhandled.(UnhandledMsg).msg
		if _, err := sb.HandleMsg(addr, msg, nil); err != nil {
			sb.logger.Error("Could not handle cached message", "err", err)
		}
	}
}

// HandleMsg implements consensus.Handler.HandleMsg
func (sb *Backend) HandleMsg(addr common.Address, msg p2p.Msg, errCh chan<- error) (bool, error) {
	if msg.Code != TendermintMsg && msg.Code != SyncMsg && msg.Code != AccountabilityMsg {
		return false, nil
	}

	sb.coreMu.Lock()
	defer sb.coreMu.Unlock()

	if msg.Code == TendermintMsg {
		if !sb.coreStarted {
			buffer := new(bytes.Buffer)
			if _, err := io.Copy(buffer, msg.Payload); err != nil {
				return true, errDecodeFailed
			}
			savedMsg := msg
			savedMsg.Payload = buffer
			sb.pendingMessages.Enqueue(UnhandledMsg{addr: addr, msg: savedMsg})
			return true, nil //return nil to avoid shutting down connection during block sync.
		}
		var data []byte
		// todo(youssef): this will be decoded again in core, why?
		if err := msg.Decode(&data); err != nil {
			return true, errDecodeFailed
		}
		hash := types.RLPHash(data)
		// Mark peer's message
		ms, ok := sb.recentMessages.Get(addr)
		var m *lru.ARCCache
		if ok {
			m, _ = ms.(*lru.ARCCache)
		} else {
			m, _ = lru.NewARC(inmemoryMessages)
			sb.recentMessages.Add(addr, m)
		}
		m.Add(hash, true)
		// Mark self known message
		if _, ok := sb.knownMessages.Get(hash); ok {
			return true, nil
		}
		sb.knownMessages.Add(hash, true)

		go func() {
			err := sb.eventMux.Post(events.MessageEvent{
				Payload: data,
				ErrCh:   errCh,
			})
			if err != nil {
				log.Error("Could not send sb.eventMux.Post, TendermintMsg", "err", err, "msg", msg.String())
			} else {
				log.Debug("Sent sb.eventMux.Post, TendermintMsg", "msg", msg.String())
			}
		}()
		return true, nil
	}
	if msg.Code == SyncMsg {
		if !sb.coreStarted {
			sb.logger.Debug("Sync message received but core not running")
			return true, nil // we return nil as we don't want to shut down the connection if core is stopped
		}
		sb.logger.Info("Received sync message", "from", addr)
		go func() {
			err := sb.eventMux.Post(events.SyncEvent{Addr: addr})
			if err != nil {
				log.Error("Could not send sb.eventMux.Post, SyncMsg", "err", err, "msg", msg.String())
			} else {
				log.Debug("Sent sb.eventMux.Post, SyncMsg", "msg", msg.String())
			}
		}()

		return true, nil
	}

	if msg.Code == AccountabilityMsg {
		if !sb.coreStarted {
			sb.logger.Debug("Accountability Msg received but core not running")
			return true, nil // we return nil as we don't want to shut down the connection if core is stopped
		}
		var data []byte
		if err := msg.Decode(&data); err != nil {
			// this error will freeze peer for 30 seconds by according to dev p2p protocol.
			return true, errDecodeFailed
		}
		// post the off chain accountability msg to the event handler, let the event handler to handle DoS attack vectors.
		sb.logger.Debug("Received Accountability Msg", "from", addr)
		go func() {
			err := sb.eventMux.Post(events.AccountabilityEvent{Sender: addr, Payload: data, ErrCh: errCh})
			if err != nil {
				log.Error("Could not send sb.eventMux.Post, AccountabilityMsg", "err", err, "msg", msg.String())
			}
		}()
		return true, nil
	}

	if msg.Code == NewBlockMsg {
		log.Debug("Tendermint received NewBlockMsg", "size", msg.Size, "payload.type", reflect.TypeOf(msg.Payload), "sender", addr, "msg", msg.String())
		if reader, ok := msg.Payload.(*bytes.Reader); ok {
			payload, err := ioutil.ReadAll(reader)
			if err != nil {
				return true, err
			}
			reader.Reset(payload)
			defer reader.Reset(payload)
			var request struct {
				Block *types.Block
				TD    *big.Int
			}
			if err := msg.Decode(&request); err != nil {
				log.Debug("Speaker was unable to decode the NewBlockMsg", "error", err, "msg", msg.String())
				return false, nil
			}
			newRequestedBlock := request.Block
			if newRequestedBlock.Header().MixDigest == types.TendermintDigest {
				log.Debug("Speaker already proposed this block", "hash", newRequestedBlock.Hash(), "sender", addr, "msg", msg.String())
				return true, nil
			} else {
				log.Debug("newRequestedBlock.Header().MixDigest != types.BFTDigest", "MixDigest", newRequestedBlock.Header().MixDigest, "TendermintDigest", types.TendermintDigest)
			}
		}
	} else {
		log.Debug("Tendermint received other msg", "msg.Code", msg.Code, "size", msg.Size, "payload.type", reflect.TypeOf(msg.Payload), "sender", addr, "msg", msg.String())

	}

	return false, nil
}

// SetBroadcaster implements consensus.Handler.SetBroadcaster
func (sb *Backend) SetBroadcaster(broadcaster consensus.Broadcaster) {
	sb.Broadcaster = broadcaster
}

func (sb *Backend) NewChainHead() error {
	sb.coreMu.RLock()
	defer sb.coreMu.RUnlock()
	if !sb.coreStarted {
		return ErrStoppedEngine
	}
	go sb.Post(events.CommitEvent{})
	return nil
}
