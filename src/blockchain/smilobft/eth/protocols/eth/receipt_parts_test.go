package eth

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

type mapChain map[common.Hash]types.Receipts

func (c mapChain) GetPublicReceiptsByHash(hash common.Hash) types.Receipts { return c[hash] }

func receiptsOfSize(size int) types.Receipts {
	receipts := types.Receipts{{Status: types.ReceiptStatusSuccessful, Logs: []*types.Log{{Data: bytes.Repeat([]byte{7}, size)}}}}
	receipts[0].Bloom = types.CreateBloom(receipts[0])
	return receipts
}

// ethCaps is what a peer of the chain says it runs.
var ethCaps = []p2p.Cap{{Name: "eth", Version: ETH69}, {Name: partsProtocolName, Version: 1}}

// startParts runs the capability for one connection and returns the end of the other node. With accepted, the eth peer of
// the connection passed the handshake.
func startParts(t *testing.T, node *receiptParts, chain partsChain, id enode.ID, accepted bool) (*p2p.MsgPipeRW, <-chan error) {
	t.Helper()
	var (
		ours, other = p2p.MsgPipe()
		peer        = NewPeer(ETH69, p2p.NewPeer(id, "", ethCaps), nil, nil)
		done        = make(chan error, 1)
		leave       = func() {}
	)
	if accepted {
		leave = node.accept(peer)
	}
	go func() { done <- node.run(chain, "eth", []uint{ETH68, ETH69}, p2p.NewPeer(id, "", ethCaps), ours) }()
	t.Cleanup(func() {
		other.Close()
		leave()
		peer.Close()
	})
	return other, done
}

func askPart(t *testing.T, rw p2p.MsgReadWriter, id uint64, hash common.Hash, offset uint64) *receiptsPartPacket {
	t.Helper()
	if err := p2p.Send(rw, getReceiptsPartMsg, &getReceiptsPartPacket{RequestId: id, Hash: hash, Offset: offset}); err != nil {
		t.Fatal(err)
	}
	msg, err := rw.ReadMsg()
	if err != nil {
		t.Fatal(err)
	}
	if msg.Code != receiptsPartMsg || msg.Size > MaxMessageSize {
		t.Fatalf("message %d of %d bytes", msg.Code, msg.Size)
	}
	part := new(receiptsPartPacket)
	if err := msg.Decode(part); err != nil {
		t.Fatal(err)
	}
	if part.RequestId != id {
		t.Fatalf("reply %d to request %d", part.RequestId, id)
	}
	return part
}

// The receipts of a large block are sent in parts which put together are their encoding; a block which fits a reply of
// eth, one which is too large to be fetched and one which the node does not have are answered with nothing.
func TestServeReceiptsParts(t *testing.T) {
	large, huge, small := common.Hash{1}, common.Hash{2}, common.Hash{3}
	chain := mapChain{
		large: receiptsOfSize(receiptsPartSize*2 + 5),
		huge:  receiptsOfSize(maxReceiptsInParts),
		small: receiptsOfSize(1000),
	}
	node := newReceiptParts()
	rw, _ := startParts(t, node, chain, enode.ID{9}, true)
	want, err := rlp.EncodeToBytes(chain[large])
	if err != nil {
		t.Fatal(err)
	}
	var got []byte
	for i := uint64(0); len(got) < len(want); i++ {
		part := askPart(t, rw, i, large, uint64(len(got)))
		if part.Size != uint64(len(want)) || len(part.Data) == 0 || len(part.Data) > receiptsPartSize {
			t.Fatalf("part %d: %d bytes of %d", i, len(part.Data), part.Size)
		}
		got = append(got, part.Data...)
	}
	if !bytes.Equal(got, want) {
		t.Fatal("the parts are not the receipts")
	}
	for name, req := range map[string]struct {
		hash   common.Hash
		offset uint64
	}{
		"past the end": {large, uint64(len(want))},
		"unknown":      {common.Hash{4}, 0},
		"small":        {small, 0},
		"too large":    {huge, 0},
	} {
		if part := askPart(t, rw, 100, req.hash, req.offset); part.Size != 0 || len(part.Data) != 0 {
			t.Errorf("%s: %d bytes of %d", name, len(part.Data), part.Size)
		}
	}
	// a connection whose eth peer did not pass the handshake gets nothing, also of a block which is cached
	stranger, _ := startParts(t, node, chain, enode.ID{8}, false)
	if part := askPart(t, stranger, 101, large, 0); part.Size != 0 {
		t.Errorf("served before the handshake: %d", part.Size)
	}
	// another large block takes the place of the cached one, and the first is read again when it is asked for
	other := common.Hash{5}
	chain[other] = receiptsOfSize(receiptsPartSize + 7)
	if part := askPart(t, rw, 102, other, 0); part.Size <= uint64(receiptsPartSize) || part.Size >= uint64(len(want)) {
		t.Errorf("the other block: %d", part.Size)
	}
	if part := askPart(t, rw, 103, large, 0); part.Size != uint64(len(want)) {
		t.Errorf("asked again: %d", part.Size)
	}
}

