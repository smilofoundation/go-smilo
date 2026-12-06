package backend

import (
	"bytes"
	"context"
	"errors"
	"io"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/metrics"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/events"
	"go-smilo/src/blockchain/smilobft/crypto/autcrypto"
	"go-smilo/src/blockchain/smilobft/p2p"
)

const (
	ProposeNetworkMsg        uint64 = 0x11
	PrevoteNetworkMsg        uint64 = 0x12
	PrecommitNetworkMsg      uint64 = 0x13
	SyncNetworkMsg           uint64 = 0x14
	AccountabilityNetworkMsg uint64 = 0x15
)

type UnhandledMsg struct {
	addr common.Address
	msg  p2p.Msg
}

var (
	// errDecodeFailed is returned when decode message fails
	errDecodeFailed = errors.New("fail to decode tendermint message")
	NetworkCodes    = map[uint8]uint64{
		message.ProposalCode:  ProposeNetworkMsg,
		message.PrevoteCode:   PrevoteNetworkMsg,
		message.PrecommitCode: PrecommitNetworkMsg,
	}
	TotalMessageReceivedBg = metrics.NewRegisteredMeter("acn/handler/message/received", nil)  // total message received
	MessageProcessedBg     = metrics.NewRegisteredMeter("acn/handler/message/processed", nil) // total message processed
)

