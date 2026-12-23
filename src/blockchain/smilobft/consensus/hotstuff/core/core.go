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
	"bytes"
	"errors"
	"fmt"
	"math"
	"math/big"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"go-smilo/src/blockchain/smilobft/cmn"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/metrics"
	"gopkg.in/karalabe/cookiejar.v2/collections/prque"

	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/consensus/valvote"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// Backend is what the HotStuff core needs from the node.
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
	// Send sends a message to one validator (to this one: it is posted to the core)
	Send(to common.Address, payload []byte) error
	// Commit delivers an approved proposal with the committed seals of the given view to the backend.
	Commit(proposal istanbul.Proposal, seals [][]byte, round *big.Int) error
	// Verify verifies the proposal: the header and the execution of the block.
	Verify(istanbul.Proposal) (time.Duration, error)
	// Sign signs input data with the backend's private key
	Sign([]byte) ([]byte, error)
	// Certificates are the BLS keys of the validators of the height, nil before the block of the BLS certificates
	Certificates(number uint64) (*blscert.Committee, error)
	// CheckSignature verifies the signature by checking if it's signed by the given validator
	CheckSignature(data []byte, addr common.Address, sig []byte) error
	// LastProposal retrieves latest committed proposal and the address of proposer
	LastProposal() (istanbul.Proposal, common.Address)
	// HasBadProposal returns whether the block with the hash is a bad block
	HasBadProposal(hash common.Hash) bool
	// SaveState keeps the safety data of the height (what was voted, the prepare QC and the lock) so that it is on
	// disk when the call returns: a vote is sent after it. LoadState returns what was saved last, nil when nothing.
	SaveState(data []byte) error
	LoadState() ([]byte, error)
	Close() error
	// Evidence takes the proof that a validator signed two things where one is allowed
	Evidence(e *Evidence)
	// Joining is true when the address is not a validator of the height but has an open vote to be added
	Joining(number uint64, address common.Address) bool
}

// New creates a HotStuff consensus core
func New(backend Backend, config *istanbul.Config) Engine {
	c := &core{
		seen:               newSeen(),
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
		viewMeter:          metrics.NewRegisteredMeter("consensus/hotstuff/core/view", nil),
		sequenceMeter:      metrics.NewRegisteredMeter("consensus/hotstuff/core/sequence", nil),
		consensusTimer:     metrics.NewRegisteredTimer("consensus/hotstuff/core/consensus", nil),
		newViews:           newSenderViews(),
		timeouts:           newSenderViews(),
		verified:           make(map[common.Hash]struct{}),
		faults:             newFaultKit(),
	}
	c.validateFn = c.checkValidatorSignature
	return c
}

// ----------------------------------------------------------------------------

type core struct {
	config  *istanbul.Config
	address common.Address
	state   State
	logger  log.Logger

	backend            Backend
	events             *cmn.TypeMuxSubscription
	finalCommittedSub  *cmn.TypeMuxSubscription
	timeoutSub         *cmn.TypeMuxSubscription
	futureProposeTimer *time.Timer

	valSet     istanbul.ValidatorSet
	validateFn func([]byte, []byte) (common.Address, error)

	backlogs   map[common.Address]*backlogQueue // by the address: the validator objects are made again for each height
	backlogsMu *sync.Mutex

	current       *viewState
	handlerStopCh chan struct{}

	// What the validator keeps through the views of one height (and writes to disk before it votes, see persist.go):
	// the QC of the PREPARE phase with its block (sent to the next leader in the NEW-VIEW) and the lock, the QC of the
	// PRECOMMIT phase with its block. A QC has a hash only: the block is kept with it, a replica which restarted
	// could not give the leader of the next view anything else.
	prepareQC    *qc
	prepareBlock istanbul.Proposal
	lockedQC     *qc
	lockedBlock  istanbul.Proposal
	voted        votedRecord
	// proposed is the last proposal of this validator at the height: it is on disk before the PROPOSE leaves
	proposed proposedRecord
	// silentHeight is the height this validator does not vote at: its safety data could not be read after a restart
	silentHeight uint64
	// recordedHeight is the height of a safety record which is above the chain: below it this validator is silent
	recordedHeight uint64

	newViews *senderViews // the NEW-VIEW messages of this height by view and sender (for the leader)
	timeouts *senderViews // the TIMEOUT messages, by view and sender (view synchronisation)
	sentNew  *big.Int     // the highest view this validator sent a TIMEOUT for at this height

	roundChangeTimer *time.Timer
	timerMu          sync.RWMutex

	seen seen // what was signed at this height, to find two signatures where one is allowed (evidence.go)

	// cert are the BLS keys of the height, nil while its certificates are lists of signatures (certificate.go)
	cert *blscert.Committee

	// early are messages of the next height from senders who are not validators yet
	early valvote.Early

	// faults make the validator faulty in a build with the tag faulty (fault_on.go); in a release build it is empty
	faults faultKit

	// forwarded are the messages of this height which were passed on (forward.go)
	forwarded map[forwardKey]struct{}

	// verified are the QCs of this height which were checked (by the hash of the QC and what it was checked against)
	verified map[common.Hash]struct{}

	pendingRequests   *prque.Prque
	pendingRequestsMu *sync.Mutex

	consensusTimestamp time.Time
	viewMeter          *metrics.Meter
	sequenceMeter      *metrics.Meter
	consensusTimer     *metrics.Timer

	sentPropose bool
	// a leader collects the votes of the view it leads: phase -> signer -> signature
	votes  map[uint64]map[common.Address][]byte
	qcSent map[uint64]bool // the QCs which the leader has sent in this view

	// Read by the p2p goroutines (IsProposer, IsCurrentProposal) while the core goroutine changes the view.
	proposer        atomic.Bool
	pendingProposal atomic.Value // the common.Hash of the block of the miner for this height
}

