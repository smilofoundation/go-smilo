package core

import (
	"context"
	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/internal/lazylog"
	"math/big"
	"math/rand"
	"sync"
	"sync/atomic" // nolint
	"time"

	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/constants"
	com "go-smilo/src/blockchain/smilobft/consensus/zbft/core/committee"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/interfaces"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/events"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/metrics"
)

// channel size between core and other modules (i.e. aggregator)
const EventQueueSize = 1000

const timeoutRandomizationBoundary = int(5 * time.Second)

// New creates a Tendermint consensus Core
func New(backend interfaces.Backend, services *interfaces.Services, address common.Address, logger log.Logger) *Core {
	messagesMap := message.NewMap()
	roundMessage := messagesMap.GetOrCreate(0)
	c := &Core{
		blockPeriod:            1, // todo: retrieve it from contract
		address:                address,
		logger:                 logger,
		backend:                backend,
		futureRound:            make(map[int64][]events.MessageEvent),
		futurePower:            make(map[int64]*message.AggregatedPower),
		pendingCandidateBlocks: make(map[uint64]*types.Block),
		stopped:                make(chan struct{}, 4),
		committee:              nil,
		messages:               messagesMap,
		lockedRound:            -1,
		validRound:             -1,
		curRoundMessages:       roundMessage,
		proposeTimeout:         NewTimeout(Propose, logger),
		lotteryTimeout:         NewTimeout(Propose, logger),
		detector:               newDetector(),
		prevoteTimeout:         NewTimeout(Prevote, logger),
		precommitTimeout:       NewTimeout(Precommit, logger),
		newHeight:              time.Now(),
		newRound:               time.Now(),
		stepChange:             time.Now(),
		syncState:              &SyncState{},
	}
	c.SetDefaultHandlers()
	if services != nil {
		c.broadcaster = services.Broadcaster(c)
		c.prevoter = services.Prevoter(c)
		c.precommiter = services.Precommiter(c)
		c.proposer = services.Proposer(c)
	}
	return c
}

// SetBlockPeriod sets the block period of the chain (go-smilo takes it from its chain
// configuration, where Autonity's core has it fixed to 1 until it reads it from the contract).
func (c *Core) SetBlockPeriod(period uint64) {
	if period != 0 {
		c.blockPeriod = period
	}
}

func (c *Core) SetDefaultHandlers() {
	c.broadcaster = &Broadcaster{c}
	c.prevoter = &Prevoter{c}
	c.precommiter = &Precommiter{c}
	c.proposer = &Proposer{c}
}

type SyncState struct {
	lastLivenessTime atomic.Int64
	timeOut          atomic.Int64
}

func (s *SyncState) setLastLivenessTime(t time.Time) {
	s.lastLivenessTime.Store(t.UnixNano())
}

func (s *SyncState) getLastLivenessTime() time.Time {
	return time.Unix(0, s.lastLivenessTime.Load())
}

func (s *SyncState) setSyncTimeout(d time.Duration) {
	s.timeOut.Store(int64(d))
}

func (s *SyncState) getSyncTimeout() time.Duration {
	return time.Duration(s.timeOut.Load())
}

// updateSyncTimeout is called to adjust the sync timeout according to the dynamic timeouts of tendermint steps.
func (s *SyncState) updateSyncTimeout(timeout time.Duration) {
	// if a round timer is greater than the current sync timeout, update the sync timeout
	// this ensures that if we progress of rounds ( >> 0), we won't flood the network uselessly with ask-syncs
	if timeout > s.getSyncTimeout() {
		// as tendermint can generate nil prevote/precomit after round timeout,
		// thus we add a few buffer seconds to reduce unnecessary ask-syncs.
		s.setSyncTimeout(addRandomness(timeout + constants.AskSyncBufferTime))
	}
}

