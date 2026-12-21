package eth

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// A reply of eth is one message of at most MaxMessageSize, and the receipts of one block can be more: the receipt of the
// finalization of a Tendermint chain has a log for every bonding request of the epoch, and a block of a chain without the
// receipts rule can have any logs which its gas pays. Such a block is left out of a reply of eth, and the node which
// asked fetches its receipts in parts over this capability, `rcpt`, which is next to eth and not a part of it: a node
// which does not run it (go-ethereum, an earlier release) is as before.
//
// The receipts are checked against the receipt root of the header by the sync, as the ones of a reply of eth are.

const (
	partsProtocolName   = "rcpt"
	partsProtocolLength = 2

	getReceiptsPartMsg = 0x00
	receiptsPartMsg    = 0x01

	// receiptsPartSize is the size of one part.
	receiptsPartSize = 4 << 20
	// maxReceiptsInParts is the most the receipts of one block may take to be fetched: 400,000 bonding requests.
	maxReceiptsInParts = 64 << 20
	// partsFetches is the number of blocks which are fetched in parts at the same time, so that peers can not make the
	// node hold more than this many times maxReceiptsInParts.
	partsFetches = 2
)

const (
	// partTimeout is how long the node waits for a part, partsTimeout for the whole block.
	partTimeout  = 30 * time.Second
	partsTimeout = 2 * time.Minute
)

var (
	errNoParts        = errors.New("the peer does not have the receipts of the block")
	errInvalidPart    = errors.New("invalid part of receipts")
	errPartsTimeout   = errors.New("no part of receipts in time")
	errPartsBusy      = errors.New("too many blocks are being fetched in parts")
	errPartsCancelled = errors.New("the receipts are not wanted any more")
	errNoEthPeer      = errors.New("the peer does not run eth")
)

type getReceiptsPartPacket struct {
	RequestId uint64
	Hash      common.Hash
	Offset    uint64
}

type receiptsPartPacket struct {
	RequestId uint64
	Size      uint64 // of the receipts of the block, 0 when the peer does not have them
	Data      []byte // at Offset of the request
}

// partsChain is what the capability needs of the chain.
type partsChain interface {
	GetPublicReceiptsByHash(common.Hash) types.Receipts
}

// receiptParts is the capability on a node. Its channels and the eth peers know each other by the node id: a channel reads
// from its start and waits for nothing, so that a connection which ends before its eth peer passes the handshake, or has
// none, does not stay.
type receiptParts struct {
	lock     sync.Mutex
	channels map[enode.ID]*partsChannel // the connections which run the capability
	peers    map[enode.ID]int           // the eth peers which passed the handshake
	fetches  chan struct{}              // taken for every block which is being fetched

	partTimeout, partsTimeout time.Duration

	// the receipts of the last block served in parts, shared by the connections, dropped when not asked for
	cacheLock sync.Mutex
	cached    common.Hash
	encoded   []byte
	idle      *time.Timer
}

func newReceiptParts() *receiptParts {
	return &receiptParts{
		channels: make(map[enode.ID]*partsChannel),
		peers:    make(map[enode.ID]int),
		fetches:  make(chan struct{}, partsFetches),

		partTimeout:  partTimeout,
		partsTimeout: partsTimeout,
	}
}

// partsChannel is the channel of the capability of one connection.
type partsChannel struct {
	rw      p2p.MsgReadWriter
	replies chan *receiptsPartPacket // the part which is waited for
	turn    chan struct{}            // one fetch at a time: the peer takes one request at a time
}

func newPartsChannel(rw p2p.MsgReadWriter) *partsChannel {
	return &partsChannel{rw: rw, replies: make(chan *receiptsPartPacket, 1), turn: make(chan struct{}, 1)}
}

// accept is called with an eth peer which passed the handshake: the channel of its connection serves it, and it can
// fetch over that channel. The returned function is called when the peer ends.
func (n *receiptParts) accept(peer *Peer) func() {
	id := peer.Node().ID()

	n.lock.Lock()
	n.peers[id]++
	n.lock.Unlock()
	peer.setReceiptParts(n)

	return func() {
		peer.setReceiptParts(nil)
		n.lock.Lock()
		defer n.lock.Unlock()
		if n.peers[id]--; n.peers[id] == 0 {
			delete(n.peers, id)
		}
	}
}

func (n *receiptParts) accepted(id enode.ID) bool {
	n.lock.Lock()
	defer n.lock.Unlock()
	return n.peers[id] > 0
}