// The cached receipts are dropped when they are not asked for.
func TestReceiptsPartsCacheExpires(t *testing.T) {
	node := newReceiptParts()
	node.partsTimeout = 100 * time.Millisecond
	chain := mapChain{{1}: receiptsOfSize(receiptsPartSize + 7)}
	if node.encodedReceipts(chain, common.Hash{1}) == nil {
		t.Fatal("not served")
	}
	cached := func() bool {
		node.cacheLock.Lock()
		defer node.cacheLock.Unlock()
		return node.encoded != nil
	}
	if !cached() {
		t.Fatal("not kept")
	}
	for deadline := time.Now().Add(5 * time.Second); cached(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("still kept")
		}
	}
}

// A connection without eth, or with no version of it which the node has, is not kept by the capability; one which ends is
// forgotten.
func TestReceiptsPartsNeedsEth(t *testing.T) {
	node := newReceiptParts()
	for name, caps := range map[string][]p2p.Cap{
		"only rcpt":       {{Name: partsProtocolName, Version: 1}},
		"another version": {{Name: "eth", Version: 99}, {Name: partsProtocolName, Version: 1}},
	} {
		ours, other := p2p.MsgPipe()
		done := make(chan error, 1)
		go func() {
			done <- node.run(mapChain{}, "eth", []uint{ETH68, ETH69}, p2p.NewPeer(enode.ID{7}, "", caps), ours)
		}()
		select {
		case err := <-done:
			if !errors.Is(err, errNoEthPeer) {
				t.Errorf("%s: %v", name, err)
			}
		case <-time.After(time.Second):
			t.Errorf("%s: the connection is kept", name)
		}
		other.Close()
	}
	// the channel does not wait for the eth peer: a connection which ends before the handshake ends at once
	rw, done := startParts(t, node, mapChain{}, enode.ID{6}, false)
	rw.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("the channel of a closed connection stays")
	}
	if node.channel(enode.ID{6}) != nil {
		t.Error("the channel is not forgotten")
	}
}

// A peer which does not wait for the replies, or sends what the capability does not have, is dropped.
func TestReceiptsPartsMisbehaviour(t *testing.T) {
	for name, send := range map[string]func(rw p2p.MsgReadWriter){
		"asks without waiting": func(rw p2p.MsgReadWriter) {
			for i := uint64(0); i < 4; i++ {
				if p2p.Send(rw, getReceiptsPartMsg, &getReceiptsPartPacket{RequestId: i}) != nil {
					return
				}
			}
		},
		"unknown code": func(rw p2p.MsgReadWriter) { p2p.Send(rw, 0x07, []uint{1}) },
		"bad request":  func(rw p2p.MsgReadWriter) { p2p.Send(rw, getReceiptsPartMsg, []uint{1}) },
		"bad part":     func(rw p2p.MsgReadWriter) { p2p.Send(rw, receiptsPartMsg, []uint{1}) },
		"too long": func(rw p2p.MsgReadWriter) { // well formed, so that only its size is wrong
			p2p.Send(rw, receiptsPartMsg, &receiptsPartPacket{Data: make([]byte, MaxMessageSize+1)})
		},
	} {
		t.Run(name, func(t *testing.T) {
			rw, done := startParts(t, newReceiptParts(), mapChain{}, enode.ID{9}, true)
			go send(rw) // nothing reads the replies
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("ended without an error")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the peer is kept")
			}
		})
	}
}

const (
	testPartTimeout  = 300 * time.Millisecond
	testPartsTimeout = time.Second
)

// fetchFrom fetches from a peer which answers with what answer says, one reply for every request.
func fetchFrom(t *testing.T, answer func(n int, req *getReceiptsPartPacket) []*receiptsPartPacket) (types.Receipts, error) {
	t.Helper()
	ours, other := p2p.MsgPipe()
	t.Cleanup(func() { other.Close() })
	channel := newPartsChannel(ours)
	go func() {
		for n := 0; ; n++ {
			msg, err := other.ReadMsg()
			if err != nil {
				return
			}
			req := new(getReceiptsPartPacket)
			if err := msg.Decode(req); err != nil {
				return
			}
			for _, reply := range answer(n, req) {
				channel.replies <- reply
			}
		}
	}()
	node := newReceiptParts()
	node.partTimeout, node.partsTimeout = testPartTimeout, testPartsTimeout
	return node.fetch(channel, common.Hash{1}, make(chan struct{}), nil)
}

