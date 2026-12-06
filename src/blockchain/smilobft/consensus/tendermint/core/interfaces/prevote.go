package interfaces

import (
	"context"

	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
)

type Prevoter interface {
	SendPrevote(ctx context.Context, isNil bool)
	HandlePrevote(ctx context.Context, msg *message.Prevote) error
	LogPrevoteMessageEvent(message string, prevote *message.Prevote, from, to string)
}