type Core struct {
	blockPeriod uint64
	address     common.Address
	logger      log.Logger

	backend interfaces.Backend
	cancel  context.CancelFunc

	stateEventSub       *cmn.TypeMuxSubscription
	messageEventCh      chan events.MessageEvent
	candidateBlockCh    chan events.NewCandidateBlockEvent
	committedCh         chan events.CommitEvent
	timeoutEventSub     *cmn.TypeMuxSubscription
	futureProposalTimer *time.Timer
	stopped             chan struct{}
	syncState           *SyncState

	// map[Height]UnminedBlock
	pendingCandidateBlocks map[uint64]*types.Block

	//
	// Tendermint FSM state fields
	//

	// used to ensure that the aggregator can get the correct power values by calling Power, VotesPower, VotesPowerFor
	roundChangeMu sync.Mutex
	stateMu       sync.RWMutex
	height        *big.Int
	round         int64
	// save current epoch, updated on epoch rotation.
	epoch     *types.EpochInfo
	committee interfaces.Committee
	// height, round, committeeSet and lastHeader are the ONLY guarded fields.
	// everything else MUST be accessed only by the main thread.
	step             Step
	stepChange       time.Time
	curRoundMessages *message.RoundMessages
	messages         *message.Map

	// future round messages are accessed also by the backend (to sync other peers) and the aggregator.
	// they need a lock.
	futureRound     map[int64][]events.MessageEvent
	futurePower     map[int64]*message.AggregatedPower // power cache for future value msgs (per round)
	futureRoundLock sync.RWMutex

	sentProposal          bool
	sentPrevote           bool
	sentPrecommit         bool
	setValidRoundAndValue bool

	wal         WAL // the log of the height in progress (nil: none)
	walState    *WALState
	walLoaded   bool   // the log was read since the process started
	walBroken   bool   // the log cannot be read or written: nothing is signed
	walLockLost uint64 // the height whose locked block cannot be read back: nothing is signed at it
	lockedRound int64
	validRound  int64
	lockedValue *types.Block
	validValue  *types.Block

	proposeTimeout   *Timeout
	lotteryTimeout   *Timeout // the window of the collection of the proposals of the lottery
	ticket           *lotteryTicket
	detector         *Detector // the equivocations seen this height
	prevoteTimeout   *Timeout
	precommitTimeout *Timeout

	// End of Tendermint FSM fields

	// tendermint behaviour interfaces, can be used in customizing the behaviours
	// during malicious testing
	broadcaster interfaces.Broadcaster
	prevoter    interfaces.Prevoter
	precommiter interfaces.Precommiter
	proposer    interfaces.Proposer

	// these timestamps are used to compute metrics for tendermint
	newHeight          time.Time
	newRound           time.Time
	currBlockTimeStamp time.Time
}

func (c *Core) Prevoter() interfaces.Prevoter {
	return c.prevoter
}

func (c *Core) Precommiter() interfaces.Precommiter {
	return c.precommiter
}

func (c *Core) Proposer() interfaces.Proposer {
	return c.proposer
}

func (c *Core) Address() common.Address {
	return c.address
}

func (c *Core) Step() Step {
	return c.step
}

func (c *Core) Post(ev interface{}) {
	switch ev := ev.(type) {
	case events.CommitEvent:
		c.committedCh <- ev
	case events.NewCandidateBlockEvent:
		c.candidateBlockCh <- ev
	case events.MessageEvent:
		c.messageEventCh <- ev
	}
}

func (c *Core) CurRoundMessages() *message.RoundMessages {
	return c.curRoundMessages
}

func (c *Core) Messages() *message.Map {
	return c.messages
}

func (c *Core) SentProposal() bool {
	return c.sentProposal
}

func (c *Core) SetSentProposal(sentProposal bool) {
	c.sentProposal = sentProposal
}

func (c *Core) SentPrevote() bool {
	return c.sentPrevote
}

func (c *Core) SetSentPrevote(sentPrevote bool) {
	c.sentPrevote = sentPrevote
}

func (c *Core) SentPrecommit() bool {
	return c.sentPrecommit
}

func (c *Core) SetSentPrecommit(sentPrecommit bool) {
	c.sentPrecommit = sentPrecommit
}

func (c *Core) SetValidRoundAndValue() bool {
	return c.setValidRoundAndValue
}

func (c *Core) SetSetValidRoundAndValue(setValidRoundAndValue bool) {
	c.setValidRoundAndValue = setValidRoundAndValue
}

func (c *Core) LockedRound() int64 {
	return c.lockedRound
}

func (c *Core) SetLockedRound(lockedRound int64) {
	c.lockedRound = lockedRound
}

func (c *Core) ValidRound() int64 {
	return c.validRound
}

func (c *Core) SetValidRound(validRound int64) {
	c.validRound = validRound
}

func (c *Core) LockedValue() *types.Block {
	return c.lockedValue
}

func (c *Core) SetLockedValue(lockedValue *types.Block) {
	c.lockedValue = lockedValue
}