// What a peer sends is checked part by part: it can not make the node take more than it said, or more than the most.
func TestFetchReceiptsParts(t *testing.T) {
	data, err := rlp.EncodeToBytes(receiptsOfSize(100))
	if err != nil {
		t.Fatal(err)
	}
	half := len(data) / 2
	size := uint64(len(data))
	two := func(first, second *receiptsPartPacket) func(int, *getReceiptsPartPacket) []*receiptsPartPacket {
		return func(n int, req *getReceiptsPartPacket) []*receiptsPartPacket {
			reply := first
			if n == 1 {
				reply = second
			}
			if reply == nil || n > 1 {
				return nil
			}
			copied := *reply
			copied.RequestId = req.RequestId
			return []*receiptsPartPacket{&copied}
		}
	}
	good := []*receiptsPartPacket{{Size: size, Data: data[:half]}, {Size: size, Data: data[half:]}}

	receipts, err := fetchFrom(t, two(good[0], good[1]))
	if err != nil || len(receipts) != 1 || len(receipts[0].Logs[0].Data) != 100 {
		t.Fatalf("two parts: %v", err)
	}
	// a reply to a request of before is passed over
	receipts, err = fetchFrom(t, func(n int, req *getReceiptsPartPacket) []*receiptsPartPacket {
		late := &receiptsPartPacket{RequestId: req.RequestId - 1, Size: 3, Data: []byte{1, 2, 3}}
		return []*receiptsPartPacket{late, {RequestId: req.RequestId, Size: size, Data: data}}
	})
	if err != nil || len(receipts) != 1 {
		t.Fatalf("after a late reply: %v", err)
	}

	for name, test := range map[string]struct {
		first, second *receiptsPartPacket
		want          error
	}{
		"nothing":             {&receiptsPartPacket{}, nil, errNoParts},
		"above the most":      {&receiptsPartPacket{Size: maxReceiptsInParts + 1, Data: data}, nil, errInvalidPart},
		"above the part size": {&receiptsPartPacket{Size: receiptsPartSize + 10, Data: make([]byte, receiptsPartSize+1)}, nil, errInvalidPart},
		"more than the size":  {&receiptsPartPacket{Size: 10, Data: data}, nil, errInvalidPart},
		"size changes":        {good[0], &receiptsPartPacket{Size: size + 1, Data: data[half:]}, errInvalidPart},
		"empty part":          {good[0], &receiptsPartPacket{Size: size}, errInvalidPart},
		"not receipts":        {&receiptsPartPacket{Size: 3, Data: []byte{1, 2, 3}}, nil, errInvalidPart},
		"no first reply":      {nil, nil, errPartsTimeout},
		"no second reply":     {good[0], nil, errPartsTimeout},
	} {
		if _, err := fetchFrom(t, two(test.first, test.second)); !errors.Is(err, test.want) {
			t.Errorf("%s: %v, want %v", name, err, test.want)
		}
	}
	// a peer which answers every request in time, a byte at a time, is given up on after the time for the block
	start := time.Now()
	_, err = fetchFrom(t, func(n int, req *getReceiptsPartPacket) []*receiptsPartPacket {
		time.Sleep(testPartTimeout / 3)
		return []*receiptsPartPacket{{RequestId: req.RequestId, Size: 1000, Data: []byte{1}}}
	})
	if !errors.Is(err, errPartsTimeout) || time.Since(start) > 3*testPartsTimeout {
		t.Errorf("a byte at a time: %v after %v", err, time.Since(start))
	}
}

// No more than partsFetches blocks are fetched at once, and one over a connection. One which waits ends with its peer or
// its request, or gives up after the time for a block.
func TestReceiptsPartsFetchLimit(t *testing.T) {
	full := func(node *receiptParts, c *partsChannel) {
		for i := 0; i < partsFetches; i++ {
			node.fetches <- struct{}{}
		}
	}
	turnTaken := func(node *receiptParts, c *partsChannel) { c.turn <- struct{}{} }
	for name, test := range map[string]struct {
		take         func(*receiptParts, *partsChannel)
		term, cancel bool
		want         error
	}{
		"limit, peer ends":         {take: full, term: true, want: errDisconnected},
		"limit, request cancelled": {take: full, cancel: true, want: errPartsCancelled},
		"limit, for long":          {take: full, want: errPartsBusy},
		"turn, request cancelled":  {take: turnTaken, cancel: true, want: errPartsCancelled},
	} {
		ours, other := p2p.MsgPipe()
		node, channel := newReceiptParts(), newPartsChannel(ours)
		node.partsTimeout = 2 * time.Second
		test.take(node, channel)
		term, cancel := make(chan struct{}), make(chan struct{})
		done := make(chan error, 1)
		go func() {
			_, err := node.fetch(channel, common.Hash{1}, term, cancel)
			done <- err
		}()
		select {
		case err := <-done:
			t.Fatalf("%s: a fetch above the limit went on: %v", name, err)
		case <-time.After(200 * time.Millisecond):
		}
		if test.term {
			close(term)
		}
		if test.cancel {
			close(cancel)
		}
		if err := <-done; !errors.Is(err, test.want) {
			t.Errorf("%s: got %v", name, err)
		}
		other.Close()
	}
}