func (n *receiptParts) channel(id enode.ID) *partsChannel {
	n.lock.Lock()
	defer n.lock.Unlock()
	return n.channels[id]
}

// speaksEth says whether the node and the peer have a version of eth in common.
func speaksEth(p *p2p.Peer, name string, versions []uint) bool {
	for _, cap := range p.Caps() {
		if cap.Name == name && slices.Contains(versions, cap.Version) {
			return true
		}
	}
	return false
}

// run is the Run function of the capability.
func (n *receiptParts) run(chain partsChain, ethName string, ethVersions []uint, p *p2p.Peer, rw p2p.MsgReadWriter) error {
	// the capability is for the peers of the chain: it does not keep a connection which has no eth
	if !speaksEth(p, ethName, ethVersions) {
		return errNoEthPeer
	}
	id := p.ID()
	channel := newPartsChannel(rw)

	n.lock.Lock()
	n.channels[id] = channel
	n.lock.Unlock()
	defer func() {
		n.lock.Lock()
		defer n.lock.Unlock()
		if n.channels[id] == channel {
			delete(n.channels, id)
		}
	}()

	// The parts are sent by another goroutine than the one which reads: both sides can be sending. One request is served
	// and one can wait, which is what a peer which waits for the reply before it asks again can have.
	requests := make(chan *getReceiptsPartPacket, 1)
	stop := make(chan struct{})
	defer close(stop)
	go n.serve(chain, p, rw, requests, stop)

	for {
		msg, err := rw.ReadMsg()
		if err != nil {
			return err
		}
		if msg.Size > MaxMessageSize {
			msg.Discard()
			return fmt.Errorf("%w: %v > %v", errMsgTooLarge, msg.Size, MaxMessageSize)
		}
		switch msg.Code {
		case getReceiptsPartMsg:
			req := new(getReceiptsPartPacket)
			if err := msg.Decode(req); err != nil {
				return fmt.Errorf("%w: message %v: %v", errDecode, msg, err)
			}
			select {
			case requests <- req:
			default:
				return fmt.Errorf("%w: a part is asked for before the one before was sent", errInvalidPart)
			}
		case receiptsPartMsg:
			part := new(receiptsPartPacket)
			if err := msg.Decode(part); err != nil {
				return fmt.Errorf("%w: message %v: %v", errDecode, msg, err)
			}
			select {
			case channel.replies <- part:
			default: // nothing waits for it: the fetch gave up
			}
		default:
			msg.Discard()
			return fmt.Errorf("%w: %v", errInvalidMsgCode, msg.Code)
		}
	}
}

// serve sends the parts which the peer asks for. A peer which did not pass the handshake of eth gets nothing.
func (n *receiptParts) serve(chain partsChain, p *p2p.Peer, rw p2p.MsgWriter, requests <-chan *getReceiptsPartPacket, stop <-chan struct{}) {
	for {
		select {
		case req := <-requests:
			var encoded []byte
			if n.accepted(p.ID()) {
				encoded = n.encodedReceipts(chain, req.Hash)
			}
			reply := &receiptsPartPacket{RequestId: req.RequestId}
			if req.Offset < uint64(len(encoded)) {
				reply.Size = uint64(len(encoded))
				reply.Data = encoded[req.Offset:min(req.Offset+receiptsPartSize, uint64(len(encoded)))]
			}
			if err := p2p.Send(rw, receiptsPartMsg, reply); err != nil {
				p.Log().Debug("Failed to send a part of receipts", "err", err)
				return
			}
		case <-stop:
			return
		}
	}
}

// encodedReceipts returns the receipts of a block which is served in parts, nil for any other. It keeps those of the last
// block, which the next request is likely to be about, until partsTimeout passes without one.
func (n *receiptParts) encodedReceipts(chain partsChain, hash common.Hash) []byte {
	n.cacheLock.Lock()
	defer n.cacheLock.Unlock()

	if n.encoded == nil || n.cached != hash {
		receipts := chain.GetPublicReceiptsByHash(hash)
		if receipts == nil {
			return nil
		}
		data, err := rlp.EncodeToBytes(receipts)
		// a block whose receipts are smaller than a part fits a reply of eth
		if err != nil || len(data) <= receiptsPartSize || len(data) > maxReceiptsInParts {
			return nil
		}
		n.cached, n.encoded = hash, data
	}
	if n.idle != nil {
		n.idle.Stop()
	}
	n.idle = time.AfterFunc(n.partsTimeout, func() {
		n.cacheLock.Lock()
		defer n.cacheLock.Unlock()
		n.encoded = nil
	})
	return n.encoded
}

