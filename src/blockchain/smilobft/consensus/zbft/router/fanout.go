package router

import (
	"math/rand"
	"sync/atomic"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
)

// DefaultFanout is the number of peers a consensus message is sent to when the router spreads it at random (the engine transport).
const DefaultFanout = 8

// PeerLister is what the fanout needs of the broadcaster: the peers which run the capability of the engine.
type PeerLister interface {
	AllPeers() []consensus.Peer
}

// SetFanout switches the router to the spreading at random: a message goes to `k` peers chosen among the peers which run the engine
// channel and have not the message, whoever they are. With 0 the router is the one of the consensus network (the committee
// recipients, by address). The committee is not looked up: a node which is not in it relays as well.
func (m *Router) SetFanout(k int) {
	atomic.StoreInt64(&m.fanout, int64(k))
}

// forwardFanout sends the message to k random peers which have not seen it, but never to the peer which sent it to this node.
func (m *Router) forwardFanout(msg message.Msg, sender common.Address, k int) {
	lister, ok := m.peerFinder.(PeerLister)
	if !ok {
		m.logger.Error("Router: the broadcaster cannot list its peers")
		return
	}
	m.recordDistinctHash(msg)
	hash := msg.Hash()
	var from consensus.Peer
	if sender != m.self {
		from, _ = m.peerFinder.FindPeer(sender)
	}
	candidates := make([]consensus.Peer, 0, 16)
	for _, p := range lister.AllPeers() {
		if p == from || p.Cache().Contains(hash) {
			continue
		}
		candidates = append(candidates, p)
	}
	rand.Shuffle(len(candidates), func(i, j int) { candidates[i], candidates[j] = candidates[j], candidates[i] })
	if len(candidates) > k {
		candidates = candidates[:k]
	}
	for _, p := range candidates {
		p.Cache().Add(hash, true)
		go func(p consensus.Peer) {
			if err := p.SendRaw(message.NetworkCodes[msg.Code()], msg.Payload()); err != nil {
				m.logger.Debug("Router: failed to send message", "peer", p.String(), "error", err)
			}
		}(p)
	}
}

// SetSelf is the member which this node is now (a new term key): the messages it sends are its own.
func (m *Router) SetSelf(a common.Address) {
	m.self = a
}
