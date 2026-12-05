package interfaces

import (
	"context"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/core/types"
)

type Proposer interface {
	SendProposal(ctx context.Context, p *types.Block)
	HandleProposal(ctx context.Context, msg *message.Message) error
	StopFutureProposalTimer()
	LogProposalMessageEvent(message string, proposal *message.Proposal, from, to string)
	HandleNewCandidateBlockMsg(ctx context.Context, candidateBlock *types.Block)
}
