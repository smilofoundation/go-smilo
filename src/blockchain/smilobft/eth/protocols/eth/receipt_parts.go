package eth

import (
	"errors"
	"fmt"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/p2p"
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

var (
	// partTimeout is how long the node waits for a part, partsTimeout for the whole block.
	partTimeout  = 30 * time.Second
	partsTimeout = 2 * time.Minute

	errNoParts      = errors.New("the peer does not have the receipts of the block")
	errInvalidPart  = errors.New("invalid part of receipts")
	errPartsTimeout = errors.New("no part of receipts in time")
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
	GetReceiptsByHash(common.Hash) types.Receipts
}

// receiptParts is the capability on a node: it pairs its channels with the eth peers.
type receiptParts struct {
	link    *engineLink
	fetches chan struct{} // taken for every block which is being fetched
}

func newReceiptParts() *receiptParts {
	return &receiptParts{
		link:    newChannelLink((*Peer).setPartsRW),
		fetches: make(chan struct{}, partsFetches),
	}
}

// partsChannel is the channel of the capability of one connection.
type partsChannel struct {
	rw      p2p.MsgReadWriter
	node    *receiptParts
	replies chan *receiptsPartPacket  // the part which is waited for
	wanted  map[uint64]wantedReceipts // every request of receipts over eth, protected by the lock of the peer
}

// wantedReceipts is a request of receipts which may have to be fetched in parts.
type wantedReceipts struct {
	first common.Hash // its first block
	req   *Request
}

// setPartsRW gives the peer the channel for receipts in parts (nil takes it away).
func (p *Peer) setPartsRW(rw p2p.MsgReadWriter) {
	p.lock.Lock()
	defer p.lock.Unlock()
	if rw == nil {
		p.parts = nil
		return
	}
	channel := rw.(*partsRW)
	p.parts = channel.channel
}

// partsRW is how the link hands the channel to the peer.
type partsRW struct {
	p2p.MsgReadWriter
	channel *partsChannel
}

// run is the Run function of the capability.
func (n *receiptParts) run(chain partsChain, p *p2p.Peer, rw p2p.MsgReadWriter) error {
	channel := &partsChannel{
		rw:      rw,
		node:    n,
		replies: make(chan *receiptsPartPacket, 1),
		wanted:  make(map[uint64]wantedReceipts),
	}
	_, leave, err := n.link.join(p, &partsRW{rw, channel})
	if err != nil {
		return err
	}
	defer leave()

	// The parts are sent by another goroutine than the one which reads: both sides can be sending. One request is served
	// and one can wait, which is what a peer which waits for the reply before it asks again can have.
	requests := make(chan *getReceiptsPartPacket, 1)
	stop := make(chan struct{})
	defer close(stop)
	go serveReceiptsParts(chain, p, rw, requests, stop)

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

// serveReceiptsParts sends the parts which the peer asks for. It keeps the receipts of the last block asked for, which
// the next request is likely to be about.
func serveReceiptsParts(chain partsChain, p *p2p.Peer, rw p2p.MsgWriter, requests <-chan *getReceiptsPartPacket, stop <-chan struct{}) {
	var (
		hash    common.Hash
		encoded []byte
	)
	for {
		select {
		case req := <-requests:
			if encoded == nil || req.Hash != hash {
				hash, encoded = req.Hash, nil
				if receipts := chain.GetReceiptsByHash(req.Hash); receipts != nil {
					data, err := rlp.EncodeToBytes(receipts)
					// a block whose receipts are smaller fits a reply of eth
					if err == nil && len(data) > receiptsPartSize && len(data) <= maxReceiptsInParts {
						encoded = data
					}
				}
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

// fetch gets the receipts of one block in parts. It is called by one goroutine at a time for a channel.
func (c *partsChannel) fetch(hash common.Hash, term <-chan struct{}) (types.Receipts, error) {
	deadline := time.NewTimer(partsTimeout)
	defer deadline.Stop()

	select {
	case c.node.fetches <- struct{}{}:
		defer func() { <-c.node.fetches }()
	case <-term:
		return nil, errDisconnected
	case <-deadline.C:
		return nil, errPartsTimeout
	}

	var (
		data []byte // grows with what arrives: the size which a peer says is not trusted with memory
		size uint64
		id   = uint64(time.Now().UnixNano())
	)
	for first := true; first || uint64(len(data)) < size; first = false {
		id++
		if err := p2p.Send(c.rw, getReceiptsPartMsg, &getReceiptsPartPacket{RequestId: id, Hash: hash, Offset: uint64(len(data))}); err != nil {
			return nil, err
		}
		part, err := c.wait(id, term, deadline.C)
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
func (c *partsChannel) wait(id uint64, term <-chan struct{}, deadline <-chan time.Time) (*receiptsPartPacket, error) {
	timeout := time.NewTimer(partTimeout)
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

// wantInParts keeps the first block of a request of receipts, for the case that the reply has none.
func (p *Peer) wantInParts(req *Request, hashes []common.Hash) {
	p.lock.Lock()
	defer p.lock.Unlock()
	if p.parts != nil && len(hashes) > 0 {
		p.parts.wanted[req.id] = wantedReceipts{first: hashes[0], req: req}
	}
}

// takeWantedInParts returns the channel and what was asked for with a request, once.
func (p *Peer) takeWantedInParts(id uint64) (*partsChannel, wantedReceipts, bool) {
	p.lock.Lock()
	defer p.lock.Unlock()
	if p.parts == nil {
		return nil, wantedReceipts{}, false
	}
	wanted, ok := p.parts.wanted[id]
	delete(p.parts.wanted, id)
	return p.parts, wanted, ok
}