// votedRecord is the last vote of this validator at the height: it never votes twice for a phase of a view.
type votedRecord struct {
	Height uint64
	View   uint64
	Phase  uint64
	Hash   common.Hash
}

// proposedRecord is the last proposal of this validator at the height: it never leads a view with a second block.
type proposedRecord struct {
	View uint64
	Hash common.Hash
}

// maxVerifiedQCs bounds the cache of the QCs which were checked (a height has a few hundred).
const maxVerifiedQCs = 16384

// quorumSize is the number of validators which make a quorum: ceil(2N/3) (as in qbft: two quorums share more than F
// validators for every N).
func quorumSize(n int) int { return (2*n + 2) / 3 }

// QuorumSize is the quorum of a validator set of n: the number of COMMIT seals which make a block valid.
func QuorumSize(n int) int { return quorumSize(n) }

func (c *core) quorum() int { return quorumSize(c.valSet.Size()) }

// voteData is what the votes of the phases PREPARE and PRECOMMIT sign. It is longer than 32 bytes, and has the engine,
// the phase, the height, the view and the hash in it, so it can not be the hash which a committed seal signs.
func voteData(phase uint64, v *istanbul.View, digest common.Hash) []byte {
	b, err := rlpEncode([]interface{}{"hotstuff/1", phase, v.Sequence, v.Round, digest})
	if err != nil {
		panic(err) // plain values
	}
	return b
}

// sealData is what the committed seal of a view signs, and so what the COMMIT vote signs: the hash of the header of the
// block with the view as round and without seals.
func sealData(proposal istanbul.Proposal, round *big.Int) ([]byte, error) {
	b, ok := proposal.(interface{ Header() *types.Header })
	if !ok || b == nil {
		return nil, errors.New("the proposal has no header")
	}
	if round == nil || !round.IsUint64() || round.Uint64() > math.MaxUint32 {
		return nil, fmt.Errorf("view %v does not fit the header", round)
	}
	h := b.Header().SealHashWithRound(uint32(round.Uint64()))
	if h == (common.Hash{}) {
		// the extra data of the header cannot be read: there is nothing to seal, and a constant would be a seal for all
		return nil, errors.New("the header of the proposal has no extra data")
	}
	return h.Bytes(), nil
}

// signData is what a vote signs: the seal for the phase COMMIT, voteData for the others.
func signData(phase uint64, v *istanbul.View, proposal istanbul.Proposal) ([]byte, error) {
	if phase == phaseCommit {
		return sealData(proposal, v.Round)
	}
	return voteData(phase, v, proposal.Hash()), nil
}

