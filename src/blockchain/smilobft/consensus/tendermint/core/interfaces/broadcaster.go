package interfaces

import (
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
)

type Broadcaster interface {
	// Broadcast sends a message to all validators (include self)
	Broadcast(msg message.Msg)
}
