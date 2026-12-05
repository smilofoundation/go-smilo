package interfaces

import (
	"context"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/types"
	autonity "go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0120"
)

type Tendermint interface {
	Start(ctx context.Context, contract *autonity.ProtocolContracts)
	Stop()
	CurrentHeightMessages() []*message.Message
	CoreState() types.TendermintState
}
