package router

import (
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/cmn/fixsizecache"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

type fakePeer struct {
	name  string
	cache *fixsizecache.Cache
	mu    sync.Mutex
	sent  int
}

func newFakePeer(name string) *fakePeer {
	return &fakePeer{name: name, cache: fixsizecache.New(97, 5, fixsizecache.HashKey)}
}
func (p *fakePeer) Send(uint64, interface{}) error { return nil }
func (p *fakePeer) Cache() *fixsizecache.Cache     { return p.cache }
func (p *fakePeer) String() string                 { return p.name }
func (p *fakePeer) SendRaw(uint64, []byte) error   { p.mu.Lock(); p.sent++; p.mu.Unlock(); return nil }
func (p *fakePeer) count() int                     { p.mu.Lock(); defer p.mu.Unlock(); return p.sent }

type fakeFinder struct {
	peers  []*fakePeer
	byAddr map[common.Address]*fakePeer
}

func (f *fakeFinder) FindPeers([]common.Address) map[common.Address]consensus.Peer { return nil }
func (f *fakeFinder) FindPeer(a common.Address) (consensus.Peer, bool) {
	p, ok := f.byAddr[a]
	return p, ok
}
func (f *fakeFinder) CommitteeEnodes() []*enode.Node { return nil }
func (f *fakeFinder) AllPeers() []consensus.Peer {
	out := make([]consensus.Peer, len(f.peers))
	for i, p := range f.peers {
		out[i] = p
	}
	return out
}

// In the fanout mode a message goes to k peers, chosen among the peers which do not have it, never to the peer it came from, and a
// peer gets it once.
func TestFanoutForward(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	self := crypto.PubkeyToAddress(key.PublicKey)
	r := Setup(key, self, log.New())
	finder := &fakeFinder{byAddr: map[common.Address]*fakePeer{}}
	for i := 0; i < 10; i++ {
		finder.peers = append(finder.peers, newFakePeer(string(rune('a'+i))))
	}
	from := common.HexToAddress("0xf0")
	finder.byAddr[from] = finder.peers[0]
	r.SetBroadcaster(finder)
	msg := message.Fake{FakeCode: message.PrevoteCode, FakeHash: common.HexToHash("0x01"), FakePayload: []byte{1}}

	total := func() int {
		n := 0
		for _, p := range finder.peers {
			n += p.count()
		}
		return n
	}
	r.SetFanout(3)
	r.Forward(nil, msg, from, nil)
	require.Eventually(t, func() bool { return total() == 3 }, time.Second, 5*time.Millisecond)
	require.Zero(t, finder.peers[0].count(), "never to the peer which sent it")
	// the same message again goes to other peers (the ones which have it are skipped), until all have it
	for i := 0; i < 5; i++ {
		r.Forward(nil, msg, from, nil)
	}
	require.Eventually(t, func() bool { return total() == 9 }, time.Second, 5*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	require.Equal(t, 9, total(), "nine peers have it: each got it once, the sender's peer never")
	for i, p := range finder.peers {
		require.LessOrEqual(t, p.count(), 1, "peer %d", i)
	}
	// a message of our own goes to the peers too, the sender is not excluded
	own := message.Fake{FakeCode: message.PrevoteCode, FakeHash: common.HexToHash("0x02"), FakePayload: []byte{2}}
	r.Forward(nil, own, self, nil)
	require.Eventually(t, func() bool { return total() == 9+3 }, time.Second, 5*time.Millisecond)
}