func (c *Core) ValidValue() *types.Block {
	return c.validValue
}

func (c *Core) SetValidValue(validValue *types.Block) {
	c.validValue = validValue
}

func (c *Core) ProposeTimeout() *Timeout {
	return c.proposeTimeout
}

func (c *Core) PrevoteTimeout() *Timeout {
	return c.prevoteTimeout
}

func (c *Core) PrecommitTimeout() *Timeout {
	return c.precommitTimeout
}

func (c *Core) Broadcaster() interfaces.Broadcaster {
	return c.broadcaster
}

func (c *Core) Commit(ctx context.Context, round int64, messages *message.RoundMessages) {
	proposal := messages.Proposal()
	if proposal == nil {
		// Should never happen really. Let's panic to catch bugs.
		panic("Core commit called with empty proposal")
	}
	c.CommitProposal(ctx, round, messages, proposal)
}

// CommitProposal commits the proposal which has the quorum of precommits of the round. It is the proposal of the quorum, not the
// primary one of the round: with several proposals in a round the quorum can be for another than the stored first.
func (c *Core) CommitProposal(ctx context.Context, round int64, messages *message.RoundMessages, proposal *message.Propose) {
	c.SetStep(ctx, PrecommitDone)
	// for metrics
	start := time.Now()
	proposalHash := proposal.Block().Header().Hash()
	c.logger.Debug("Committing a block", "hash", proposalHash, "number", proposal.Block().Number().Uint64())

	precommitWithQuorum := messages.PrecommitFor(proposalHash)
	if precommitWithQuorum == nil {
		// no precommit for this block: not a quorum for it (a bug of the caller, but not a reason to crash the node)
		c.logger.Error("Commit of a proposal without precommits", "hash", proposalHash)
		return
	}
	quorumCertificate := types.NewAggregateSignature(precommitWithQuorum.Signature().(*blst.BlsSignature), precommitWithQuorum.Signers())

	if err := c.backend.Commit(proposal.Block(), round, quorumCertificate); err != nil {
		c.logger.Error("failed to commit a block", "err", err)
		return
	}
	if metrics.Enabled() {
		now := time.Now()
		CommitTimer.Update(now.Sub(start))
	}
}

// Metric collecton of round change and height change.
func (c *Core) measureHeightRoundMetrics(round int64) {
	if round == 0 {
		// in case of height change, round changed too, so count it also.
		RoundChangeMeter.Mark(1)
		HeightChangeMeter.Mark(1)
	} else {
		RoundChangeMeter.Mark(1)
	}
}

// add some randomness (in a defined bound) to a duration.
// used to prevent all nodes asking sync at the same time
func addRandomness(duration time.Duration) time.Duration {
	return duration + time.Duration(rand.Intn(timeoutRandomizationBoundary))

}

// current round == 0 --> height change
func (c *Core) processFuture(previousRound int64, currentRound int64) {
	if currentRound == 0 {
		// if height change, process future height messages
		go c.backend.ProcessFutureMsgs(c.Height().Uint64())
		return
	}

	// round change, process buffered future round messages
	c.futureRoundLock.Lock()
	defer c.futureRoundLock.Unlock()

	for r := previousRound + 1; r <= currentRound; r++ {
		for _, msg := range c.futureRound[r] {
			go c.Post(msg)
		}
		delete(c.futureRound, r)
		delete(c.futurePower, r)
	}
}