func (c *core) finalizeMessage(msg *message, voteSig []byte) ([]byte, error) {
	var err error
	msg.Address = c.Address()
	msg.CommittedSeal = voteSig
	if msg.CommittedSeal == nil {
		msg.CommittedSeal = []byte{}
	}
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

// isValidator tells whether this node is one of the validators of the height: only they sign and send messages.
func (c *core) isValidator() bool {
	if c.valSet == nil {
		return false
	}
	_, v := c.valSet.GetByAddress(c.Address())
	return v != nil
}

// toAll sends a message to all validators, this one included.
func (c *core) toAll(msg *message, voteSig []byte) {
	if !c.isValidator() {
		return
	}
	var ok bool
	if msg, voteSig, ok = c.outgoing(msg, voteSig); !ok {
		return
	}
	payload, err := c.finalizeMessage(msg, voteSig)
	if err != nil {
		c.logger.Error("Failed to finalize message", "msg", msg, "err", err)
		return
	}
	if err = c.backend.Broadcast(c.valSet, payload); err != nil {
		c.logger.Error("Failed to broadcast message", "msg", msg, "err", err)
	}
}

// toLeader sends a message to the leader of the view (this validator, when it is).
func (c *core) toLeader(leader common.Address, msg *message, voteSig []byte) {
	if !c.isValidator() {
		return
	}
	var ok bool
	if msg, voteSig, ok = c.outgoing(msg, voteSig); !ok {
		return
	}
	payload, err := c.finalizeMessage(msg, voteSig)
	if err != nil {
		c.logger.Error("Failed to finalize message", "msg", msg, "err", err)
		return
	}
	c.sendTowards(leader, payload)
}

func (c *core) currentView() *istanbul.View {
	return &istanbul.View{
		Sequence: new(big.Int).Set(c.current.Sequence()),
		Round:    new(big.Int).Set(c.current.Round()),
	}
}

// IsProposer tells whether this validator leads the view it is in (safe to call from any goroutine).
func (c *core) IsProposer() bool { return c.proposer.Load() }

// isLeader is what the core goroutine asks: the validator set of the view.
func (c *core) isLeader() bool {
	v := c.valSet
	return v != nil && v.IsProposer(c.backend.Address())
}

// leader is the validator which leads the view of the height (the proposer after the last block, view steps on).
func (c *core) leaderOf(view uint64) common.Address {
	_, lastProposer := c.backend.LastProposal()
	set := c.valSet.Copy()
	set.CalcProposer(lastProposer, view)
	return set.GetProposer().Address()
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

// decide hands the block with the seals of the commit QC to the backend.
func (c *core) decide(block istanbul.Proposal, q *qc) {
	c.setState(StateDecided)
	view := c.current.Round()
	if err := c.backend.Commit(block, c.sealsOf(q), view); err != nil {
		c.logger.Warn("Failed to commit the proposal, change view", "err", err)
		c.nextView()
	}
}

// nextView leaves the view for the next one (the view timed out, or something about it failed).
func (c *core) nextView() {
	// the chain may be past this height already (the block came by the sync): then it is the next height which starts
	if last, _ := c.backend.LastProposal(); last != nil && last.Number().Cmp(c.current.Sequence()) >= 0 {
		c.startNewView(common.Big0)
		return
	}
	next := new(big.Int).Add(c.current.Round(), common.Big1)
	c.startNewView(next)
	c.sendTimeout(next)
}

// startNewView starts view `view` of the current height, or the first view of the next height when the last committed
// block is not below the current height (view is then ignored, but for what a restart restored).
func (c *core) startNewView(view *big.Int) {
	var logger log.Logger
	if c.current == nil {
		logger = c.logger.New("old_view", -1, "old_seq", 0)
	} else {
		logger = c.logger.New("old_view", c.current.Round(), "old_seq", c.current.Sequence())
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
	} else if view.Cmp(c.current.Round()) <= 0 {
		// a view never goes back, and it is not started twice
		return
	}

	var newView *istanbul.View
	var pending *istanbul.Request
	if newHeight {
		newView = &istanbul.View{Sequence: new(big.Int).Add(lastProposal.Number(), common.Big1), Round: new(big.Int)}
		c.valSet = c.backend.Validators(newView.Sequence.Uint64())
		c.cert = c.certificates(newView.Sequence.Uint64())
		c.seen = newSeen()
		c.newViews = newSenderViews()
		c.timeouts = newSenderViews()
		c.sentNew = nil
		c.prepareQC, c.prepareBlock, c.lockedQC, c.lockedBlock = nil, nil, nil, nil
		c.voted = votedRecord{Height: newView.Sequence.Uint64()}
		c.proposed = proposedRecord{}
		c.forwarded = make(map[forwardKey]struct{})
		c.verified = make(map[common.Hash]struct{})
		// a restart in the middle of the height: what was voted, the QC and the lock come back, and the validator
		// starts in a view above the last one it voted in
		if floor, ok := c.restore(newView.Sequence.Uint64()); ok && floor > 0 {
			newView.Round = new(big.Int).SetUint64(floor)
		}
	} else {
		newView = &istanbul.View{Sequence: new(big.Int).Set(c.current.Sequence()), Round: new(big.Int).Set(view)}
		pending = c.current.pendingRequest
		c.newViews.dropBelow(view.Uint64())
		c.timeouts.dropBelow(view.Uint64())
		c.viewMeter.Mark(new(big.Int).Sub(view, c.current.Round()).Int64())
	}

	c.current = newViewState(newView, pending)
	if newHeight {
		// now that the validators of this height are known
		for _, payload := range c.early.Take() {
			go c.sendEvent(istanbul.MessageEvent{Payload: payload})
		}
	}
	c.valSet.CalcProposer(lastProposer, newView.Round.Uint64())
	c.proposer.Store(c.isLeader())
	if newHeight {
		c.pendingProposal.Store(common.Hash{})
	}
	c.sentPropose = false
	c.votes = make(map[uint64]map[common.Address][]byte)
	c.qcSent = make(map[uint64]bool)
	c.state = StateAcceptRequest
	c.newViewTimer()
	// the NEW-VIEW to the leader of a view above zero: what this validator holds the prepare QC of
	if newView.Round.Sign() > 0 {
		c.sendNewView()
	}
	c.setState(StateAcceptRequest)
	c.proposeIfReady()

	logger.Debug("New view", "new_view", newView.Round, "new_seq", newView.Sequence, "leader", c.valSet.GetProposer(), "size", c.valSet.Size(), "isLeader", c.isLeader())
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

func (c *core) stopFutureProposeTimer() {
	if c.futureProposeTimer != nil {
		c.futureProposeTimer.Stop()
	}
}

func (c *core) stopTimer() {
	c.stopFutureProposeTimer()

	c.timerMu.RLock()
	defer c.timerMu.RUnlock()
	if c.roundChangeTimer != nil {
		c.roundChangeTimer.Stop()
	}
}

// maxVerifiedViews is the view from which the timeout is the cap, so the shift below cannot overflow.
const timeoutShiftCap = 32

// newViewTimer starts the timer of the view: the request timeout, and 2^view seconds more above view zero, up to the
// maximum timeout.
func (c *core) newViewTimer() {
	c.stopTimer()

	timeout := time.Duration(c.config.RequestTimeout) * time.Millisecond
	view := c.current.Round().Uint64()
	if view > 0 {
		maxTimeout := time.Duration(c.config.MaxTimeout) * time.Second
		if view >= timeoutShiftCap {
			timeout = maxTimeout
		} else {
			timeout += time.Duration(1<<view) * time.Second
			if timeout > maxTimeout {
				timeout = maxTimeout
			}
		}
	}

	ev := timeoutEvent{sequence: c.current.Sequence().Uint64(), view: view}
	c.timerMu.Lock()
	defer c.timerMu.Unlock()
	c.roundChangeTimer = time.AfterFunc(timeout, func() {
		c.logger.Debug("Timeout for view", "view", view, "timeout", timeout)
		c.sendEvent(ev)
	})
}

// isCurrentTimeout tells whether the timer which posted the event is the one of the view the validator is in.
func (c *core) isCurrentTimeout(ev timeoutEvent) bool {
	return c.current != nil && c.current.Sequence().IsUint64() && c.current.Round().IsUint64() &&
		c.current.Sequence().Uint64() == ev.sequence && c.current.Round().Uint64() == ev.view
}

func (c *core) checkValidatorSignature(data []byte, sig []byte) (common.Address, error) {
	return istanbul.CheckValidatorSignature(c.valSet, data, sig)
}

// verifyQC checks a QC against the validators of the height: at most as many signatures as validators, each 65 bytes,
// each of a distinct validator, at least a quorum, all on the vote of the phase for the digest in the view. `block` is the
// block of a COMMIT QC (its seals sign the header). A QC is checked once per height.
func (c *core) verifyQC(q *qc, block istanbul.Proposal) error {
	if !q.valid() {
		return errInvalidQC
	}
	if c.cert == nil {
		if len(q.Sigs) > c.valSet.Size() || len(q.Sigs) < c.quorum() || len(q.Signers) != 0 {
			return errInvalidQC
		}
	} else if len(q.Sigs) != 1 || len(q.Signers) != (c.valSet.Size()+7)/8 {
		return errInvalidQC
	}
	// The QC of the COMMIT phase is of this block: checked before the cache, which knows the QC and not the block it is
	// asked about.
	if q.Phase == phaseCommit && (block == nil || block.Hash() != q.Digest) {
		return errInvalidQC
	}
	for _, sig := range q.Sigs {
		if len(sig) != types.BFTExtraSeal && c.cert == nil {
			return errInvalidQC
		}
	}
	cacheKey := qcKey(q)
	if _, ok := c.verified[cacheKey]; ok {
		return nil
	}
	var data []byte
	if q.Phase == phaseCommit {
		var err error
		if data, err = sealData(block, q.View.Round); err != nil {
			return errInvalidQC
		}
	} else {
		data = voteData(q.Phase, q.View, q.Digest)
	}
	if c.cert != nil {
		if _, err := blscert.VerifyAggregate(c.cert.Keys, c.cert.Message(data), q.Sigs[0], q.Signers, c.quorum()); err != nil {
			return errInvalidQC
		}
		c.remember(cacheKey)
		c.sawCertificate(q)
		return nil
	}
	seen := make(map[common.Address]struct{}, len(q.Sigs))
	for _, sig := range q.Sigs {
		if len(sig) != types.BFTExtraSeal {
			return errInvalidQC
		}
		signer, err := types.GetSignatureAddress(data, sig)
		if err != nil {
			return errInvalidQC
		}
		if _, v := c.valSet.GetByAddress(signer); v == nil {
			return errInvalidQC
		}
		if _, dup := seen[signer]; dup {
			return errInvalidQC
		}
		seen[signer] = struct{}{}
	}
	c.remember(cacheKey)
	return nil
}

// remember keeps that the QC of the key was checked.
func (c *core) remember(cacheKey common.Hash) {
	if len(c.verified) >= maxVerifiedQCs {
		c.verified = make(map[common.Hash]struct{})
	}
	c.verified[cacheKey] = struct{}{}
}

var errInvalidQC = errors.New("invalid quorum certificate")

// sortedSigners lists the keys of a vote map by address (so every node builds the same QC from the same votes).
func sortedVotes(votes map[common.Address][]byte) [][]byte {
	addrs := make([]common.Address, 0, len(votes))
	for a := range votes {
		addrs = append(addrs, a)
	}
	sort.Slice(addrs, func(i, j int) bool { return bytes.Compare(addrs[i][:], addrs[j][:]) < 0 })
	out := make([][]byte, len(addrs))
	for i, a := range addrs {
		out[i] = votes[a]
	}
	return out
}

// qcKey names a QC by what it says and by its signatures taken in the order of their bytes: the same QC with its signatures
// in another order is the same QC (a Byzantine validator could otherwise make a verification of each order).
func qcKey(q *qc) common.Hash {
	sigs := make([][]byte, len(q.Sigs))
	copy(sigs, q.Sigs)
	sort.Slice(sigs, func(i, j int) bool { return bytes.Compare(sigs[i], sigs[j]) < 0 })
	buf := []byte{byte(q.Phase)}
	buf = append(buf, q.View.Sequence.Bytes()...)
	buf = append(buf, 0xff)
	buf = append(buf, q.View.Round.Bytes()...)
	buf = append(buf, 0xff)
	buf = append(buf, q.Digest[:]...)
	buf = append(buf, byte(len(q.Signers)>>8), byte(len(q.Signers)))
	buf = append(buf, q.Signers...)
	for _, s := range sigs {
		// each signature with its length: the same bytes cut in other places are another QC
		buf = append(buf, byte(len(s)>>8), byte(len(s)))
		buf = append(buf, s...)
	}
	return crypto.Keccak256Hash(buf)
}
