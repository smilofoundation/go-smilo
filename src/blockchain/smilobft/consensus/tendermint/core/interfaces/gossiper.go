package interfaces

import (
	lru "github.com/hashicorp/golang-lru"

	"github.com/ethereum/go-ethereum/common"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/core/types"
)

type Gossiper interface {
	Gossip(committee types.Committee, message message.Msg)
	AskSync(header *types.Header)
	SetBroadcaster(broadcaster consensus.Broadcaster)
	Broadcaster() consensus.Broadcaster
	RecentMessages() *lru.ARCCache
	KnownMessages() *lru.ARCCache
	Address() common.Address
	UpdateStopChannel(chan struct{})
}