// StartRound starts a new round. if round equals to 0, it means to starts a new height
func (c *Core) StartRound(ctx context.Context, round int64) {
	if round > constants.MaxRound {
		c.logger.Crit("⚠️ CONSENSUS FAILED ⚠️")
	}

	// if the node is starting a new height, reset the timeout to the default value
	if round == 0 {
		c.syncState.setSyncTimeout(addRandomness(constants.DefaultSyncTimeout))
	}

	previousRound := c.Round()

	c.measureHeightRoundMetrics(round)
	// Set initial FSM state
	c.setInitialState(round)
	c.SetStep(ctx, Propose)
	c.logger.Info("Starting new Round", "Height", c.Height(), "Round", round)

	c.drawLottery()
	lottery := c.lotteryOn()
	// With the lottery every node waits for the proposals, whether it proposes or not (the one which cannot is not the only
	// one to propose, and the one which can may have no candidate block).
	if lottery {
		timeoutDuration := c.timeoutPropose(round)
		c.syncState.updateSyncTimeout(timeoutDuration)
		c.proposeTimeout.ScheduleTimeout(timeoutDuration, round, c.Height(), c.onTimeoutPropose)
	}

	// If the node is the proposer for this round then it would propose validValue or a new block, otherwise,
	// proposeTimeout is started, where the node waits for a proposal from the proposer of the current round.
	if c.canPropose() {
		// validValue and validRound represent a block they received a quorum of prevote and the round quorum was
		// received, respectively. If the block is not committed in that round then the round is changed.
		// The new proposer will chose the validValue, if present, which was set in one of the previous rounds otherwise
		// they propose a new block.
		if c.validValue != nil {
			c.proposer.SendProposal(ctx, c.validValue)
		} else {
			// send proposal when there is available candidate rather than blocking the Core event loop, the
			// handleNewCandidateBlockMsg in the Core event loop will send proposal when the available one comes if we
			// don't have it sent here.
			newValue, ok := c.pendingCandidateBlocks[c.Height().Uint64()]
			if ok {
				c.proposer.SendProposal(ctx, newValue)
			}
		}
	} else if !lottery {
		timeoutDuration := c.timeoutPropose(round)
		c.syncState.updateSyncTimeout(timeoutDuration)
		c.proposeTimeout.ScheduleTimeout(timeoutDuration, round, c.Height(), c.onTimeoutPropose)
		c.logger.Debug("Scheduled Propose Timeout", "Timeout Duration", timeoutDuration)
	}
	c.processFuture(previousRound, round)
}

func (c *Core) setInitialState(r int64) {
	c.roundChangeMu.Lock()
	defer c.roundChangeMu.Unlock()

	// Start of new height where round is 0
	if r == 0 {
		lastBlockMined := c.backend.HeadBlock()
		c.setHeight(new(big.Int).Add(lastBlockMined.Number(), common.Big1))
		lastHeader := lastBlockMined.Header()
		c.committee.SetLastHeader(lastHeader)
		epoch, err := c.Backend().EpochByHeight(c.Height().Uint64())
		if err != nil {
			panic("failed to fetch epoch info: " + err.Error())
		}
		// the committee changes at the end of an epoch, and at the block of a recovery fork inside an epoch (same epoch block)
		if c.epoch.EpochBlock.Cmp(epoch.EpochBlock) != 0 || !c.epoch.Committee.Equal(epoch.Committee) {
			log.Debug("on epoch rotation, update committee!", "number", lastBlockMined.Number())
			c.epoch = epoch
			committeeSet := com.NewWeightedRandomSamplingCommittee(lastHeader, epoch.Committee)
			c.setCommitteeSet(committeeSet)
		}

		c.lockedRound = -1
		c.lockedValue = nil
		c.validRound = -1
		c.validValue = nil
		// a node which has the keys of the next term takes them before anything is signed at the height
		if r, ok := c.backend.(interface {
			RotateKeys(height uint64) (common.Address, bool)
		}); ok {
			if addr, changed := r.RotateKeys(c.Height().Uint64()); changed {
				c.address = addr
			}
		}
		c.walNewHeight() // a restart in the middle of the height takes the lock back
		c.messages.Reset()
		c.futureRoundLock.Lock()
		c.futureRound = make(map[int64][]events.MessageEvent)
		c.futurePower = make(map[int64]*message.AggregatedPower)
		c.futureRoundLock.Unlock()
		// update height duration timer
		if metrics.Enabled() {
			now := time.Now()
			HeightTimer.Update(now.Sub(c.newHeight))
			c.newHeight = now
		}
	}

	c.proposeTimeout.Reset(Propose)
	if c.lotteryTimeout != nil {
		c.lotteryTimeout.Reset(Propose)
	}
	c.prevoteTimeout.Reset(Prevote)
	c.precommitTimeout.Reset(Precommit)

	c.sentProposal = false
	c.sentPrevote = false
	c.sentPrecommit = false
	c.setValidRoundAndValue = false
	c.setRound(r)

	// update round duration timer
	if metrics.Enabled() {
		now := time.Now()
		RoundTimer.Update(now.Sub(c.newRound))
		c.newRound = now
	}
}

