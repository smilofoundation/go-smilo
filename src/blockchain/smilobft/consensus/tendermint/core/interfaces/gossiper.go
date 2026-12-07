package interfaces

import (
	"go-smilo/src/blockchain/smilobft/cmn/fixsizecache"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/core/types"

	"github.com/ethereum/go-ethereum/common"
)

type Gossiper interface {
	Gossip(committee *types.Committee, message message.Msg, sender common.Address)
	AskSync(committee *types.Committee, syncMsg *message.AskSyncMsg, clusteringThreshold int64) error
	SlowGossip(committee *types.Committee, message message.Msg, sender common.Address, clusteringThreshold int64)
	SetBroadcaster(broadcaster consensus.Broadcaster)
	Broadcaster() consensus.Broadcaster
	KnownMessages() *fixsizecache.Cache
	Address() common.Address
	UpdateStopChannel(chan struct{})
}
