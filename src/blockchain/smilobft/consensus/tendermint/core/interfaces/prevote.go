package interfaces

import (
	"context"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/messageutils"
)

type Prevoter interface {
	SendPrevote(ctx context.Context, isNil bool)
	HandlePrevote(ctx context.Context, msg *messageutils.Message) error
	LogPrevoteMessageEvent(message string, prevote messageutils.Vote, from, to string)
}
