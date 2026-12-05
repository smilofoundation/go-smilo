package interfaces

import (
	"context"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/messageutils"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/types"
	autonity "go-smilo/src/blockchain/smilobft/contracts/autonity_tendermint_0101"
)

type Tendermint interface {
	Start(ctx context.Context, contract *autonity.Contract)
	Stop()
	GetCurrentHeightMessages() []*messageutils.Message
	CoreState() types.TendermintState
}
