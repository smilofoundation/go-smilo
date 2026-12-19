package eth

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// The engines which gossip their consensus messages over p2p (Sport, SportDAO and Istanbul) did it with one more
// message code on the eth protocol (0x11). That made eth longer than the 17 codes of eth/68, so no go-ethereum node
// could share the eth and snap capabilities with them, and the code is the one of BlockRangeUpdate in eth/69.
//
// Now the eth protocol is plain, and the messages of the engine go over a capability of their own (the name which
// consensus.Handler.Protocol gives, version 1). The engines are not changed: they send and handle the code 0x11,
// and the channel puts the code 0x11 on the wire as code 0 of its capability.
//
// The channel belongs to an eth peer: both capabilities of a connection run in their own goroutine, so the
// channel waits for its eth peer (engineLink pairs them), and the eth peer sends through the channel.

// engineMsgBase is the message code of the first message of the engine, as the engines have it.
const engineMsgBase = 0x11

// engineChannelPairTimeout is how long the channel waits for the eth peer of its connection. The eth handshake
// takes 5 seconds at most.
const engineChannelPairTimeout = 15 * time.Second

// errNoEngineChannel is returned for a message of the engine to a peer which does not run the capability of the
// engine (a go-ethereum node, or a go-smilo node of another engine).
var errNoEngineChannel = errors.New("peer does not run the capability of the consensus engine")

// engineLink pairs the channel of the engine of a connection with its eth peer.
type engineLink struct {
	mu    sync.Mutex
	slots map[enode.ID]*engineSlot
	set   func(*Peer, p2p.MsgReadWriter) // gives the peer the channel, nil takes it away
}

type engineSlot struct {
	set   func(*Peer, p2p.MsgReadWriter)
	peer  *Peer
	rw    p2p.MsgReadWriter
	refs  int           // the eth peer and the channel, the slot goes when both are gone
	ready chan struct{} // closed when the eth peer and the channel are there
	gone  chan struct{} // closed when the eth peer is gone
	isSet bool          // ready is closed
}

func newEngineLink() *engineLink {
	return newChannelLink((*Peer).setEngineRW)
}

// newChannelLink pairs the channels of another capability of a connection with the eth peers: the receipts in parts
// (receipt_parts.go) use it too.
func newChannelLink(set func(*Peer, p2p.MsgReadWriter)) *engineLink {
	return &engineLink{slots: make(map[enode.ID]*engineSlot), set: set}
}

// take returns the slot of the node and counts one more user of it. A slot which has its eth peer (forPeer) or its
// channel already is the one of the connection before, which has not ended yet: the new connection gets a new slot.
// Call with the lock.
func (l *engineLink) take(id enode.ID, forPeer bool) *engineSlot {
	s := l.slots[id]
	if s != nil && ((forPeer && s.peer != nil) || (!forPeer && s.rw != nil)) {
		s = nil
	}
	if s == nil {
		s = &engineSlot{set: l.set, ready: make(chan struct{}), gone: make(chan struct{})}
		l.slots[id] = s
	}
	s.refs++
	return s
}

// drop counts one user less, and removes the slot when there is none. Call with the lock.
func (l *engineLink) drop(id enode.ID, s *engineSlot) {
	s.refs--
	if s.refs == 0 && l.slots[id] == s {
		delete(l.slots, id)
	}
}

// pair hands the channel to the peer once both are there. Call with the lock.
func (s *engineSlot) pair() {
	if s.peer != nil && s.rw != nil && !s.isSet {
		s.set(s.peer, s.rw)
		s.isSet = true
		close(s.ready)
	}
}

// attachPeer is called by the eth peer when it starts. The returned function is called when it ends.
func (l *engineLink) attachPeer(peer *Peer) func() {
	id := peer.Node().ID()

	l.mu.Lock()
	s := l.take(id, true)
	s.peer = peer
	s.pair()
	l.mu.Unlock()

	return func() {
		l.mu.Lock()
		l.set(peer, nil)
		close(s.gone)
		l.drop(id, s)
		l.mu.Unlock()
	}
}

// join waits for the eth peer of the connection of the channel. The returned function is called when the channel ends.
func (l *engineLink) join(p *p2p.Peer, rw p2p.MsgReadWriter) (*Peer, func(), error) {
	id := p.ID()

	l.mu.Lock()
	s := l.take(id, false)
	s.rw = rw
	s.pair()
	l.mu.Unlock()
	leave := func() {
		l.mu.Lock()
		l.drop(id, s)
		l.mu.Unlock()
	}

	select {
	case <-s.ready:
		return s.peer, leave, nil
	case <-s.gone:
		leave()
		return nil, nil, errors.New("the eth peer of the channel ended")
	case <-time.After(engineChannelPairTimeout):
		leave()
		return nil, nil, errors.New("the eth peer of the channel did not start")
	}
}

// run is the Run function of the capability of the engine.
func (l *engineLink) run(handler consensus.Handler, p *p2p.Peer, rw p2p.MsgReadWriter) error {
	id := p.ID()
	peer, leave, err := l.join(p, rw)
	if err != nil {
		return err
	}
	defer leave()

	addr, ok := peer.Address()
	if !ok {
		return fmt.Errorf("no public key found for the peer %s", id.GoString())
	}
	errCh := make(chan error, 1)
	for {
		msg, err := rw.ReadMsg()
		if err != nil {
			return err
		}
		if msg.Size > MaxMessageSize {
			msg.Discard()
			return fmt.Errorf("%w: %v > %v", errMsgTooLarge, msg.Size, MaxMessageSize)
		}
		msg.Code += engineMsgBase
		handled, err := handler.HandleMsg(addr, msg, errCh)
		msg.Discard()
		if err != nil {
			return err
		}
		if !handled {
			return fmt.Errorf("%w: %v", errInvalidMsgCode, msg.Code)
		}
		select {
		case err := <-errCh:
			return err
		default:
		}
	}
}

// setEngineRW gives the peer the channel of the engine (nil takes it away).
func (p *Peer) setEngineRW(rw p2p.MsgReadWriter) {
	p.lock.Lock()
	p.engineRW = rw
	p.lock.Unlock()
}

// HasEngineChannel says whether the peer runs the capability of the engine (a message of the engine can be sent to it).
func (p *Peer) HasEngineChannel() bool {
	_, ok := p.engineChannel()
	return ok
}

// engineChannel returns the channel of the engine of the peer, and false if it has none.
func (p *Peer) engineChannel() (p2p.MsgReadWriter, bool) {
	p.lock.RLock()
	defer p.lock.RUnlock()
	return p.engineRW, p.engineRW != nil
}