func (c *Core) SetStep(ctx context.Context, step Step) {
	now := time.Now()
	if metrics.Enabled() {
		switch {
		// "standard" tendermint transitions
		case c.step == PrecommitDone && step == Propose: // precommitdone --> propose
			PrecommitDoneStepTimer.Update(now.Sub(c.stepChange))
		case c.step == Propose && step == Prevote: // propose --> prevote
			ProposeStepTimer.Update(now.Sub(c.stepChange))
		case c.step == Prevote && step == Precommit: // prevote --> precommit
			PrevoteStepTimer.Update(now.Sub(c.stepChange))
		case c.step == Precommit && step == PrecommitDone: // precommit --> precommitDone
			PrecommitStepTimer.Update(now.Sub(c.stepChange))
		// skipped to a future round
		case c.step == Propose && step == Propose:
			ProposeStepTimer.Update(now.Sub(c.stepChange))
		case c.step == Prevote && step == Propose:
			PrevoteStepTimer.Update(now.Sub(c.stepChange))
		case c.step == Precommit && step == Propose:
			PrecommitStepTimer.Update(now.Sub(c.stepChange))
		// committing a proposal (old or current) due to receival of quorum precommits
		case c.step == Propose && step == PrecommitDone:
			ProposeStepTimer.Update(now.Sub(c.stepChange))
		case c.step == Prevote && step == PrecommitDone:
			PrevoteStepTimer.Update(now.Sub(c.stepChange))
		default:
			// Ideally should be a .Crit, however it does not seem right to me because in the same sceneario the node would:
			// - crash if running the metrics
			// - keep validating without issues if not
			c.logger.Warn("Unexpected tendermint state transition", "c.step", c.step, "step", step)
		}
	}
	c.logger.Debug("Step change", "from", c.step.String(), "to", step.String(), "round", c.Round())
	c.step = step
	c.stepChange = now

	// mark liveness timestamp
	c.syncState.setLastLivenessTime(time.Now())

	// stop consensus timeouts
	c.stopAllTimeouts()

	// if we are moving from propose to prevote step we need to check again line 34,36 and 44
	// NOTE: this call to stepChangeChecks can cause recursion in the SetStep function.
	// This can happen if the checks cause a transition to Precommit step. It is expected behaviour.
	// If we want to remove this recursion possibility, we could post an Event that signals a step change,
	// which will then be processed in the MainEventLoop
	if c.step == Prevote {
		c.stepChangeChecks(ctx)
	}

}

// tries to stop all consensus timeouts
func (c *Core) stopAllTimeouts() {
	if err := c.proposeTimeout.StopTimer(); err != nil {
		c.logger.Debug("Cannot stop propose timer", "c.step", c.step, "err", err)
	}
	// the window of the lottery ends with the propose step (and it is not running when a round starts: Reset stopped it)
	if c.lotteryTimeout != nil {
		_ = c.lotteryTimeout.StopTimer()
	}
	if err := c.prevoteTimeout.StopTimer(); err != nil {
		c.logger.Debug("Cannot stop prevote timer", "c.step", c.step, "err", err)
	}
	if err := c.precommitTimeout.StopTimer(); err != nil {
		c.logger.Debug("Cannot stop precommit timer", "c.step", c.step, "err", err)
	}
}

func (c *Core) setRound(round int64) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.round = round
	c.curRoundMessages = c.messages.GetOrCreate(round)
}

func (c *Core) setHeight(height *big.Int) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.height = height
}

func (c *Core) setCommitteeSet(set interfaces.Committee) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	c.committee = set
}

func (c *Core) Round() int64 {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.round
}

func (c *Core) Height() *big.Int {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.height
}

func (c *Core) CommitteeSet() interfaces.Committee {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.committee
}

func (c *Core) Backend() interfaces.Backend {
	return c.backend
}

func (c *Core) Logger() log.Logger {
	return c.logger
}

func (c *Core) IsFromProposer(round int64, address common.Address) bool {
	return c.CommitteeSet().GetProposer(round).Address == address
}

func (c *Core) IsProposer() bool {
	return c.CommitteeSet().GetProposer(c.Round()).Address == c.address
}

func (c *Core) BroadcastAll(msg message.Msg) {
	c.Backend().Broadcast(c.CommitteeSet().Committee(), msg)
}

type Broadcaster struct {
	*Core
}

func (s *Broadcaster) Broadcast(msg message.Msg) {
	s.logger.Debug("Broadcasting", "message", lazylog.Lazy{Fn: msg.String})
	s.BroadcastAll(msg)
}
