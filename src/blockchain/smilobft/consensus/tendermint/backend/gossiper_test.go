package backend

import (
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/router"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/router/cache"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/router/mocks"
	"math/big"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/cmn/fixsizecache"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/events"
)

// newTestGossiper is the gossiper of the engine (it sends through the router, since Autonity 1.1.1) of a committee
// which is small enough for the message to go to every member.
func newTestGossiper(ctrl *gomock.Controller, self common.Address, broadcaster consensus.Broadcaster) *Gossiper {
	chain := mocks.NewMockBlockChainProvider(ctrl)
	chain.EXPECT().ClusteringThresholdByHeight(gomock.Any()).Return(big.NewInt(1000), nil).AnyTimes()
	fetcher := mocks.NewMockLatencyProvider(ctrl)
	fetcher.EXPECT().SetBroadcaster(gomock.Any()).AnyTimes()
	peerSelector := mocks.NewMockPeerSelector(ctrl)
	peerSelector.EXPECT().SetBroadcaster(gomock.Any()).AnyTimes()
	rt := router.New(nil, self, cache.New(), fetcher, peerSelector, nil, log.Root())
	rt.SetChain(chain)
	gossiper := NewGossiper(fixsizecache.New(499, 10, fixsizecache.HashKey), self, log.Root(), make(chan struct{}), rt)
	gossiper.SetBroadcaster(broadcaster)
	return gossiper
}

// A gossip hands the message to each peer without waiting for the peer: Autonity 0.14.1 took the limit of 64 sends in
// flight out because a slow peer stopped the whole gossip (and with it the core which called it). With 100 peers which
// do not take the message at once, the gossip has to return, and every peer gets the message once the sends go on.
func TestGossipDoesNotWaitForTheSendsOfThePeers(t *testing.T) {
	const peers = 100
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	committee, keys := committeeAndBlsKeys(peers + 1)
	self := committee.Members[0]
	vote := message.NewPrevote(1, 5, common.HexToHash("0x1234"), makeSigner(keys[0]), &committee.Members[0], committee.Len())

	var sent int32
	release := make(chan struct{})
	broadcaster := consensus.NewMockBroadcaster(ctrl)
	for _, member := range committee.Members[1:] {
		peer := consensus.NewMockPeer(ctrl)
		peer.EXPECT().Cache().Return(fixsizecache.New(499, 10, fixsizecache.HashKey)).AnyTimes()
		peer.EXPECT().SendRaw(message.NetworkCodes[message.PrevoteCode], vote.Payload()).DoAndReturn(func(uint64, []byte) error {
			<-release // a peer which is slow to take the message
			atomic.AddInt32(&sent, 1)
			return nil
		})
		broadcaster.EXPECT().FindPeer(member.Address).Return(peer, true)
	}

	gossiper := newTestGossiper(ctrl, self.Address, broadcaster)

	done := make(chan struct{})
	go func() {
		gossiper.Gossip(committee, vote, self.Address)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("the gossip waits for the sends of the peers")
	}
	require.Equal(t, int32(0), atomic.LoadInt32(&sent), "no peer has taken the message yet")

	close(release)
	require.Eventually(t, func() bool { return atomic.LoadInt32(&sent) == peers }, 5*time.Second, 10*time.Millisecond, "every peer gets the message")
}

// A peer which has the message already is not sent it again, and the local node does not send to itself.
func TestGossipSendsOnlyToThePeersWhichDoNotHaveTheMessage(t *testing.T) {
	ctrl := gomock.NewController(t)
	defer ctrl.Finish()

	committee, keys := committeeAndBlsKeys(3)
	vote := message.NewPrevote(1, 5, common.HexToHash("0x1234"), makeSigner(keys[0]), &committee.Members[0], committee.Len())

	knows := fixsizecache.New(499, 10, fixsizecache.HashKey)
	knows.Add(vote.Hash(), true)
	knowsNot := fixsizecache.New(499, 10, fixsizecache.HashKey)

	sent := make(chan struct{}, 2)
	broadcaster := consensus.NewMockBroadcaster(ctrl)
	peerKnows, peerKnowsNot := consensus.NewMockPeer(ctrl), consensus.NewMockPeer(ctrl)
	peerKnows.EXPECT().Cache().Return(knows).AnyTimes()
	peerKnowsNot.EXPECT().Cache().Return(knowsNot).AnyTimes()
	peerKnowsNot.EXPECT().SendRaw(gomock.Any(), gomock.Any()).DoAndReturn(func(uint64, []byte) error {
		sent <- struct{}{}
		return nil
	}).Times(1)
	broadcaster.EXPECT().FindPeer(committee.Members[1].Address).Return(peerKnows, true)
	broadcaster.EXPECT().FindPeer(committee.Members[2].Address).Return(peerKnowsNot, true)

	gossiper := newTestGossiper(ctrl, committee.Members[0].Address, broadcaster)
	gossiper.Gossip(committee, vote, committee.Members[0].Address)

	select {
	case <-sent:
	case <-time.After(5 * time.Second):
		t.Fatal("the peer which does not have the message was not sent it")
	}
	require.True(t, knowsNot.Contains(vote.Hash()), "the peer is known to have the message now")
	require.True(t, gossiper.KnownMessages().Contains(vote.Hash()), "the message is known to the local node")
}

// The handlers of the p2p layer post each unverified message to the aggregator and wait if its channel is full (they
// did not wait before 0.14.1: each post was a goroutine): the channel holds 5000 messages of a busy round, so that
// the handlers do not stop at a few hundred while the aggregator verifies a batch.
func TestUnverifiedMessagesPostDoesNotBlockWhileTheChannelHasRoom(t *testing.T) {
	_, backend := newBlockChain(1)
	require.NoError(t, backend.Stop()) // nobody takes the messages out

	committee, keys := committeeAndBlsKeys(2)
	vote := message.NewPrevote(1, 5, common.HexToHash("0x1234"), makeSigner(keys[0]), &committee.Members[0], committee.Len())

	done := make(chan struct{})
	go func() {
		for i := 0; i < 4000; i++ {
			backend.Post(events.UnverifiedMessageEvent{Message: vote, Sender: common.Address{1}})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the post of the messages waits while the channel of the aggregator has room")
	}
}
