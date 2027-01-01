// Copyright 2017 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package core

import (
	"errors"
	"fmt"
	"math"
	"math/big"
	"sync"
	"sync/atomic"
	"time"

	"go-smilo/src/blockchain/smilobft/cmn"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/metrics"
	"gopkg.in/karalabe/cookiejar.v2/collections/prque"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/consensus/valvote"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// Backend is what the QBFT core needs from the node. It is the backend of istanbul, except that a block is committed
// with the round in which its committed seals were made.
type Backend interface {
	// Address returns the owner's address
	Address() common.Address
	// Validators returns the validator set of the block with the given number
	Validators(number uint64) istanbul.ValidatorSet
	// EventMux returns the event mux in backend
	EventMux() *cmn.TypeMux
	// Broadcast sends a message to all validators (include self)
	Broadcast(valSet istanbul.ValidatorSet, payload []byte) error
	// Gossip sends a message to all validators (exclude self)
	Gossip(valSet istanbul.ValidatorSet, payload []byte) error
	// Commit delivers an approved proposal with the committed seals of the given round to the backend, which puts it
	// into the blockchain.
	Commit(proposal istanbul.Proposal, seals [][]byte, round *big.Int) error
	// Verify verifies the proposal. If a consensus.ErrFutureBlock error is returned, the time difference of the
	// proposal and current time is also returned.
	Verify(istanbul.Proposal) (time.Duration, error)
	// Sign signs input data with the backend's private key
	Sign([]byte) ([]byte, error)
	// CheckSignature verifies the signature by checking if it's signed by the given validator
	CheckSignature(data []byte, addr common.Address, sig []byte) error
	// LastProposal retrieves latest committed proposal and the address of proposer
	LastProposal() (istanbul.Proposal, common.Address)
	// HasBadProposal returns whether the block with the hash is a bad block
	HasBadProposal(hash common.Hash) bool
	Close() error
	// SaveState puts the safety data on disk: a message which is sent after it returned is not forgotten
	SaveState(data []byte) error
	// LoadState is what was saved last, nil when nothing was
	LoadState() ([]byte, error)
	// Joining is true when the address is not a validator of the height but has an open vote to be added
	Joining(number uint64, address common.Address) bool
	// Evidence is given two signed messages which a validator of the height signed where it may sign one (evidence.go).
	// The backend checks and keeps it, in another goroutine: it is called from the goroutine of the core and must not
	// wait for the disk.
	Evidence(e *Evidence)
}

// New creates a QBFT consensus core
func New(backend Backend, config *istanbul.Config) Engine {
	c := &core{
		config:             config,
		address:            backend.Address(),
		state:              StateAcceptRequest,
		handlerStopCh:      make(chan struct{}),
		logger:             log.New("address", backend.Address()),
		backend:            backend,
		backlogs:           make(map[common.Address]*backlogQueue),
		backlogsMu:         new(sync.Mutex),
		pendingRequests:    prque.New(),
		pendingRequestsMu:  new(sync.Mutex),
		consensusTimestamp: time.Time{},
		roundMeter:         metrics.NewRegisteredMeter("consensus/qbft/core/round", nil),
		sequenceMeter:      metrics.NewRegisteredMeter("consensus/qbft/core/sequence", nil),
		consensusTimer:     metrics.NewRegisteredTimer("consensus/qbft/core/consensus", nil),
		roundChanges:       newRoundChangeSet(),
		verified:           make(map[common.Hash]common.Address),
	}
	c.validateFn = c.checkValidatorSignature
	return c
}

// ----------------------------------------------------------------------------

type core struct {
	// early are messages of the next height from senders who are not validators yet
	early valvote.Early

	config  *istanbul.Config
	address common.Address
	state   State
	logger  log.Logger

	backend               Backend
	events                *cmn.TypeMuxSubscription
	finalCommittedSub     *cmn.TypeMuxSubscription
	timeoutSub            *cmn.TypeMuxSubscription
	futurePreprepareTimer *time.Timer

	valSet     istanbul.ValidatorSet
	validateFn func([]byte, []byte) (common.Address, error)

	backlogs   map[common.Address]*backlogQueue // by the address: the validator objects are made again for each height
	backlogsMu *sync.Mutex

	current       *roundState
	handlerStopCh chan struct{}

	// What the validator keeps through the rounds of one height. A block is prepared in a round when a quorum of
	// PREPARE messages of that round was seen for it: the validator then tells the block, the round and the messages
	// in every ROUND-CHANGE (preparedProof are the signed messages as they were received). There is no lock: the
	// proof in the ROUND-CHANGE messages is what makes a proposer take the same block again.
	preparedRound    *big.Int
	preparedProposal istanbul.Proposal
	preparedProof    [][]byte

	roundChanges     *roundChangeSet
	sentRoundChange  *big.Int // the highest round for which this validator sent a ROUND-CHANGE at this height
	roundChangeTimer *time.Timer
	timerMu          sync.RWMutex

	// What is on disk of this height (safety.go): one more than the highest round in which a message of the round was
	// signed, and the highest round asked for. silentHeight and recordedHeight are the heights at which nothing is signed.
	signedRound    uint64
	askedRound     uint64
	silentHeight   uint64
	recordedHeight uint64
	// announce is set when a restart brought a round back, which the others are asked for when the core runs
	announce bool
	running  bool

	// verified are the signed messages of this height which were checked already (by the hash of the message): a
	// justification repeats messages which the validator received one by one.
	verified map[common.Hash]common.Address

	pendingRequests   *prque.Prque
	pendingRequestsMu *sync.Mutex

	consensusTimestamp time.Time
	roundMeter         *metrics.Meter
	sequenceMeter      *metrics.Meter
	consensusTimer     *metrics.Timer

	sentPreprepare bool

	// what the core saw of the height, to find a validator which signed two things (evidence.go)
	watch *watch

	// Read by the p2p goroutines (IsProposer, IsCurrentProposal) while the core goroutine changes the round.
	proposer        atomic.Bool
	pendingProposal atomic.Value // the common.Hash of the block of the miner for this height
}

// maxVerifiedMessages bounds the cache of the signed messages which were checked (a height has a few hundred).
const maxVerifiedMessages = 16384

// quorumSize is the number of validators which make a quorum: ceil(2N/3). Two quorums share more than F validators
// for every N, which 2F+1 does not give when N is not 3F+1 (for N = 5 and F = 1 two quorums of 3 can share one
// validator, which can be the faulty one).
func quorumSize(n int) int { return (2*n + 2) / 3 }

// QuorumSize is the quorum of a validator set of n: the number of COMMIT seals which make a block valid.
func QuorumSize(n int) int { return quorumSize(n) }

func (c *core) quorum() int { return quorumSize(c.valSet.Size()) }

func (c *core) finalizeMessage(msg *message) ([]byte, error) {
	var err error
	// Add sender address
	msg.Address = c.Address()

	// Add proof of consensus
	msg.CommittedSeal = []byte{}
	// A COMMIT carries the committed seal: the signature of the hash of the block with the round of the commit
	if msg.Code == msgCommit {
		var subject *istanbul.Subject
		if err = msg.Decode(&subject); err != nil {
			return nil, err
		}
		seal, err := sealData(c.current.Proposal(), subject.View.Round)
		if err != nil {
			return nil, err
		}
		msg.CommittedSeal, err = c.backend.Sign(seal)
		if err != nil {
			return nil, err
		}
	}

	// Sign message
	data, err := msg.PayloadNoSig()
	if err != nil {
		return nil, err
	}
	msg.Signature, err = c.backend.Sign(data)
	if err != nil {
		return nil, err
	}

	return msg.Payload()
}

// sealData is what the committed seal of a round signs: the hash of the header of the block with that round and
// without seals (types.QBFTHashWithRoundNumber).
func sealData(proposal istanbul.Proposal, round *big.Int) ([]byte, error) {
	b, ok := proposal.(interface{ Header() *types.Header })
	if !ok || b == nil {
		return nil, errors.New("the proposal has no header")
	}
	if round == nil || !round.IsUint64() || round.Uint64() > math.MaxUint32 {
		return nil, fmt.Errorf("round %v does not fit the header", round)
	}
	h := b.Header().QBFTHashWithRoundNumber(uint32(round.Uint64()))
	if h == (common.Hash{}) {
		// the extra data of the header cannot be read: there is nothing to seal, and a constant would be a seal for all
		return nil, errors.New("the header of the proposal has no QBFT extra data")
	}
	return h.Bytes(), nil
}

func (c *core) broadcast(msg *message) {
	logger := c.logger.New("state", c.state)

	if c.silent(c.current.Sequence().Uint64()) {
		return
	}
	// only the validators of the height sign and send messages
	if _, v := c.valSet.GetByAddress(c.Address()); v == nil {
		return
	}
	payload, err := c.finalizeMessage(msg)
	if err != nil {
		logger.Error("Failed to finalize message", "msg", msg, "err", err)
		return
	}

	// no message leaves the process before what it says is on disk
	if err = c.record(msg.Code); err != nil {
		logger.Error("Failed to save the safety data: the message is not sent", "msg", msg, "err", err)
		return
	}

	c.crashPoint(msg.Code, c.current.Sequence().Uint64(), c.current.Round().Uint64())

	if err = c.backend.Broadcast(c.valSet, payload); err != nil {
		logger.Error("Failed to broadcast message", "msg", msg, "err", err)
		return
	}
}

func (c *core) currentView() *istanbul.View {
	return &istanbul.View{
		Sequence: new(big.Int).Set(c.current.Sequence()),
		Round:    new(big.Int).Set(c.current.Round()),
	}
}

// IsProposer tells whether this validator proposes the round it is in (safe to call from any goroutine).
func (c *core) IsProposer() bool { return c.proposer.Load() }

// isProposer is what the core goroutine asks: the validator set of the round.
func (c *core) isProposer() bool {
	v := c.valSet
	return v != nil && v.IsProposer(c.backend.Address())
}

// IsCurrentProposal tells whether the hash is the one of the block of the miner for this height (safe to call from any
// goroutine).
func (c *core) IsCurrentProposal(blockHash common.Hash) bool {
	h, ok := c.pendingProposal.Load().(common.Hash)
	return ok && h == blockHash
}

func (c *core) setPending(r *istanbul.Request) {
	c.current.pendingRequest = r
	if r == nil {
		c.pendingProposal.Store(common.Hash{})
		return
	}
	c.pendingProposal.Store(r.Proposal.Hash())
}

// commit hands the block with the committed seals of the round to the backend.
func (c *core) commit() {
	c.setState(StateCommitted)

	proposal := c.current.Proposal()
	if proposal == nil {
		return
	}
	round := c.current.Round()
	values := c.current.commits.Values()
	committedSeals := make([][]byte, len(values))
	for i, v := range values {
		committedSeals[i] = make([]byte, types.BFTExtraSeal)
		copy(committedSeals[i][:], v.CommittedSeal[:])
	}

	if err := c.backend.Commit(proposal, committedSeals, round); err != nil {
		c.logger.Warn("Failed to commit the proposal, change round", "err", err)
		next := new(big.Int).Add(round, common.Big1)
		c.startNewRound(next)
		c.broadcastRoundChange(next)
	}
}

// startNewRound starts round `round` of the current height, or the first round of the next height when the last
// committed block is not below the current height (round is then ignored).
func (c *core) startNewRound(round *big.Int) {
	var logger log.Logger
	if c.current == nil {
		logger = c.logger.New("old_round", -1, "old_seq", 0)
	} else {
		logger = c.logger.New("old_round", c.current.Round(), "old_seq", c.current.Sequence())
	}

	lastProposal, lastProposer := c.backend.LastProposal()
	newHeight := c.current == nil || lastProposal.Number().Cmp(c.current.Sequence()) >= 0
	if newHeight {
		if c.current != nil {
			diff := new(big.Int).Sub(lastProposal.Number(), c.current.Sequence())
			c.sequenceMeter.Mark(new(big.Int).Add(diff, common.Big1).Int64())
			if !c.consensusTimestamp.IsZero() {
				c.consensusTimer.UpdateSince(c.consensusTimestamp)
				c.consensusTimestamp = time.Time{}
			}
		}
	} else if lastProposal.Number().Cmp(new(big.Int).Sub(c.current.Sequence(), common.Big1)) != 0 {
		logger.Warn("New sequence should be larger than current sequence", "new_seq", lastProposal.Number().Int64())
		return
	} else if round.Cmp(c.current.Round()) <= 0 {
		// a round never goes back, and it is not started twice
		return
	}

	var newView *istanbul.View
	var pending *istanbul.Request
	if newHeight {
		newView = &istanbul.View{Sequence: new(big.Int).Add(lastProposal.Number(), common.Big1), Round: new(big.Int)}
		c.valSet = c.backend.Validators(newView.Sequence.Uint64())
		c.roundChanges = newRoundChangeSet()
		c.sentRoundChange = nil
		c.preparedRound, c.preparedProposal, c.preparedProof = nil, nil, nil
		c.signedRound, c.askedRound = 0, 0
		// a restart in the middle of the height: what was signed and the prepared block come back, and the validator
		// starts in a round above the last one it signed in
		if round := c.restore(newView.Sequence.Uint64()); round > 0 {
			newView.Round = new(big.Int).SetUint64(round)
			c.announce = true
		}
		c.verified = make(map[common.Hash]common.Address)
		c.watch = newWatch(newView.Sequence.Uint64(), lastProposal.Hash())
	} else {
		newView = &istanbul.View{Sequence: new(big.Int).Set(c.current.Sequence()), Round: new(big.Int).Set(round)}
		pending = c.current.pendingRequest
		c.roundChanges.dropBelow(round.Uint64())
		c.roundMeter.Mark(new(big.Int).Sub(round, c.current.Round()).Int64())
	}

	c.current = newRoundState(newView, c.valSet, pending)
	c.pruneWatch()
	c.valSet.CalcProposer(lastProposer, newView.Round.Uint64())
	c.proposer.Store(c.isProposer())
	if newHeight {
		c.pendingProposal.Store(common.Hash{})
		// now that the validators of this height are known
		for _, payload := range c.early.Take() {
			go c.sendEvent(istanbul.MessageEvent{Payload: payload})
		}
	}
	c.sentPreprepare = false
	c.state = StateAcceptRequest
	c.newRoundChangeTimer()
	c.setState(StateAcceptRequest)
	c.announceRestored()
	c.proposeIfReady()

	logger.Debug("New round", "new_round", newView.Round, "new_seq", newView.Sequence, "new_proposer", c.valSet.GetProposer(), "valSet", c.valSet.List(), "size", c.valSet.Size(), "isProposer", c.isProposer())
}

func (c *core) setState(state State) {
	if c.state != state {
		c.state = state
	}
	if state == StateAcceptRequest {
		c.processPendingRequests()
	}
	c.processBacklog()
}

func (c *core) Address() common.Address {
	return c.address
}

func (c *core) stopFuturePreprepareTimer() {
	if c.futurePreprepareTimer != nil {
		c.futurePreprepareTimer.Stop()
	}
}

func (c *core) stopTimer() {
	c.stopFuturePreprepareTimer()

	c.timerMu.RLock()
	defer c.timerMu.RUnlock()
	if c.roundChangeTimer != nil {
		c.roundChangeTimer.Stop()
	}
}

// newRoundChangeTimer starts the timer of the round: the request timeout, and 2^round seconds more above round zero up
// to the maximum timeout, so a network which lost its quorum waits longer and longer before it asks again.
func (c *core) newRoundChangeTimer() {
	c.stopTimer()

	timeout := time.Duration(c.config.RequestTimeout) * time.Millisecond
	round := c.current.Round().Uint64()
	if round > 0 {
		maxTimeout := time.Duration(c.config.MaxTimeout) * time.Second
		// 2^round overflows a duration for a large round: the cap is the answer then
		if round >= 32 {
			timeout = maxTimeout
		} else {
			timeout += time.Duration(1<<round) * time.Second
			if timeout > maxTimeout {
				timeout = maxTimeout
			}
		}
	}

	ev := timeoutEvent{sequence: c.current.Sequence().Uint64(), round: round}
	c.timerMu.Lock()
	defer c.timerMu.Unlock()
	c.roundChangeTimer = time.AfterFunc(timeout, func() {
		c.logger.Debug("Timeout for round", "round", round, "timeout", timeout)
		c.sendEvent(ev)
	})
}

// isCurrentTimeout tells whether the timer which posted the event is the one of the round the validator is in.
func (c *core) isCurrentTimeout(ev timeoutEvent) bool {
	return c.current != nil && c.current.Sequence().IsUint64() && c.current.Round().IsUint64() &&
		c.current.Sequence().Uint64() == ev.sequence && c.current.Round().Uint64() == ev.round
}

func (c *core) checkValidatorSignature(data []byte, sig []byte) (common.Address, error) {
	return istanbul.CheckValidatorSignature(c.valSet, data, sig)
}

// verifySigned decodes a signed message which came inside another one (the proof of a prepared block, the
// justification of a round) and checks that a validator of the height signed it. A message is checked once per height.
func (c *core) verifySigned(payload []byte) (*message, error) {
	key := crypto.Keccak256Hash(payload)
	msg := new(message)
	if signer, ok := c.verified[key]; ok {
		if err := rlpDecode(payload, msg); err != nil {
			return nil, err
		}
		if msg.Address != signer {
			return nil, istanbul.ErrUnauthorizedAddress
		}
		return msg, nil
	}
	if err := msg.FromPayload(payload, c.validateFn); err != nil {
		return nil, err
	}
	if len(c.verified) >= maxVerifiedMessages {
		c.verified = make(map[common.Hash]common.Address) // a cache: forget it all when it is full
	}
	c.verified[key] = msg.Address
	return msg, nil
}
