package backend

import (
	"bytes"
	"io"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/p2p"
)

// On the engine transport a node which is not running the core (an RPC node, a node which is not in the committee, a validator which is
// still syncing) takes part in the spreading of the consensus messages: it checks a message and sends it on, so the members of the
// committee need no direct connection to each other and the chain does not publish where they are. What it checks is what costs the
// sender something and the relayer little: the height, the committee of the height, the signers of the message and its signature.
// A message which fails is the fault of the peer which sent it (the connection ends); a message of no use is dropped.
const (
	relayRate  = 400.0 // messages a second which one peer may send to be relayed
	relayBurst = 800.0
	// relayHeights is how far ahead of the head a message is relayed: the current height, and a few after it
	relayHeights = 3
)

// relayBudget is a token bucket for each sender.
type relayBudget struct {
	mu      sync.Mutex
	buckets map[common.Address]*relayBucket
}

type relayBucket struct {
	tokens float64
	last   time.Time
}

func newRelayBudget() *relayBudget {
	return &relayBudget{buckets: make(map[common.Address]*relayBucket)}
}

// allow takes a token of the sender, if it has one.
func (b *relayBudget) allow(sender common.Address, now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	bucket := b.buckets[sender]
	if bucket == nil {
		if len(b.buckets) > 1024 { // a sender which is gone is forgotten
			b.buckets = make(map[common.Address]*relayBucket)
		}
		bucket = &relayBucket{tokens: relayBurst, last: now}
		b.buckets[sender] = bucket
	}
	bucket.tokens += now.Sub(bucket.last).Seconds() * relayRate
	if bucket.tokens > relayBurst {
		bucket.tokens = relayBurst
	}
	bucket.last = now
	if bucket.tokens < 1 {
		return false
	}
	bucket.tokens--
	return true
}

// relayMsg checks a consensus message and spreads it. It returns the error of a message which is not valid (the peer is to blame).
// The payload of p2pMsg is left at its start for the one who queues it for the core.
func (sb *Backend) relayMsg(sender common.Address, p2pMsg p2p.Msg, hash common.Hash, msg message.Msg) error {
	if sb.relayKnown.Contains(hash) {
		return nil
	}
	if !sb.relayBudget.allow(sender, time.Now()) {
		sb.logger.Debug("Relay: a peer sends more than its budget", "peer", sender)
		return nil
	}
	reader := p2pMsg.Payload.(*bytes.Reader)
	defer reader.Seek(0, io.SeekStart) //nolint
	if err := p2pMsg.Decode(msg); err != nil {
		return errDecodeFailed
	}
	head := sb.blockchain.CurrentBlock().Number.Uint64()
	if h := msg.H(); h <= head || h > head+relayHeights {
		return nil // already decided, or too far ahead to know its committee
	}
	committee, err := sb.blockchain.CommitteeByHeight(msg.H())
	if err != nil {
		return nil // the committee of the height is not known to this node
	}
	if err := msg.PreValidate(committee, true); err != nil {
		return err
	}
	if err := msg.Validate(); err != nil {
		return err
	}
	sb.relayKnown.Add(hash, true)
	if peer, ok := sb.Broadcaster.FindPeer(sender); ok {
		peer.Cache().Add(hash, true)
	}
	go sb.Gossip(committee, msg, sender)
	return nil
}

// On the engine transport a message is sent to a few peers once, and a peer which connects later, or whose link lost it, has nothing
// to ask: the consensus network of the committee has a request for what is missing (AskSync), here the peers are not known. So every
// node keeps the messages of the heights which are not decided (the ones it has sent or has checked and relayed) and, every
// relayInterval, offers them again to the peers which do not have them: the cache of each peer says what it has, so a message goes
// once to a peer and a peer which has all of them costs a look at its cache.
const (
	relayInterval = 2 * time.Second
	relayKeep     = 4000 // the messages kept: a block of a committee of 200 is 400 of them
)

type relayStore struct {
	sync.Mutex
	msgs  map[common.Hash]message.Msg
	order []common.Hash // oldest first
}

func newRelayStore() *relayStore {
	return &relayStore{msgs: make(map[common.Hash]message.Msg)}
}

// remember keeps a message for the next rounds of the offer.
func (r *relayStore) remember(msg message.Msg) {
	r.Lock()
	defer r.Unlock()
	hash := msg.Hash()
	if _, ok := r.msgs[hash]; ok {
		return
	}
	r.msgs[hash] = msg
	r.order = append(r.order, hash)
	for len(r.order) > relayKeep {
		delete(r.msgs, r.order[0])
		r.order = r.order[1:]
	}
}

// pending are the messages of the heights above `head`.
func (r *relayStore) pending(head uint64) []message.Msg {
	r.Lock()
	defer r.Unlock()
	out := make([]message.Msg, 0, len(r.msgs))
	for _, m := range r.msgs {
		if m.H() > head {
			out = append(out, m)
		}
	}
	return out
}

// offerLoop offers the kept messages again to the peers which lack them, until stopped.
func (sb *Backend) offerLoop(stop <-chan struct{}) {
	ticker := time.NewTicker(relayInterval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			if sb.Broadcaster == nil || sb.blockchain == nil {
				continue
			}
			head := sb.blockchain.CurrentBlock().Number.Uint64()
			for _, msg := range sb.relayStore.pending(head) {
				sb.router.Forward(nil, msg, common.Address{}, nil)
			}
		}
	}
}