// A fetch whose request is cancelled asks for no further part, and leaves its turn to the next one.
func TestReceiptsPartsFetchCancelled(t *testing.T) {
	ours, other := p2p.MsgPipe()
	defer other.Close()
	node, channel := newReceiptParts(), newPartsChannel(ours)
	cancel := make(chan struct{})
	asked := make(chan uint64, 8)
	go func() {
		for {
			msg, err := other.ReadMsg()
			if err != nil {
				return
			}
			req := new(getReceiptsPartPacket)
			if msg.Decode(req) != nil {
				return
			}
			asked <- req.Offset
			if req.Offset == 0 {
				close(cancel) // while the first part is on its way
			}
			channel.replies <- &receiptsPartPacket{RequestId: req.RequestId, Size: 100, Data: []byte{1}}
		}
	}()
	if _, err := node.fetch(channel, common.Hash{1}, make(chan struct{}), cancel); !errors.Is(err, errPartsCancelled) {
		t.Fatalf("got %v", err)
	}
	if len(asked) != 1 || len(channel.turn) != 0 || len(node.fetches) != 0 {
		t.Fatalf("asked %d times, turn %d, fetches %d", len(asked), len(channel.turn), len(node.fetches))
	}
}

// An empty reply to a request of receipts is followed by a fetch in parts of the first block. What that fetch ends with
// answers the request: the block, nothing when the peer does not have it, and no answer at all from a peer which sends
// something else (it is dropped).
func TestEmptyReplyOfReceiptsIsFetchedInParts(t *testing.T) {
	block, err := rlp.EncodeToBytes(receiptsOfSize(100))
	if err != nil {
		t.Fatal(err)
	}
	for name, test := range map[string]struct {
		part   receiptsPartPacket
		blocks int // in the answer to the request, -1 for no answer
	}{
		"the block":     {receiptsPartPacket{Size: uint64(len(block)), Data: block}, 1},
		"not there":     {receiptsPartPacket{}, 0},
		"something bad": {receiptsPartPacket{Size: 3, Data: []byte{1, 2, 3}}, -1},
		"never the end": {receiptsPartPacket{Size: 3, Data: []byte{1}}, -1}, // and nothing after: the peer is too slow
	} {
		t.Run(name, func(t *testing.T) {
			ours, other := p2p.MsgPipe()
			partsOurs, partsOther := p2p.MsgPipe()
			peer := NewPeer(ETH69, p2p.NewPeer(enode.ID{5}, "", nil), ours, nil)
			defer func() {
				other.Close()
				partsOther.Close()
				peer.Close()
			}()
			node, channel := newReceiptParts(), newPartsChannel(partsOurs)
			node.partTimeout = 200 * time.Millisecond
			node.channels[enode.ID{5}] = channel
			defer node.accept(peer)()
			go func() { // the other node, over rcpt
				msg, err := partsOther.ReadMsg()
				if err != nil {
					return
				}
				req := new(getReceiptsPartPacket)
				if msg.Decode(req) != nil || req.Hash != (common.Hash{1}) {
					return
				}
				part := test.part
				part.RequestId = req.RequestId
				channel.replies <- &part
				for { // further requests are read and not answered
					msg, err := partsOther.ReadMsg()
					if err != nil {
						return
					}
					msg.Discard()
				}
			}()
			go func() { // the other node, over eth: it has nothing to say
				msg, err := other.ReadMsg()
				if err != nil {
					return
				}
				req := new(GetReceiptsPacket)
				if msg.Decode(req) != nil {
					return
				}
				deliverReceipts(peer, req.RequestId, ReceiptsResponse{})
			}()
			sink := make(chan *Response)
			req, err := peer.RequestReceipts([]common.Hash{{1}, {2}}, sink)
			if err != nil {
				t.Fatal(err)
			}
			select {
			case res := <-sink:
				got := *res.Res.(*ReceiptsResponse)
				if len(got) != test.blocks || len(res.Meta.([]common.Hash)) != test.blocks {
					t.Errorf("answered with %d blocks, want %d", len(got), test.blocks)
				}
				res.Done <- nil
				if !req.LongReplyExpected() {
					t.Error("the request is not marked, the sync would time it out")
				}
			case <-time.After(time.Second):
				if test.blocks != -1 {
					t.Error("no answer")
				}
			}
		})
	}
}
