package interfaces

import (
	"context"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
)

type Precommiter interface {
	SendPrecommit(ctx context.Context, isNil bool)
	HandlePrecommit(ctx context.Context, msg *message.Precommit) error
	HandleCommit(ctx context.Context)
	LogPrecommitMessageEvent(message string, precommit *message.Precommit, from, to string)
}
