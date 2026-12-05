package interfaces

import (
	"context"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/messageutils"
	"go-smilo/src/blockchain/smilobft/core/types"
)

type Proposer interface {
	SendProposal(ctx context.Context, p *types.Block)
	HandleProposal(ctx context.Context, msg *messageutils.Message) error
	StopFutureProposalTimer()
	LogProposalMessageEvent(message string, proposal messageutils.Proposal, from, to string)
	HandleNewCandidateBlockMsg(ctx context.Context, candidateBlock *types.Block)
}
