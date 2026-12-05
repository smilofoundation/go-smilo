package interfaces

import (
	"context"

	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
)

type Broadcaster interface {
	// Broadcast sends a message to all validators (include self)
	SignAndBroadcast(ctx context.Context, msg *message.Message)
}