// fetch gets the receipts of one block in parts over the channel of a peer. It stops when the peer ends (term) or the
// request is cancelled, and between two parts only: the peer takes one request at a time.
func (n *receiptParts) fetch(c *partsChannel, hash common.Hash, term, cancel <-chan struct{}) (types.Receipts, error) {
	// the wait for a turn and for one of the fetches of the node is not the time of the peer
	waiting := time.NewTimer(n.partsTimeout)
	defer waiting.Stop()
	for _, slot := range []chan struct{}{c.turn, n.fetches} {
		select {
		case slot <- struct{}{}:
			defer func() { <-slot }()
		case <-term:
			return nil, errDisconnected
		case <-cancel:
			return nil, errPartsCancelled
		case <-waiting.C:
			return nil, errPartsBusy
		}
	}
	deadline := time.NewTimer(n.partsTimeout)
	defer deadline.Stop()

	var (
		data []byte // grows with what arrives: the size which a peer says is not trusted with memory
		size uint64
		id   = uint64(time.Now().UnixNano())
	)
	for first := true; first || uint64(len(data)) < size; first = false {
		select {
		case <-cancel:
			return nil, errPartsCancelled
		default:
		}
		id++
		if err := p2p.Send(c.rw, getReceiptsPartMsg, &getReceiptsPartPacket{RequestId: id, Hash: hash, Offset: uint64(len(data))}); err != nil {
			return nil, err
		}
		part, err := c.wait(id, n.partTimeout, term, deadline.C)
		if err != nil {
			return nil, err
		}
		if first {
			if part.Size == 0 {
				return nil, errNoParts
			}
			size = part.Size
		}
		if part.Size != size || size > maxReceiptsInParts || len(part.Data) == 0 || len(part.Data) > receiptsPartSize || uint64(len(data)+len(part.Data)) > size {
			return nil, fmt.Errorf("%w: %d bytes at %d of %d", errInvalidPart, len(part.Data), len(data), part.Size)
		}
		data = append(data, part.Data...)
	}
	var receipts []*types.Receipt
	if err := rlp.DecodeBytes(data, &receipts); err != nil {
		return nil, fmt.Errorf("%w: %v", errInvalidPart, err)
	}
	return receipts, nil
}

// wait returns the part with this request id.
func (c *partsChannel) wait(id uint64, most time.Duration, term <-chan struct{}, deadline <-chan time.Time) (*receiptsPartPacket, error) {
	timeout := time.NewTimer(most)
	defer timeout.Stop()
	for {
		select {
		case part := <-c.replies:
			if part.RequestId == id {
				return part, nil
			} // the late reply to a fetch which gave up
		case <-term:
			return nil, errDisconnected
		case <-timeout.C:
			return nil, errPartsTimeout
		case <-deadline:
			return nil, errPartsTimeout
		}
	}
}

// wantedReceipts is a request of receipts which may have to be fetched in parts.
type wantedReceipts struct {
	first common.Hash // its first block
	req   *Request
}

// setReceiptParts gives the eth peer the capability of the node (nil takes it away).
func (p *Peer) setReceiptParts(n *receiptParts) {
	p.lock.Lock()
	defer p.lock.Unlock()
	p.parts = n
}

// partsChannel returns the capability of the node and the channel of the connection, false when the peer has none.
func (p *Peer) partsChannel() (*receiptParts, *partsChannel, bool) {
	p.lock.RLock()
	n := p.parts
	p.lock.RUnlock()
	if n == nil {
		return nil, nil, false
	}
	c := n.channel(p.Node().ID())
	return n, c, c != nil
}

// wantInParts keeps the first block of a request of receipts, for the case that the reply has none.
func (p *Peer) wantInParts(req *Request, hashes []common.Hash) {
	if _, _, ok := p.partsChannel(); !ok || len(hashes) == 0 {
		return
	}
	p.lock.Lock()
	defer p.lock.Unlock()
	if p.wanted == nil {
		p.wanted = make(map[uint64]wantedReceipts)
	}
	p.wanted[req.id] = wantedReceipts{first: hashes[0], req: req}
}

// takeWantedInParts returns what was asked for with a request, once.
func (p *Peer) takeWantedInParts(id uint64) (wantedReceipts, bool) {
	p.lock.Lock()
	defer p.lock.Unlock()
	wanted, ok := p.wanted[id]
	delete(p.wanted, id)
	return wanted, ok
}
