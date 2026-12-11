package eth

import (
	"math/big"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/forkid"
	"go-smilo/src/blockchain/smilobft/eth/protocols/eth"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// An eth/69 peer says its latest block, no total difficulty: the sync takes the difference of the numbers to ours.
// Ahead is above ours, at the same number equal, behind below. An eth/68 peer says its total difficulty.
func TestPeerTD(t *testing.T) {
	ours := big.NewInt(100) // the total difficulty of our head, at number 70

	newPeer := func(version uint) *eth.Peer {
		rw, _ := p2p.MsgPipe()
		p := eth.NewPeer(version, p2p.NewPeer(enode.ID{1}, "", nil), rw, nil)
		return p
	}
	p69 := newPeer(eth.ETH69)
	defer p69.Close()
	for _, test := range []struct {
		latest uint64
		want   int64
	}{{75, 105}, {70, 100}, {69, 99}, {0, 30}} {
		p69.SetBlockRange(eth.BlockRangeUpdatePacket{LatestBlock: test.latest, LatestBlockHash: [32]byte{1}})
		assert.Equal(t, test.want, peerTD(p69, 70, ours).Int64(), "peer at block %d", test.latest)
	}
	assert.Equal(t, int64(100), ours.Int64(), "our total difficulty is not changed")

	p68 := newPeer(eth.ETH68)
	defer p68.Close()
	p68.SetHead([32]byte{1}, big.NewInt(555))
	assert.Equal(t, int64(555), peerTD(p68, 70, ours).Int64())
}

// The node tells its eth/69 peers when its head moves: they get no block announcements.
func TestBlockRangeUpdatesAreSent(t *testing.T) {
	handler := newTestHandlerWithBlocks(8)
	defer handler.close()

	p2pSrc, p2pSink := p2p.MsgPipe()
	defer p2pSrc.Close()
	defer p2pSink.Close()
	src := eth.NewPeer(eth.ETH69, p2p.NewPeerPipe(enode.ID{1}, "", nil, p2pSrc), p2pSrc, handler.txpool)
	sink := eth.NewPeer(eth.ETH69, p2p.NewPeerPipe(enode.ID{2}, "", nil, p2pSink), p2pSink, handler.txpool)
	defer src.Close()
	defer sink.Close()
	go handler.handler.runEthPeer(sink, func(peer *eth.Peer) error {
		return eth.Handle((*ethHandler)(handler.handler), peer)
	})
	// the remote side shakes hands as a node of the same chain at its head
	genesis := handler.chain.Genesis()
	require.NoError(t, src.Handshake(1, nil, [32]byte{}, genesis.Hash(), forkid.NewIDWithChain(handler.chain), forkid.NewFilter(handler.chain), rangeOf(handler.chain)))

	updates := make(chan eth.BlockRangeUpdatePacket, 16)
	go func() {
		for {
			msg, err := p2pSrc.ReadMsg()
			if err != nil {
				return
			}
			if msg.Code == eth.BlockRangeUpdateMsg {
				var u eth.BlockRangeUpdatePacket
				if msg.Decode(&u) == nil {
					updates <- u
				}
			}
			msg.Discard()
		}
	}()
	// wait until the peer is registered, then move the head of the chain
	for deadline := time.Now().Add(5 * time.Second); handler.handler.peers.len() == 0; time.Sleep(10 * time.Millisecond) {
		require.True(t, time.Now().Before(deadline), "the peer was not registered")
	}
	head := handler.chain.GetBlockByNumber(handler.chain.CurrentBlock().Number.Uint64())
	blocks, _ := core.GenerateChain(handler.chain.Config(), head, ethash.NewFaker(), handler.db, 2, nil)
	_, err := handler.chain.InsertChain(blocks)
	require.NoError(t, err)

	want := blocks[len(blocks)-1]
	for {
		select {
		case u := <-updates:
			if u.LatestBlock == want.NumberU64() {
				assert.Equal(t, want.Hash(), u.LatestBlockHash)
				assert.Equal(t, uint64(0), u.EarliestBlock)
				return
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no block range update for block %d", want.NumberU64())
		}
	}
}
