package interfaces

import (
	"github.com/ethereum/go-ethereum/common"
	"go-smilo/src/blockchain/smilobft/cmn/fixsizecache"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/core/types"
)

type Gossiper interface {
	Gossip(committee types.Committee, message message.Msg)
	AskSync(header *types.Header)
	SetBroadcaster(broadcaster consensus.Broadcaster)
	Broadcaster() consensus.Broadcaster
	KnownMessages() *fixsizecache.Cache
	Address() common.Address
	UpdateStopChannel(chan struct{})
}
