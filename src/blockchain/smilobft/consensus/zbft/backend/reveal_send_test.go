package backend

import (
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/cmn/fixsizecache"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

// fakePeer counts the reveals it is sent; fail makes the send fail.
type fakePeer struct {
	name  string
	sent  atomic.Int32
	fail  atomic.Bool
	cache *fixsizecache.Cache
}

func (p *fakePeer) Send(uint64, interface{}) error { return nil }
func (p *fakePeer) SendRaw(code uint64, _ []byte) error {
	if code != message.RevealNetworkMsg {
		return errors.New("not a reveal")
	}
	if p.fail.Load() {
		return errors.New("down")
	}
	p.sent.Add(1)
	return nil
}
func (p *fakePeer) Cache() *fixsizecache.Cache { return p.cache }
func (p *fakePeer) String() string             { return p.name }

// fakeNet is a broadcaster with a list of peers (the router of the engine channel needs the list).
type fakeNet struct{ peers []consensus.Peer }

func (n *fakeNet) AllPeers() []consensus.Peer { return n.peers }
func (n *fakeNet) FindPeers([]common.Address) map[common.Address]consensus.Peer {
	return nil
}
func (n *fakeNet) FindPeer(common.Address) (consensus.Peer, bool) { return nil, false }
func (n *fakeNet) CommitteeEnodes() []*enode.Node                 { return nil }

// waitSent waits for the sends in flight to end.
func waitSent(t *testing.T, sb *Backend) {
	t.Helper()
	require.Eventually(t, func() bool {
		busy := false
		sb.revealSending.Range(func(_, _ interface{}) bool { busy = true; return false })
		return !busy
	}, 5*time.Second, time.Millisecond)
}

// A reveal is sent to a peer once in revealResend, not once for good: a peer which is behind drops a reveal of an epoch it has not reached,
// and what a send gave it is not known. A send which failed is tried at the next round, one which worked is not repeated at once.
func TestRevealIsSentAgainToAPeerWhichDroppedIt(t *testing.T) {
	a := &fakePeer{name: "a", cache: fixsizecache.New(10, 10, fixsizecache.HashKey)}
	b := &fakePeer{name: "b", cache: fixsizecache.New(10, 10, fixsizecache.HashKey)}
	sb := &Backend{logger: log.Root(), Broadcaster: &fakeNet{peers: []consensus.Peer{a, b}}}
	raw := []byte("a reveal")
	hash := crypto.Keccak256Hash(raw)

	b.fail.Store(true)
	sb.sendReveal(raw, hash, common.Address{})
	waitSent(t, sb)
	require.Equal(t, int32(1), a.sent.Load())
	require.Equal(t, int32(0), b.sent.Load(), "the send failed")

	// at once again: a was sent it a moment ago; b failed, so it is tried
	b.fail.Store(false)
	sb.sendReveal(raw, hash, common.Address{})
	waitSent(t, sb)
	require.Equal(t, int32(1), a.sent.Load(), "not repeated before the resend time")
	require.Equal(t, int32(1), b.sent.Load(), "a failed send is tried at the next round")

	// after the resend time both are sent it again (a peer which dropped it has it now)
	old := time.Now().Add(-2 * revealResend)
	sb.revealSentAt.Range(func(k, _ interface{}) bool { sb.revealSentAt.Store(k, old); return true })
	sb.sendReveal(raw, hash, common.Address{})
	waitSent(t, sb)
	require.Equal(t, int32(2), a.sent.Load())
	require.Equal(t, int32(2), b.sent.Load())
}

// The pool tells whether it has a reveal of an epoch, and gives the reveals of an epoch as copies.
func TestRevealPoolEpochItems(t *testing.T) {
	p := newRevealPool()
	require.False(t, p.has(3))
	require.True(t, p.add(3, 1, []byte{1, 2, 3}))
	require.False(t, p.add(3, 1, []byte{9}), "one reveal of a member in an epoch")
	require.True(t, p.has(3))
	require.False(t, p.has(4))
	items := p.epochItems(3)
	require.Equal(t, map[uint64][]byte{1: {1, 2, 3}}, items)
	items[1][0] = 7
	require.Equal(t, []byte{1, 2, 3}, p.get(3, 1), "a copy")
}

// The reveals of an epoch are for the committee they were checked against: when the committee of the epoch is another (a recovery fork) the
// pool drops them, so the proposer does not put a reveal of the members which are gone in a block (the block would be invalid).
func TestRevealPoolDropsTheRevealsOfAnotherCommittee(t *testing.T) {
	member := func(b byte) types.CommitteeMember {
		return types.CommitteeMember{Address: common.Address{b}, ConsensusKeyBytes: []byte{b}}
	}
	old := &types.Committee{Members: []types.CommitteeMember{member(1), member(2)}}
	same := &types.Committee{Members: []types.CommitteeMember{member(1), member(2)}}
	fork := &types.Committee{Members: []types.CommitteeMember{member(3)}}
	p := newRevealPool()
	p.align(5, old)
	require.True(t, p.add(5, 0, []byte{1}))
	p.align(5, same)
	require.NotNil(t, p.get(5, 0), "the same committee keeps its reveals")
	p.align(5, fork)
	require.Nil(t, p.get(5, 0), "the committee of the fork has not the reveals of the old one")
	require.True(t, p.add(5, 0, []byte{9}), "the new member can reveal at the index of the old one")
	p.align(6, old)
	require.True(t, p.add(6, 1, []byte{2}))
	p.align(5, fork)
	require.NotNil(t, p.get(6, 1), "another epoch is not touched")
}

func TestRevealPoolRemoveAndNearRecovery(t *testing.T) {
	p := newRevealPool()
	require.True(t, p.add(4, 2, []byte{1}))
	p.remove(4, 2)
	require.Nil(t, p.get(4, 2))
	p.remove(9, 9) // nothing there: no panic
	require.True(t, p.add(4, 2, []byte{2}), "a removed reveal can be made again")

	sb := &Backend{zbft: &params.ZBFTConfig{RecoveryForks: []params.ZBFTRecoveryFork{{Block: 100}}}}
	require.True(t, sb.nearRecovery(100, 0))
	require.True(t, sb.nearRecovery(90, 10))
	require.True(t, sb.nearRecovery(110, 10))
	require.False(t, sb.nearRecovery(89, 10))
	require.False(t, sb.nearRecovery(111, 10))
	require.False(t, (&Backend{zbft: &params.ZBFTConfig{}}).nearRecovery(5, 1000))
}
