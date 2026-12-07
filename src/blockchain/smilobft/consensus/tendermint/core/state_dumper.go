package core

import (
	"math/big"
	"time"

	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/interfaces"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/core/types"

	"github.com/ethereum/go-ethereum/common"
)

type StateRequestEvent struct {
	StateChan chan interfaces.CoreState
}

// coreStateTimeout bounds the wait for the main loop. A request posted while the
// engine is stopped is never answered.
const coreStateTimeout = 5 * time.Second

// CoreState returns a snapshot of the engine, or an empty one when the engine
// is not running.
func (c *Core) CoreState() interfaces.CoreState {
	// send state dump request. The channel is buffered so that the main loop
	// never blocks on a caller which gave up.
	var e = StateRequestEvent{
		StateChan: make(chan interfaces.CoreState, 1),
	}
	go c.SendEvent(e)
	select {
	case state := <-e.StateChan:
		return state
	case <-time.After(coreStateTimeout):
		return interfaces.CoreState{}
	}
}

// State Dump is handled in the main loop triggered by an event rather than using RLOCK mutex.
func (c *Core) handleStateDump(e StateRequestEvent) {
	state := interfaces.CoreState{
		Client:              c.address,
		BlockPeriod:         c.blockPeriod,
		CurHeightMessages:   msgForDump(c.messages.All()),
		FutureRoundMessages: getFutureRoundMsgs(c),
		// future height msgs are not really a part of core anymore, but we include them in the state dump for completeness sake
		FutureHeightMessages: msgForDump(c.backend.FutureMsgs()),
		// tendermint Core state:
		Height:      c.Height(),
		Round:       c.Round(),
		Step:        uint64(c.step),
		Proposal:    getProposal(c, c.Round()),
		LockedValue: getHash(c.lockedValue),
		LockedRound: c.lockedRound,
		ValidValue:  getHash(c.validValue),
		ValidRound:  c.validRound,

		// committee state
		Committee:       *c.CommitteeSet().Committee().Copy(),
		Proposer:        c.CommitteeSet().GetProposer(c.Round()).Address,
		IsProposer:      c.IsProposer(),
		QuorumVotePower: c.CommitteeSet().Quorum(),
		RoundStates:     getRoundState(c),
		// extra state
		SentProposal:          c.sentProposal,
		SentPrevote:           c.sentPrevote,
		SentPrecommit:         c.sentPrecommit,
		SetValidRoundAndValue: c.setValidRoundAndValue,
		// timer state
		ProposeTimerStarted:   c.proposeTimeout.TimerStarted(),
		PrevoteTimerStarted:   c.prevoteTimeout.TimerStarted(),
		PrecommitTimerStarted: c.precommitTimeout.TimerStarted(),
		// known msgs in case of gossiping.
		KnownMsgHash: c.backend.KnownMsgHash(),
	}

	// The channel is buffered, so this does not block when the caller gave up. It is not
	// closed: a caller which timed out would read a zero value from a closed channel.
	c.logger.Debug("sending Core state msg")
	e.StateChan <- state
}

func getFutureRoundMsgs(c *Core) []*interfaces.MsgForDump {
	c.futureRoundLock.RLock()
	defer c.futureRoundLock.RUnlock()
	result := make([]*interfaces.MsgForDump, 0, len(c.futureRound)) // estimated capacity, can have multiple messages for each round
	for _, evs := range c.futureRound {
		messages := make([]message.Msg, 0, len(evs))
		for _, ev := range evs {
			messages = append(messages, ev.Message())
		}
		result = append(result, msgForDump(messages)...)
	}

	return result
}

func msgForDump(messages []message.Msg) []*interfaces.MsgForDump {
	result := make([]*interfaces.MsgForDump, 0, len(messages))
	for _, m := range messages {
		msg := new(interfaces.MsgForDump)
		msg.Msg = m
		msg.Power = m.Power()
		msg.Hash = m.Hash()

		// in case of haven't decode msg yet, set round and height as -1.
		msg.Round = -1
		msg.Height = big.NewInt(-1)
		msg.Round = m.R()
		msg.Height = big.NewInt(int64(m.H()))
		result = append(result, msg)
	}
	return result
}

func getProposal(c *Core, round int64) *common.Hash {
	if c.messages.GetOrCreate(round).Proposal() != nil && c.messages.GetOrCreate(round).Proposal().Block() != nil {
		v := c.messages.GetOrCreate(round).Proposal().Block().Hash()
		return &v
	}
	return nil
}

func getHash(b *types.Block) *common.Hash {
	if b != nil {
		v := b.Hash()
		return &v
	}
	return nil
}

func getRoundState(c *Core) []interfaces.RoundState {
	rounds := c.messages.GetRounds()
	states := make([]interfaces.RoundState, 0, len(rounds))

	for _, r := range rounds {
		proposal, prevoteState, preCommitState := getVoteState(c.messages, r)
		state := interfaces.RoundState{
			Round:          r,
			Proposal:       proposal,
			PrevoteState:   prevoteState,
			PrecommitState: preCommitState,
		}
		states = append(states, state)
	}
	return states
}

// blockHashes gives the values (the block hashes) of the votes: the messages are prevotes or precommits.
func blockHashes(messages []message.Msg) []common.Hash {
	blockHashes := make([]common.Hash, 0, len(messages))
	for _, m := range messages {
		blockHashes = append(blockHashes, m.(interface{ Value() common.Hash }).Value())
	}
	return blockHashes
}

func getVoteState(s *message.Map, round int64) (common.Hash, []interfaces.VoteState, []interfaces.VoteState) {
	messages := s.GetOrCreate(round)

	p := messages.ProposalHash()
	preVoteValues := blockHashes(messages.AllPrevotes())
	preCommitValues := blockHashes(messages.AllPrecommits())
	prevoteState := make([]interfaces.VoteState, 0, len(preVoteValues))
	precommitState := make([]interfaces.VoteState, 0, len(preCommitValues))

	for _, v := range preVoteValues {
		var s = interfaces.VoteState{
			Value:            v,
			ProposalVerified: s.GetOrCreate(round).IsProposalVerified(),
			VotePower:        s.GetOrCreate(round).PrevotesPower(v),
		}
		prevoteState = append(prevoteState, s)
	}

	for _, v := range preCommitValues {
		var s = interfaces.VoteState{
			Value:            v,
			ProposalVerified: s.GetOrCreate(round).IsProposalVerified(),
			VotePower:        s.GetOrCreate(round).PrecommitsPower(v),
		}
		precommitState = append(precommitState, s)
	}

	return p, prevoteState, precommitState
}