// Protocol implements consensus.Handler.Protocol
func (sb *Backend) Protocol() (protocolName string, extraMsgCodes uint64) {
	return "tendermint", 5 //nolint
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
func (sb *Backend) HandleMsg(sender common.Address, msg p2p.Msg, errCh chan<- error) (bool, error) {
	if msg.Code < ProposeNetworkMsg || msg.Code > AccountabilityNetworkMsg {
		return false, nil
	}

	switch msg.Code {
	case ProposeNetworkMsg:
		return handleConsensusMsg(sb, sender, msg, errCh, new(message.Propose))
	case PrevoteNetworkMsg:
		return handleConsensusMsg(sb, sender, msg, errCh, new(message.Prevote))
	case PrecommitNetworkMsg:
		return handleConsensusMsg(sb, sender, msg, errCh, new(message.Precommit))
	case SyncNetworkMsg:
		if !sb.coreRunning.Load() {
			sb.logger.Debug("Sync message received but core not running")
			return true, nil // we return nil as we don't want to shut down the connection if core is stopped
		}
		sb.logger.Debug("Received sync message", "from", sender)
		go sb.Post(events.SyncEvent{Addr: sender})
	case AccountabilityNetworkMsg:
		if !sb.coreRunning.Load() {
			sb.logger.Debug("Accountability Msg received but core not running")
			return true, nil // we return nil as we don't want to shut down the connection if core is stopped
		}
		var data []byte
		if err := msg.Decode(&data); err != nil {
			// this error will freeze peer for 30 seconds by according to dev p2p protocol.
			return true, errDecodeFailed
		}

		// post the off chain accountability msg to the event handler, let the event handler to handle DoS attack vectors.
		sb.logger.Debug("Received Accountability Msg", "from", sender)
		go sb.Post(events.AccountabilityEvent{Sender: sender, Payload: data, ErrCh: errCh})
	default:
		return false, nil
	}

	return true, nil
}

// handleConsensusMsg decodes a proposal, a prevote or a precommit into msg (a new, empty message of the kind of the
// network message code) and hands it to the core. (Upstream types it with generics.)
func handleConsensusMsg(sb *Backend, sender common.Address, p2pMsg p2p.Msg, errCh chan<- error, msg message.Msg) (bool, error) {
	// we type cast it to byte.Reader because that's the only reader
	// type we expect here
	bReader := p2pMsg.Payload.(*bytes.Reader)
	hash, err := autcrypto.HashFromReader(bReader)
	if err != nil {
		log.Error("Failed to hash payload", "error", err)
		return true, err
	}
	TotalMessageReceivedBg.Mark(1)
	if sb.knownMessages.Contains(hash) {
		return true, nil
	}
	MessageProcessedBg.Mark(1)
	bReader.Seek(0, io.SeekStart)
	p2pMsg.Payload = bReader
	if !sb.coreRunning.Load() {
		sb.pendingMessages.Enqueue(UnhandledMsg{addr: sender, msg: p2pMsg})
		return true, nil // return nil to avoid shutting down connection during block sync.
	}

	// Mark peer's message as known.
	peer, ok := sb.Broadcaster.FindPeer(sender)
	if !ok {
		sb.logger.Error("message received from unknown peer", "sender", sender)
		return false, nil
	}
	if !peer.Cache().Contains(hash) {
		peer.Cache().Add(hash, true)
	}

	sb.knownMessages.Add(hash, true)
	if err := p2pMsg.Decode(msg); err != nil {
		sb.logger.Error("Error decoding consensus message", "err", err)
		return true, err
	}
	// if the message is for a future height wrt to consensus engine, buffer it
	// it will be re-injected into the handleDecodedMsg function at the right height
	if msg.H() > sb.core.Height().Uint64() {
		sb.logger.Debug("Saving future height consensus message for later", "msgHeight", msg.H(), "coreHeight", sb.core.Height().Uint64())
		sb.saveFutureMsg(msg, errCh, sender)
		return true, nil
	}
	return sb.handleDecodedMsg(msg, errCh, sender)
}

func (sb *Backend) handleDecodedMsg(msg message.Msg, errCh chan<- error, sender common.Address) (bool, error) {
	header := sb.BlockChain().GetHeaderByNumber(msg.H() - 1)
	if header == nil {
		// since this is not a future message, we should always have the header of the parent block.
		sb.logger.Crit("Missing parent header for non-future consensus message", "height", msg.H())
	}

	// assign power and bls signer key
	if err := msg.PreValidate(header); err != nil {
		return true, err
	}

	// if the sender is jailed, discard its messages
	switch m := msg.(type) {
	case *message.Propose:
		if sb.IsJailed(m.Signer()) {
			sb.logger.Debug("Ignoring proposal from jailed validator", "address", m.Signer())
			// this one is tricky. Ideally yes, we want to disconnect the sender but we can't
			// really assume that all the other committee members have the same view on the
			// jailed validator list before gossip, that is risking then to disconnect honest nodes.
			// This needs to verified though. Returning nil for the time being.
			return true, nil
		}
	case *message.Prevote, *message.Precommit:
		vote := m.(message.Vote)
		for _, signerIndex := range vote.Signers().FlattenUniq() {
			signer := header.Committee[signerIndex].Address
			if sb.IsJailed(signer) {
				sb.logger.Debug("Vote message contains signature from jailed validator, ignoring message", "address", signer)
				// same
				return true, nil
			}
		}
	default:
		sb.logger.Crit("Tendermint backend processing unknown message")
	}

	go sb.Post(events.UnverifiedMessageEvent{
		Message: msg,
		ErrCh:   errCh,
		Sender:  sender,
		Posted:  time.Now(),
	})
	return true, nil
}

func (sb *Backend) saveFutureMsg(msg message.Msg, errCh chan<- error, sender common.Address) {
	// create event that will be re-injected in handleDecodedMsg when we reach the correct height
	e := &events.UnverifiedMessageEvent{
		Message: msg,
		ErrCh:   errCh,
		Sender:  sender,
	}
	h := msg.H()

	sb.futureLock.Lock()
	defer sb.futureLock.Unlock()

	if h < sb.futureMinHeight {
		sb.futureMinHeight = h
	}
	if h > sb.futureMaxHeight {
		sb.futureMaxHeight = h
	}
	sb.future[h] = append(sb.future[h], e)
	sb.futureSize++

	// if needed, drop heights until we are back under the threshold
	for sb.futureSize > maxFutureMsgs {
		maxHeightEvs, ok := sb.future[sb.futureMaxHeight]
		sb.logger.Debug("deleting excess future height messages", "height", sb.futureMaxHeight)
		if ok {
			sb.futureSize -= uint64(len(maxHeightEvs))
			// remove messages from knowMessages cache so they can be received again
			//TODO(lorenzo) refinements, not sure whether it is really worth it to do in a go routine
			go func(evs []*events.UnverifiedMessageEvent) {
				for _, e := range evs {
					sb.knownMessages.Remove(e.Message.Hash())
				}
			}(maxHeightEvs)
			delete(sb.future, sb.futureMaxHeight)
		}
		// This value might be different wrt the actual maximum in the map (because of holes in future msg heights)
		// however it is always going to be >= actualMaximum, so it is fine
		sb.futureMaxHeight--

		// TODO(lorenzo) refinements, might want to remove this once we are sure everything works as intended
		if sb.futureMaxHeight < sb.futureMinHeight-1 {
			log.Crit("inconsistent state in future message buffer")
		}
	}
}

// re-inject future height messages
func (sb *Backend) ProcessFutureMsgs(height uint64) {
	sb.futureLock.Lock()
	defer sb.futureLock.Unlock()

	// shortcircuit if:
	// - we have no future messages
	// - minimum future height is greater than height
	if sb.futureSize == 0 || sb.futureMinHeight > height {
		return
	}

	// process future messages up to current height
	for h := sb.futureMinHeight; h <= height; h++ {
		evs, ok := sb.future[h]
		// there might be holes in heights in the future messages
		if ok {
			sb.logger.Debug("processing future height messages", "height", h, "n", len(sb.future[h]))
			for _, e := range evs {
				sb.handleDecodedMsg(e.Message, e.ErrCh, e.Sender)
				sb.futureSize--
			}
			delete(sb.future, h)
		}
	}

	// This value might be different wrt the actual minimum in the map (because of holes in future msg heights)
	// however it is always going to be <= actualMinimum, so it is fine (even though not optimal)
	sb.futureMinHeight = height + 1
}

// SetBroadcaster implements consensus.Handler.SetBroadcaster
func (sb *Backend) SetBroadcaster(broadcaster consensus.Broadcaster) {
	sb.Broadcaster = broadcaster
	sb.gossiper.SetBroadcaster(broadcaster)
}

// SetEnqueuer implements consensus.Handler.SetEnqueuer
func (sb *Backend) SetEnqueuer(enqueuer consensus.Enqueuer) {
	sb.Enqueuer = enqueuer
}

func (sb *Backend) NewChainHead() error {
	if !sb.coreRunning.Load() {
		return ErrStoppedEngine
	}
	go sb.Post(events.CommitEvent{})
	return nil
}
