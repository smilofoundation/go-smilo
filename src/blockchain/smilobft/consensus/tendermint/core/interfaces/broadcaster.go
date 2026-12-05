package interfaces

import (
	"context"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/messageutils"
)

type Broadcaster interface {
	// Broadcast sends a message to all validators (include self)
	Broadcast(ctx context.Context, msg *messageutils.Message)
}
