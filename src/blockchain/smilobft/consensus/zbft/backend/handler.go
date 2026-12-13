package backend

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math"
	"time"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/events"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/helpers"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/params"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/metrics"
	"go-smilo/src/blockchain/smilobft/crypto/autcrypto"
)

type UnhandledMsg struct {
	addr common.Address
	msg  p2p.Msg
}

var (
	// errDecodeFailed is returned when decode message fails
	errDecodeFailed = errors.New("fail to decode tendermint message")
	// errJailed is returned when a consensus message is discarded because the signer is jailed
	ErrJailed    = errors.New("signer is jailed")
	ErrNotFuture = errors.New("message is not future height anymore")
	// ErrTooFarInFuture is returned when a message is so far in the future that it is not relevant for this node
	ErrTooFarInFuture = errors.New("message is too far in the future")

	TotalMessageReceivedBg = metrics.NewRegisteredMeter("acn/handler/message/received", nil)  // total message received
	MessageProcessedBg     = metrics.NewRegisteredMeter("acn/handler/message/processed", nil) // total message processed
)

// Protocol implements consensus.Handler.Protocol
func (sb *Backend) Protocol() (protocolName string, extraMsgCodes uint64) {
	if sb.zbft.EngineTransport() {
		// the messages of the consensus go over the engine channel of the eth protocol (codes 0x11 to 0x15, the ones of the ACN, and
		// 0x16 for the reveals of the beacon)
		return "zbft", 6
	}
	// no message code: the messages of the consensus go over the consensus network (ACN), not over the eth protocol
	return "tendermint", 0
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
	if msg.Code < message.ProposeNetworkMsg || msg.Code > message.RevealNetworkMsg {
		return false, nil
	}

	switch msg.Code {
	case message.RevealNetworkMsg:
		if !sb.zbft.EngineTransport() || !sb.zbft.Terms() {
			return true, nil
		}
		return true, sb.handleReveal(sender, msg)
	case message.ProposeNetworkMsg:
		return handleConsensusMsg(sb, sender, msg, errCh, new(message.Propose))
	case message.PrevoteNetworkMsg:
		return handleConsensusMsg(sb, sender, msg, errCh, new(message.Prevote))
	case message.PrecommitNetworkMsg:
		return handleConsensusMsg(sb, sender, msg, errCh, new(message.Precommit))
	case message.SyncNetworkMsg:
		if !sb.coreRunning.Load() {
			sb.logger.Debug("Sync message received but core not running")
			return true, nil // we return nil as we don't want to shut down the connection if core is stopped
		}
		if sb.IsJailed(sender) {
			sb.logger.Debug("Ignoring sync message from jailed validator", "from", sender)
			return true, ErrJailed
		}
		var data []byte
		if err := msg.Decode(&data); err != nil {
			// this error will freeze peer for 30 seconds by according to dev p2p protocol.
			return true, errDecodeFailed
		}
		// handle the msg in an individual go routine, the rate limiter will handle DoS attack vectors.
		go sb.syncPeer(data, sender, errCh)

	case message.AccountabilityNetworkMsg:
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
		if sb.zbft.EngineTransport() {
			// a node which does not run the core still spreads what it has checked
			if err := sb.relayMsg(sender, p2pMsg, hash, msg); err != nil {
				return true, err
			}
		}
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
	// TODO: Due to a race condition a message that is considered as future could become current,
	// but remain stuck into the future message buffer forever (Lorenzo: I think this got addressed with the ErrNotFuture, verify)
	currentHeight := sb.core.Height().Uint64()
	if msg.H() > currentHeight {
		sb.logger.Debug("Saving future height consensus message for later", "msgHeight", msg.H(), "coreHeight", currentHeight)
		err := sb.saveFutureMsg(currentHeight, msg, errCh, sender)
		// if we receive `ErrNotFuture`, keep processing the message as it is now a current height message
		if err == nil || !errors.Is(err, ErrNotFuture) {
			return true, err
		}
	}
	// if the height is so old that it is not useful even for accountability, discard it right away. No need to waste resources on this.
	accountabilityParams, err := sb.blockchain.AccountabilityParamsByHeight(currentHeight)
	if err == nil {
		if helpers.IsHeightExpired(currentHeight, msg.H(), accountabilityParams.Range.Uint64()) { //nolint:typecheck
			return true, nil
		}
	} else {
		// this should not happen unless the node has aggressive state pruning in place
		sb.logger.Error("Failed to fetch accountability params", "height", currentHeight, "err", err)
		// handle message anyways
	}

	return sb.handleDecodedMsg(msg, errCh, sender)
}

func (sb *Backend) handleDecodedMsg(msg message.Msg, errCh chan<- error, sender common.Address) (bool, error) {
	committee, err := sb.BlockChain().CommitteeByHeight(msg.H())
	if err != nil {
		// since this is not a future message, we should always have the committee of the height.
		sb.logger.Crit("Missing committee for non-future consensus message", "height", msg.H())
	}

	// assign power and bls signer key
	if err := msg.PreValidate(committee, true); err != nil {
		return true, err
	}

	disseminated := false // unless proposal, messages are not early disseminated

	// if the sender is jailed, discard its messages
	switch m := msg.(type) {
	case *message.Propose:
		if sb.IsJailed(m.Signer()) {
			sb.logger.Debug("Ignoring proposal from jailed validator", "address", m.Signer())
			return true, ErrJailed
		}

		// early Validation for proposals, so we can forward them to other peers
		if err := msg.Validate(); err != nil {
			return true, err
		}

		// current height proposals --> early dissemination
		if sb.core.Height().Uint64() == msg.H() {
			go sb.Gossip(committee, msg, sender)
			disseminated = true
		}
	case *message.Prevote, *message.Precommit:
		vote := m.(message.Vote)
		allJailed := true
		vote.Signers().ForEachDistinctSigner(func(signerIndex int) {
			signer := committee.Members[signerIndex].Address
			if !sb.IsJailed(signer) {
				allJailed = false
			}
		})
		// unless all signers are jailed, we still process aggregates
		if allJailed {
			sb.logger.Debug("Vote message contains only signatures from jailed validators, ignoring message", "signers", vote.Signers().String())
			return true, ErrJailed
		}
	default:
		sb.logger.Crit("Tendermint backend processing unknown message")
	}

	sb.Post(events.UnverifiedMessageEvent{
		Message:      msg,
		ErrCh:        errCh,
		Sender:       sender,
		Posted:       time.Now(),
		Disseminated: disseminated,
	})
	return true, nil
}

func (sb *Backend) saveFutureMsg(myHeight uint64, msg message.Msg, errCh chan<- error, sender common.Address) error {
	// create event that will be re-injected in handleDecodedMsg when we reach the correct height
	e := &events.UnverifiedMessageEvent{
		Message: msg,
		ErrCh:   errCh,
		Sender:  sender,
	}
	h := msg.H()

	sb.future.Lock()
	defer sb.future.Unlock()

	if sb.isFutureMsgTooFar(myHeight, h) {
		return ErrTooFarInFuture
	}

	// this if deals with a possible race condition where a message is considered future, however core changes height and process the future messages
	// before `msg` is stored into the future message buffer. Without this if `msg` would get stuck into the future message store until we change height again.
	if h <= sb.future.lastProcessedHeight {
		return ErrNotFuture
	}

	if h < sb.future.minHeight {
		sb.future.minHeight = h
	}
	if h > sb.future.maxHeight {
		sb.future.maxHeight = h
	}
	sb.future.messages[h] = append(sb.future.messages[h], e)
	sb.future.size++

	// if needed, drop heights until we are back under the threshold
	for sb.future.size > maxFutureMsgs {
		maxHeightEvs, ok := sb.future.messages[sb.future.maxHeight]
		sb.logger.Debug("deleting excess future height messages", "height", sb.future.maxHeight)
		if ok {
			sb.future.size -= uint64(len(maxHeightEvs))
			// remove messages from knowMessages cache so they can be received again
			go func(evs []*events.UnverifiedMessageEvent) {
				for _, e := range evs {
					sb.knownMessages.Remove(e.Message.Hash())
				}
			}(maxHeightEvs)
			delete(sb.future.messages, sb.future.maxHeight)
		}
		// The highest height left is searched in the map: counting down from the dropped one walks every height
		// of a hole, which is as long as the distance between the heights of two messages (a message of the height
		// 2^40 held the lock for that many steps).
		if len(sb.future.messages) == 0 {
			sb.future.minHeight = math.MaxUint64
			sb.future.maxHeight = 0
			break
		}
		sb.future.maxHeight = 0
		for height := range sb.future.messages {
			if height > sb.future.maxHeight {
				sb.future.maxHeight = height
			}
		}

		// TODO: might want to remove this once we are sure everything works as intended
		if sb.future.maxHeight < sb.future.minHeight-1 {
			log.Crit("inconsistent state in future message buffer")
		}
	}
	return nil
}

// futureHeightThreshold is the number of heights ahead of the core up to which every future message is buffered: the
// node can be that many blocks behind after the time it needs to boot.
func futureHeightThreshold(config *params.ChainConfig) uint64 {
	blockPeriod := uint64(1)
	if config != nil && config.ZBFT != nil && config.ZBFT.BlockPeriod > 0 {
		blockPeriod = config.ZBFT.BlockPeriod
	}
	return uint64(params.BootingTime / (time.Duration(blockPeriod) * time.Second))
}

// isFutureMsgTooFar tells whether a message of height `msgHeight` is useless for a node whose core is at `myHeight`.
// Messages up to `future.heightThreshold` heights ahead are always kept. Further ones are kept only if they belong to
// the current epoch or to the next one: a validator which is in the committee of the next epoch cannot be in the one
// after it, because of the omission accountability. The others are discarded: they would fill the buffer for nothing.
// The caller holds the future lock, which guards the epoch info cached here.
func (sb *Backend) isFutureMsgTooFar(myHeight, msgHeight uint64) bool {
	if msgHeight <= myHeight+sb.future.heightThreshold {
		return false
	}
	// the genesis block is committed before the consensus starts, so the core height is at least 1
	if myHeight == 0 {
		return false
	}
	// the epoch info is read at most once per epoch
	if sb.future.nextEpochBlock == 0 || sb.future.nextEpochBlock < myHeight-1 {
		epochInfo, err := sb.EpochByHeight(myHeight - 1)
		if err != nil {
			// not being able to tell is not a reason to stop the node nor to drop the message: the size of the buffer is bounded
			sb.logger.Error("cannot read the epoch info to check a future message", "height", myHeight-1, "err", err)
			return false
		}
		epochPeriod, err := sb.blockchain.EpochPeriodByHeight(myHeight - 1)
		if err != nil {
			sb.logger.Error("cannot read the epoch period to check a future message", "height", myHeight-1, "err", err)
			return false
		}
		sb.future.nextEpochBlock = epochInfo.NextEpochBlock.Uint64()
		sb.future.epochPeriod = epochPeriod.Uint64()
	}
	return msgHeight > sb.future.nextEpochBlock+sb.future.epochPeriod
}

// re-inject future height messages
func (sb *Backend) ProcessFutureMsgs(height uint64) {
	sb.future.Lock()
	defer sb.future.Unlock()

	// shortcircuit if:
	// - we have no future messages
	// - minimum future height is greater than height
	if sb.future.size == 0 || sb.future.minHeight > height {
		return
	}

	// process future messages up to current height
	for h := sb.future.minHeight; h <= height; h++ {
		evs, ok := sb.future.messages[h]
		// there might be holes in heights in the future messages
		if ok {
			sb.logger.Debug("processing future height messages", "height", h, "n", len(sb.future.messages[h]))
			for _, e := range evs {
				// TODO: consider sending the err to ErrCh for future height messages as well
				sb.handleDecodedMsg(e.Message, e.ErrCh, e.Sender)
				sb.future.size--
			}
			delete(sb.future.messages, h)
		}
	}

	// This value might be different wrt the actual minimum in the map (because of holes in future msg heights)
	// however it is always going to be <= actualMinimum, so it is fine (even though not optimal)
	sb.future.minHeight = height + 1
	sb.future.lastProcessedHeight = height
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
