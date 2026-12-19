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

func (c mapChain) GetReceiptsByHash(hash common.Hash) types.Receipts { return c[hash] }

func receiptsOfSize(size int) types.Receipts {
	receipts := types.Receipts{{Status: types.ReceiptStatusSuccessful, Logs: []*types.Log{{Data: bytes.Repeat([]byte{7}, size)}}}}
	receipts[0].Bloom = types.CreateBloom(receipts[0])
	return receipts
}

// startParts runs the capability for one connection and returns the end of the other node.
func startParts(t *testing.T, chain partsChain) (*p2p.MsgPipeRW, <-chan error) {
	t.Helper()
	var (
		node        = newReceiptParts()
		id          = enode.ID{9}
		ours, other = p2p.MsgPipe()
		peer        = NewPeer(ETH69, p2p.NewPeer(id, "", nil), nil, nil)
		done        = make(chan error, 1)
		detach      = node.link.attachPeer(peer)
	)
	go func() { done <- node.run(chain, p2p.NewPeer(id, "", nil), ours) }()
	t.Cleanup(func() {
		other.Close()
		detach()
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
	rw, _ := startParts(t, chain)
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
	// the block asked for before is read again after another one
	if part := askPart(t, rw, 101, large, 0); part.Size != uint64(len(want)) {
		t.Errorf("asked again: %d", part.Size)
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
			rw, done := startParts(t, mapChain{})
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

// fetchFrom fetches from a peer which answers with what answer says, one reply for every request.
func fetchFrom(t *testing.T, answer func(n int, req *getReceiptsPartPacket) []*receiptsPartPacket) (types.Receipts, error) {
	t.Helper()
	ours, other := p2p.MsgPipe()
	t.Cleanup(func() { other.Close() })
	channel := &partsChannel{rw: ours, node: newReceiptParts(), replies: make(chan *receiptsPartPacket, 1)}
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
	return channel.fetch(common.Hash{1}, make(chan struct{}))
}

// What a peer sends is checked part by part: it can not make the node take more than it said, or more than the most.
func TestFetchReceiptsParts(t *testing.T) {
	oldPart, oldAll := partTimeout, partsTimeout
	partTimeout, partsTimeout = 300*time.Millisecond, time.Second
	defer func() { partTimeout, partsTimeout = oldPart, oldAll }()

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
	slow := partTimeout / 3
	_, err = fetchFrom(t, func(n int, req *getReceiptsPartPacket) []*receiptsPartPacket {
		time.Sleep(slow)
		return []*receiptsPartPacket{{RequestId: req.RequestId, Size: 1000, Data: []byte{1}}}
	})
	if !errors.Is(err, errPartsTimeout) || time.Since(start) > 3*partsTimeout {
		t.Errorf("a byte at a time: %v after %v", err, time.Since(start))
	}
}

// No more than partsFetches blocks are fetched at once; one which waits ends with its peer.
func TestReceiptsPartsFetchLimit(t *testing.T) {
	ours, other := p2p.MsgPipe()
	defer other.Close()
	node := newReceiptParts()
	for i := 0; i < partsFetches; i++ {
		node.fetches <- struct{}{}
	}
	channel := &partsChannel{rw: ours, node: node, replies: make(chan *receiptsPartPacket, 1)}
	term := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		_, err := channel.fetch(common.Hash{1}, term)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("a fetch above the limit went on: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	close(term)
	if err := <-done; !errors.Is(err, errDisconnected) {
		t.Fatalf("got %v", err)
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
			channel := &partsChannel{rw: partsOurs, node: newReceiptParts(), replies: make(chan *receiptsPartPacket, 1), wanted: map[uint64]wantedReceipts{}}
			peer.setPartsRW(&partsRW{partsOurs, channel})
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
