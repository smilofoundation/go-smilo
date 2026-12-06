package interfaces

import (
	"math/big"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/router/cluster"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/router/ping"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/p2p/enode"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/event"
)

type ClustersProvider interface {
	Clusters() cluster.Clusters
	UpdateClusters(cluster.Clusters)
}

type LatencyProvider interface {
	SetBroadcaster(broadcaster PeerFinder)
	Fetch(validators []common.Address, self common.Address) (map[common.Address]uint, []common.Address, error)
	Pinger() ping.Pinger
	SetPinger(ping.Pinger)
}

type PeerFinder interface {
	FindPeers([]common.Address) map[common.Address]consensus.Peer
	FindPeer(addr common.Address) (consensus.Peer, bool)
	CommitteeEnodes() []*enode.Node
}

type PeerSelector interface {
	SelectPeers(committee *types.Committee, msg message.Msg, from common.Address) ([]common.Address, error)
	SetBroadcaster(broadcaster PeerFinder)
}

type BlockChainProvider interface {
	LatestEpoch() (*types.EpochInfo, error)
	SubscribeEpochHeadEvent(chan<- core.EpochHeadEvent) event.Subscription
	ClusteringThresholdByHeight(height uint64) (*big.Int, error)
}
