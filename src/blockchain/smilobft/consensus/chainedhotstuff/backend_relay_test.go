package chainedhotstuff

import (
	"sync"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/params"
)

// fakePeer records what the backend sends it.
type fakePeer struct {
	consensus.Peer
	mu   sync.Mutex
	got  [][]byte
	code uint64
}

func (p *fakePeer) Send(code uint64, data interface{}) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.code = code
	p.got = append(p.got, data.([]byte))
	return nil
}

func (p *fakePeer) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.got)
}

// fakeNet is the peers of a node.
type fakeNet struct {
	consensus.Broadcaster
	peers map[common.Address]*fakePeer
}

func (n *fakeNet) FindPeers(targets []common.Address) map[common.Address]consensus.Peer {
	out := map[common.Address]consensus.Peer{}
	for _, a := range targets {
		if p, ok := n.peers[a]; ok {
			out[a] = p
		}
	}
	return out
}

// IsPeer and Forward of the backend: the peers among the validators, none of the ones left out, and neither needs the lock which
// Start holds while the core starts.
func TestBackendForwardsToThePeers(t *testing.T) {
	v := []common.Address{{1}, {2}, {3}, {4}, {5}}
	b := &Backend{logger: log.New(), config: &params.ChainedHotStuffConfig{Validators: v}, address: v[0]}
	b.done, b.queues = make(chan struct{}), map[common.Address]chan []byte{}
	net := &fakeNet{peers: map[common.Address]*fakePeer{v[1]: {}, v[2]: {}, v[3]: {}}}
	b.SetBroadcaster(net)
	c := &chainBackend{b: b}

	b.mu.Lock() // as Start holds it
	assert.True(t, c.IsPeer(v[1]))
	assert.False(t, c.IsPeer(v[4]), "a validator which is not a peer")
	assert.False(t, c.IsPeer(common.Address{9}), "an address which is not a validator")
	done := make(chan struct{})
	go func() {
		assert.NoError(t, c.Forward([]byte{7}, v[1], v[4]))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		b.mu.Unlock()
		t.Fatal("Forward waits for the lock which Start holds")
	}
	b.mu.Unlock()

	// to the peers which are not left out: v[2] and v[3]; not to v[1] (left out), v[4] (not a peer) nor this node
	require.Eventually(t, func() bool { return net.peers[v[2]].count() == 1 && net.peers[v[3]].count() == 1 }, 5*time.Second, 5*time.Millisecond)
	time.Sleep(50 * time.Millisecond)
	assert.Equal(t, 0, net.peers[v[1]].count())
	assert.Equal(t, uint64(engineMsg), net.peers[v[2]].code)
	require.NoError(t, b.Stop())

	// without a broadcaster nobody is a peer
	none := &chainBackend{b: &Backend{logger: log.New(), config: &params.ChainedHotStuffConfig{Validators: v}, address: v[0]}}
	assert.False(t, none.IsPeer(v[1]))
}
