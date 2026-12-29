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

// Package fasthotstuff is the Fast-HotStuff consensus engine (Jalalzai, Niu, Feng, Gai, arXiv 2010.11454 v10, pipelined
// form): chained, with the 2-chain commit rule (a direct chain), votes to the leader of the next round, and the view
// change of Fast-HotStuff: the first timeout of a round goes to the leader of the next round, which proves with an
// aggregated QC (here the timeout certificate of Jolteon, arXiv 2106.10362, whose chain this engine is) that it extends the
// highest QC. The core is the protocol, the backend puts it on the node.
package fasthotstuff

import (
	"bytes"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/jcert"
	"go-smilo/src/blockchain/smilobft/consensus/jevid"
	"go-smilo/src/blockchain/smilobft/consensus/relay"
	"go-smilo/src/blockchain/smilobft/consensus/reproposal"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// The messages of the engine.
const (
	msgProposal = 1 // a block
	msgVote     = 2 // a vote for a block, to the leader of the next round
	msgTimeout  = 3 // a validator timed out in a round
	msgGetBlock = 4 // the hash of a block which the sender is missing
	msgBlock    = 5 // the answer: a block
)

const (
	// maxAhead is how many rounds above its own a node looks at a message: a message from further is dropped.
	maxAhead = 32
	// maxPending is how many proposals wait for their parent.
	maxPending = 32
	// commitStall times the number of validators rounds without a commit double the round timer once more.
	commitStall = 4
	// maxTimerShift is the number of doublings of the round timer at most; maxTimer is the longest round.
	maxTimerShift = 5
	maxTimer      = 60 * time.Second
	// getBlockEvery is the least time between two requests for one block.
	getBlockEvery = 500 * time.Millisecond
	// maxRoundJump is how far ahead of its round a TC takes a validator: a certificate proves itself, but one of a round which
	// is far off is more likely a fault than a validator which was away for a million rounds.
	maxRoundJump = 1 << 20
	// verifiedMax is the size of the caches of what was verified.
	verifiedMax = 4096
)

var (
	errStopped    = errors.New("fasthotstuff: the core is stopped")
	errNotMember  = errors.New("fasthotstuff: the sender is not a validator")
	errBadMessage = errors.New("fasthotstuff: bad message")
	errNoBLSKey   = errors.New("fasthotstuff: the BLS key of this node is not the one registered for its address")
)

// Host is what the core needs of the node.
type Host interface {
	// Address is the address of this validator.
	Address() common.Address
	// Validators are the validators, in the order of the genesis. Genesis is the hash of the genesis block.
	Validators() []common.Address
	Genesis() common.Hash
	// Sign signs a hash with the key of the validator.
	Sign(hash common.Hash) ([]byte, error)
	// Send sends a payload to one validator; Broadcast to all the others. They must not block for long.
	Send(to common.Address, payload []byte) error
	Broadcast(payload []byte) error
	// IsPeer tells whether a validator is a peer of this node, and Forward sends a payload to the validators which are,
	// except the ones named: both are for a network in which the validators are not all peers of each other (Config.Relay).
	IsPeer(to common.Address) bool
	Forward(payload []byte, except ...common.Address) error
	// GetBlock returns a block the node has, in the chain or not. StoreBlock checks the block (the header rules, the
	// execution) and keeps it without making it the head; it is idempotent.
	GetBlock(hash common.Hash) *types.Block
	StoreBlock(b *types.Block) error
	// SetHead makes the block the head of the chain (the block of the highest QC), Finalize tells that the block, and
	// so its ancestors, are committed.
	SetHead(b *types.Block) error
	Finalize(b *types.Block)
	FinalizedNumber() uint64 // the number of the final block of the chain, which a commit never goes below
	// Save keeps the safety data on disk before a vote or a timeout leaves; Load returns what was saved, nil if nothing.
	Save(data []byte) error
	Load() ([]byte, error)
}

// Config is the clock of the core.
type Config struct {
	BlockPeriod  time.Duration
	RoundTimeout time.Duration
	// MaxDrift is how far ahead of the clock the time of a block may be for this validator to vote for it (0: ten rounds).
	MaxDrift time.Duration
	// Now is the clock (nil: time.Now), for the tests.
	Now func() time.Time
	// Relay makes the validator pass on what it has checked of the others and send a vote which cannot go to the leader
	// directly through its peers: for a network whose validators are not all peers of each other (relay.go).
	Relay bool
	// Certs makes and checks the BLS certificates of a chain with "bls-keys" (consensus/jcert, with the hashes of this engine). Nil:
	// the chain has lists of signatures, which the core checks itself, as it has since its first release.
	Certs *jcert.Certifier
	// Evidence keeps what the core finds of validators which signed two things where one is allowed, or sealed a block whose proof does
	// not hold (consensus/jevid). Nil: none.
	Evidence *jevid.Store
}

// safety is what is written to disk: what the validator promised.
type safety struct {
	Round       uint64
	LastVote    uint64
	LastTimeout uint64
	QCHigh      *types.FastHotStuffQC
	Proposed    uint64
	// TC is the certificate which the round was entered by: a validator which did not get it can only follow by it, so it
	// has to be there after a restart
	TC *types.FastHotStuffTC `rlp:"nil,optional"`
}

type timeoutMsg struct {
	Round  uint64
	HighQC *types.FastHotStuffQC
	TC     *types.FastHotStuffTC `rlp:"nil"`
	Sig    []byte
	// Signer names the validator in a chain with BLS keys: a BLS signature cannot be recovered to an address. Zero (and not in
	// the encoding) otherwise, so a message of a chain without BLS keys is what it always was.
	Signer common.Address `rlp:"optional"`
}

type voteMsg struct {
	Round uint64
	Hash  common.Hash
	Sig   []byte
	// Signer names the validator in a chain with BLS keys, as in timeoutMsg.
	Signer common.Address `rlp:"optional"`
}

type envelope struct {
	Code uint8
	Data []byte
}

type servedKey struct {
	to   common.Address
	hash common.Hash
}

// earlyVote is a vote which waits for its block: the validators which certify a block are the ones of the block.
type earlyVote struct {
	from    common.Address
	payload []byte
	v       *voteMsg
}

type voteKey struct {
	round uint64
	hash  common.Hash
}

// Snapshot is what Seal needs to know of the core.
type Snapshot struct {
	Round    uint64
	Leader   common.Address
	QCHigh   *types.FastHotStuffQC
	TC       *types.FastHotStuffTC // the TC which this round was entered by, or nil
	Proposed bool                  // this node proposed in the round already
}

// Core is the protocol of one validator.
type Core struct {
	be      Host
	cfg     Config
	certs   *jcert.Certifier // the BLS certificates of the chain; nil: lists of signatures
	addr    common.Address
	vals    []common.Address
	n, q    int
	genesis common.Hash
	logger  log.Logger

	mu          sync.Mutex
	started     bool
	round       uint64
	lastVote    uint64
	lastTimeout uint64
	qcHigh      *types.FastHotStuffQC
	tcLast      *types.FastHotStuffTC // the TC of round-1 when the round was entered by it
	committed   uint64                // the number of the highest committed block
	commitRound uint64                // the round of the certificate of the last commit, or the one the node started in
	proposed    uint64                // the round of the last proposal of this node
	resends     uint

	votes    map[voteKey]map[common.Address][]byte
	voted    map[uint64]map[common.Address]*ballot // who voted in which round, once each
	timeouts map[uint64]map[common.Address]*timeoutMsg
	seen     map[common.Hash]struct{}
	served   map[servedKey]time.Time
	pending  map[common.Hash]*types.Block // proposals which wait for their parent, by their own hash
	wantQC   *types.FastHotStuffQC        // a QC of which the block is not known yet
	wanted   map[common.Hash]time.Time    // the blocks which were asked for (when), and are taken when they come
	asked    map[common.Hash]time.Time
	verified map[common.Hash]struct{}
	wins     Windows                      // the validators of a block (fixed: those of the genesis)
	early    map[common.Hash][]*earlyVote // votes for a block which is not known yet, by the hash of the block
	// unchecked are the proposals whose parent is not known: their leader and their certificates are checked when it is
	unchecked map[common.Hash]*types.Block
	gate      *relay.Gate // what was passed on (Config.Relay)
	in        *inbound    // the message which is being handled, for the relay
	timer     *time.Timer
	roundCh   chan struct{}

	// faults make the validator faulty in a build with the tag faulty (fault_on.go); in a release build it is empty
	faults faultKit
	// evidence (evidence.go): the first proposal of each leader in a round, the first verified QC of a round, and what is already
	// compared
	props     map[propKey]*sealedProp
	qcs       map[uint64]*types.FastHotStuffQC
	certDone  map[uint64]struct{}
	altChecks map[uint64]int
	// lateChecks counts the checks of the votes which come after the QC of the round, which have a budget of their own: the votes of the
	// validators outside the quorum are all late
	lateChecks map[uint64]int
	sawHash    map[common.Hash]struct{}
	// badChecks counts the proposals of a round which were looked at as a bad proposal
	badChecks map[uint64]int
	// leaders is the host's leader reputation (reputation.go), nil for the rotation
	leaders Leaders
}

// NewCore makes the core of a validator.
func NewCore(be Host, cfg Config) *Core {
	vals := be.Validators()
	if cfg.Certs == nil {
		// the form with signatures: a host which does not give a certifier (a test) has the validators of the genesis
		cfg.Certs, _ = jcert.New(vals, be.Genesis(), "fasthotstuff", nil, nil, common.Address{}, nil)
		cfg.Certs.UseHashes(jcert.FastHotStuffHashes)
	}
	c := &Core{certs: cfg.Certs,
		be: be, cfg: cfg, addr: be.Address(), vals: vals, n: len(vals), q: types.FastHotStuffQuorum(len(vals)), genesis: be.Genesis(),
		logger: log.New("engine", "fasthotstuff", "validator", be.Address()),
		votes:  map[voteKey]map[common.Address][]byte{}, voted: map[uint64]map[common.Address]*ballot{}, props: map[propKey]*sealedProp{}, qcs: map[uint64]*types.FastHotStuffQC{},
		faults: newFaultKit(), certDone: map[uint64]struct{}{}, altChecks: map[uint64]int{}, lateChecks: map[uint64]int{}, badChecks: map[uint64]int{}, sawHash: map[common.Hash]struct{}{}, served: map[servedKey]time.Time{}, timeouts: map[uint64]map[common.Address]*timeoutMsg{},
		wanted: map[common.Hash]time.Time{}, seen: map[common.Hash]struct{}{}, pending: map[common.Hash]*types.Block{}, asked: map[common.Hash]time.Time{},
		verified: map[common.Hash]struct{}{}, gate: relay.New(relayAgain(cfg)), roundCh: make(chan struct{}),
		early: map[common.Hash][]*earlyVote{}, unchecked: map[common.Hash]*types.Block{},
	}
	if l, ok := be.(Leaders); ok && l.ReputationOn() {
		c.leaders = l
	}
	if w, ok := be.(Windows); ok {
		c.wins = w
	} else {
		c.wins = fixedWindows{&Win{Certs: cfg.Certs, Eff: vals, RepOn: c.leaders != nil}}
	}
	return c
}

// mayBeMember is false for an address which cannot be a validator of any block of a chain whose validators are the ones of the genesis
// (the lists of a chain with votes change, so for it everything may be): a message of it waits for nothing.
func (c *Core) mayBeMember(a common.Address) bool {
	if _, fixed := c.wins.(fixedWindows); !fixed {
		return true
	}
	for _, v := range c.vals {
		if v == a {
			return true
		}
	}
	return false
}

// leader is the leader of the round: of the block which proposals extend now, the one of qc_high.
func (c *Core) leader(round uint64) common.Address {
	if c.qcHigh == nil {
		return c.leaderAfter(c.genesis, round)
	}
	return c.leaderAfter(c.qcHigh.Hash, round)
}

// leaderAfter is the leader of the round for a block which extends the block with this hash: it comes from the validators in
// effect after that block (and from its ancestors, with a leader reputation). The zero address when the block is not known: nobody leads.
func (c *Core) leaderAfter(parent common.Hash, round uint64) common.Address {
	a, _ := c.leaderOf(parent, round)
	return a
}

// leaderOf is leaderAfter with the answer of whether it could be decided: false when the block, or a header the leader needs, is not there.
func (c *Core) leaderOf(parent common.Hash, round uint64) (common.Address, bool) {
	if c.leaders != nil {
		return c.leaders.LeaderAfter(parent, round)
	}
	if w, ok := c.wins.After(parent); ok {
		return w.Leader(round), true
	}
	return common.Address{}, false
}

// leaderKnown tells whether the leaders of the children of the block can be decided: the block is known, and with a leader reputation
// so are the headers of its window.
func (c *Core) leaderKnown(parent common.Hash) bool {
	_, ok := c.leaderOf(parent, 0)
	return ok
}

// isValidator tells whether the validator is one this node talks to: of the lists in effect or pending at its head.
func (c *Core) isValidator(a common.Address) bool { return c.wins.Head().Has(a) }

// f is the number of faults the validators tolerate.
func (c *Core) f() int {
	if c.wins == nil {
		return (c.n - 1) / 3
	}
	return c.wins.Head().F()
}

// size is the number of validators this node talks to.
func (c *Core) size() int {
	if c.wins == nil {
		return c.n
	}
	return len(c.wins.Head().Certs.Union())
}

// isAuthorIn is isAuthor for a window: the signer has to be a validator of it.
func (c *Core) isAuthorIn(w *Win, signer, from common.Address) bool {
	return w.Has(signer) && (c.cfg.Relay || signer == from)
}

// vkey is what the cache of verified certificates is keyed by: the certificate and the window it was checked against (the same
// certificate is checked again against another window).
func vkey(cert common.Hash, w *Win) common.Hash {
	return types.RLPHash(append(append([]byte{}, cert[:]...), w.ID[:]...))
}

// Start loads what the validator promised, and enters the round. head is the block of the head of the chain: with no
// safety data the core starts from the genesis certificate, or from the QC the head says is its parent's.
func (c *Core) Start(head *types.Block) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.started {
		return errors.New("fasthotstuff: the core is started")
	}
	data, err := c.be.Load()
	if err != nil {
		return err
	}
	c.qcHigh = &types.FastHotStuffQC{Round: 0, Hash: c.genesis}
	if len(data) > 0 {
		var s safety
		if err := rlp.DecodeBytes(data, &s); err != nil {
			return fmt.Errorf("the safety data is not readable: %w", err)
		}
		c.round, c.lastVote, c.lastTimeout, c.proposed = s.Round, s.LastVote, s.LastTimeout, s.Proposed
		if s.QCHigh != nil {
			// what the file holds is checked in the form of the chain: a file of the other form (the chain was changed under it, or
			// the file is of another chain) is not taken, and the validator does not take part. A QC or a TC whose block is not here is
			// the safety data of this validator: it was checked before it was written.
			if err := c.verifyQC(s.QCHigh); err != nil && !errors.Is(err, errBlockUnknown) {
				return fmt.Errorf("the QC of the safety data is not valid for this chain: %w", err)
			}
			c.qcHigh = s.QCHigh
		}
		if s.TC != nil {
			if err := c.verifyTC(s.TC); err != nil && !errors.Is(err, errBlockUnknown) {
				return fmt.Errorf("the TC of the safety data is not valid for this chain: %w", err)
			}
		}
		c.tcLast = s.TC
	}
	if c.round <= c.qcHigh.Round {
		c.round = c.qcHigh.Round + 1
	}
	c.committed, c.commitRound = c.be.FinalizedNumber(), c.round
	c.started = true
	if len(data) == 0 {
		// the safety file exists from the start: a validator which has one and loses it is told so (see the lost safety rail)
		if err := c.persistLocked(); err != nil {
			c.started = false
			return fmt.Errorf("the safety data cannot be written: %w", err)
		}
	}
	if head != nil {
		c.reconcileLocked(head)
	}
	c.armTimerLocked()
	return nil
}

// Stop stops the timer; messages are refused.
func (c *Core) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.started = false
	if c.timer != nil {
		c.timer.Stop()
	}
}

// Snapshot is the state Seal needs.
func (c *Core) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := Snapshot{Round: c.round, Leader: c.leader(c.round), QCHigh: c.qcHigh, Proposed: c.proposed >= c.round}
	if c.tcLast != nil && c.tcLast.Round+1 == c.round {
		s.TC = c.tcLast
	}
	return s
}

// Committed is the number of the highest committed block.
func (c *Core) Committed() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.committed
}

// RoundChanged returns a channel which is closed when the round, or the QC, changes.
func (c *Core) RoundChanged() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.roundCh
}

func (c *Core) notifyLocked() {
	close(c.roundCh)
	c.roundCh = make(chan struct{})
}

func (c *Core) persistLocked() error {
	data, err := rlp.EncodeToBytes(&safety{Round: c.round, LastVote: c.lastVote, LastTimeout: c.lastTimeout, QCHigh: c.qcHigh, Proposed: c.proposed, TC: c.tcLast})
	if err != nil {
		return err
	}
	return c.be.Save(data)
}

// timerLocked is how long the round may take: the period and the timeout, doubled for each round since the last QC.
func (c *Core) timerLocked() time.Duration {
	shift := uint(0)
	if c.round > c.qcHigh.Round+1 {
		shift = uint(c.round - c.qcHigh.Round - 1)
	}
	shift += c.resends
	// A round which needs a little more than the timer would else time out every other time, while certificates are made and
	// no rounds in a row are certified: so the timer also grows while nothing is committed.
	if c.round > c.commitRound {
		shift += uint((c.round - c.commitRound) / uint64(commitStall*c.size()))
	}
	if shift > maxTimerShift {
		shift = maxTimerShift
	}
	d := (c.cfg.BlockPeriod + c.cfg.RoundTimeout) << shift
	if d > maxTimer {
		d = maxTimer
	}
	return d
}

func (c *Core) armTimerLocked() {
	if c.timer != nil {
		c.timer.Stop()
	}
	round := c.round
	c.timer = time.AfterFunc(c.timerLocked(), func() { c.onTimer(round) })
}

// blockRound is the round of a block: 0 for the genesis block.
func blockRound(b *types.Block) (uint64, bool) {
	if b.NumberU64() == 0 {
		return 0, true
	}
	e, err := types.ExtractFastHotStuffExtra(b.Header())
	if err != nil {
		return 0, false
	}
	return e.Round, true
}

func (c *Core) now() time.Time {
	if c.cfg.Now != nil {
		return c.cfg.Now()
	}
	return time.Now()
}

func (c *Core) maxDrift() time.Duration {
	if c.cfg.MaxDrift > 0 {
		return c.cfg.MaxDrift
	}
	d := 10 * (c.cfg.BlockPeriod + c.cfg.RoundTimeout)
	if d < 30*time.Second {
		d = 30 * time.Second
	}
	return d
}

// verifyQC checks a QC against the validators of its block, with a cache. errBlockUnknown when the block is not known: the
// validators which certify it are not either.
func (c *Core) verifyQC(qc *types.FastHotStuffQC) error {
	if qc == nil {
		return types.ErrInvalidFastHotStuffQC
	}
	if qc.Round == 0 {
		if !qc.IsGenesis(c.genesis) {
			return types.ErrInvalidFastHotStuffQC
		}
		return nil
	}
	w, ok := c.wins.Of(qc.Hash)
	if !ok {
		return errBlockUnknown
	}
	key := vkey(rlpHash(qc), w)
	if _, ok := c.verified[key]; ok {
		return nil
	}
	if err := verifyQC(w.Certs, qc); err != nil {
		return err
	}
	c.remember(key)
	return nil
}

// verifyTC checks a TC against the validators after the block of its highest QC (its timeouts), and the QC against its own block.
func (c *Core) verifyTC(tc *types.FastHotStuffTC) error {
	if tc == nil || tc.HighQC == nil {
		return types.ErrInvalidFastHotStuffTC
	}
	if tc.MaxHighQCRound() == 0 && !tc.HighQC.IsGenesis(c.genesis) {
		return types.ErrInvalidFastHotStuffTC // no block to look for: a made up hash
	}
	w, ok := c.wins.After(tc.HighQC.Hash)
	if !ok {
		return errBlockUnknown
	}
	key := vkey(rlpHash(tc), w)
	if _, ok := c.verified[key]; ok {
		return nil
	}
	if err := verifyTCOnly(w.Certs, tc); err != nil {
		return err
	}
	if tc.MaxHighQCRound() > 0 {
		if err := c.verifyQC(tc.HighQC); err != nil {
			return err
		}
	}
	c.remember(key)
	return nil
}

func (c *Core) remember(h common.Hash) {
	if len(c.verified) >= verifiedMax {
		c.verified = map[common.Hash]struct{}{}
	}
	c.verified[h] = struct{}{}
}

func rlpHash(x interface{}) common.Hash {
	b, _ := rlp.EncodeToBytes(x)
	return types.RLPHash(b)
}

// HandleMessage handles a message of the validator from.
func (c *Core) HandleMessage(from common.Address, payload []byte) error {
	var env envelope
	if err := rlp.DecodeBytes(payload, &env); err != nil {
		return errBadMessage
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.started {
		return errStopped
	}
	if !c.isValidator(from) {
		return errNotMember
	}
	c.in = &inbound{from: from, payload: payload}
	defer func() { c.in = nil }()
	switch env.Code {
	case msgProposal:
		var b types.Block
		if err := rlp.DecodeBytes(env.Data, &b); err != nil || reproposal.CheckBody(&b) != nil {
			return errBadMessage
		}
		c.onProposalLocked(from, &b)
	case msgVote:
		var v voteMsg
		if err := rlp.DecodeBytes(env.Data, &v); err != nil || !c.formOf(v.Signer) || !canonicalSigner(env.Data, v.Signer, &v) {
			return errBadMessage
		}
		c.onVoteLocked(from, &v)
	case msgTimeout:
		var t timeoutMsg
		if err := rlp.DecodeBytes(env.Data, &t); err != nil || !c.formOf(t.Signer) || !canonicalSigner(env.Data, t.Signer, &t) {
			return errBadMessage
		}
		c.onTimeoutLocked(from, &t)
	case msgGetBlock:
		var h common.Hash
		if err := rlp.DecodeBytes(env.Data, &h); err != nil {
			return errBadMessage
		}
		// at most one answer for a block to a validator in a while: a request costs the encoding of a block
		key := servedKey{from, h}
		if t, ok := c.served[key]; ok && time.Since(t) < getBlockEvery {
			break
		}
		if len(c.served) > 1024 {
			c.served = map[servedKey]time.Time{}
		}
		c.served[key] = time.Now()
		if b := c.be.GetBlock(h); b != nil {
			if data, err := rlp.EncodeToBytes(b); err == nil {
				c.sendLocked(from, msgBlock, data)
			}
		}
	case msgBlock:
		var b types.Block
		if err := rlp.DecodeBytes(env.Data, &b); err != nil || reproposal.CheckBody(&b) != nil {
			return errBadMessage
		}
		c.onBlockLocked(from, &b)
	default:
		return errBadMessage
	}
	return nil
}

func encode(code uint8, v interface{}) []byte {
	data, _ := rlp.EncodeToBytes(v)
	out, _ := rlp.EncodeToBytes(&envelope{Code: code, Data: data})
	return out
}

func (c *Core) sendLocked(to common.Address, code uint8, v interface{}) {
	var ok bool
	if v, ok = c.outgoing(code, v); !ok {
		return
	}
	var data []byte
	switch x := v.(type) {
	case []byte:
		data, _ = rlp.EncodeToBytes(&envelope{Code: code, Data: x})
	default:
		data = encode(code, v)
	}
	if to == c.addr {
		go func() { _ = c.HandleMessage(c.addr, data) }()
		return
	}
	if c.cfg.Relay && (code == msgVote || code == msgTimeout) && !c.be.IsPeer(to) {
		// not a peer: the peers pass it on towards the validator (relay.go)
		if err := c.be.Forward(data); err != nil {
			c.logger.Trace("Message not passed on", "to", to, "err", err)
		}
		return
	}
	if err := c.be.Send(to, data); err != nil {
		c.logger.Trace("Message not sent", "to", to, "err", err)
	}
}

func (c *Core) broadcastLocked(code uint8, v interface{}) {
	var ok bool
	if v, ok = c.outgoing(code, v); !ok {
		return
	}
	if err := c.be.Broadcast(encode(code, v)); err != nil {
		c.logger.Trace("Broadcast failed", "err", err)
	}
}

// wantLocked asks for a block and takes it when it comes.
func (c *Core) wantLocked(from common.Address, hash common.Hash) {
	// the time is the one of the first want: asking again does not keep an entry for ever (a peer which names made up hashes again and
	// again would keep the table full)
	if _, ok := c.wanted[hash]; !ok {
		if len(c.wanted) >= 4*maxPending {
			c.purgeLocked()
		}
		if len(c.wanted) < 4*maxPending {
			c.wanted[hash] = c.now()
		}
	}
	c.requestLocked(from, hash)
}

// wantedFor is how long a block which was asked for is kept in the table: an entry of a block which never comes (a hash a peer made
// up) does not fill the table for good.
const wantedFor = time.Minute

// purgeLocked drops what can no longer be of use from the tables which a peer can fill: the blocks asked for long ago, the votes of
// rounds which are gone, and the proposals of rounds which are gone.
func (c *Core) purgeLocked() {
	now := c.now()
	for h, t := range c.wanted {
		if now.Sub(t) > wantedFor {
			delete(c.wanted, h)
		}
	}
	for h, list := range c.early {
		stale := true
		for _, e := range list {
			if e.v.Round+1 >= c.round {
				stale = false
			}
		}
		if stale {
			delete(c.early, h)
		}
	}
	for h, b := range c.unchecked {
		if e, err := types.ExtractFastHotStuffExtra(b.Header()); err != nil || e.Round < c.round {
			delete(c.unchecked, h)
		}
	}
}

// parkUncheckedLocked keeps a block which cannot be checked yet: the validators which certify it are the ones after a block which
// this node does not have, or its TC is of such a block. It is checked as a proposal when they are known.
func (c *Core) parkUncheckedLocked(b *types.Block) {
	if len(c.unchecked) >= maxPending {
		c.purgeLocked()
	}
	if len(c.unchecked) < maxPending {
		c.unchecked[b.Hash()] = b
	}
}

// replayEarlyLocked counts the votes which waited for a block, for the blocks which are known now (stored by the sync, or by a QC).
func (c *Core) replayEarlyLocked() {
	if len(c.early) == 0 {
		return
	}
	var ready []common.Hash
	for h := range c.early {
		if _, ok := c.wins.Of(h); ok {
			ready = append(ready, h)
		}
	}
	for _, h := range ready {
		c.storedLocked(h)
	}
}

// requestLocked asks the validator (or all of them) for a block, at most once in a while.
func (c *Core) requestLocked(from common.Address, hash common.Hash) {
	if t, ok := c.asked[hash]; ok && time.Since(t) < getBlockEvery {
		return
	}
	if len(c.asked) > 256 {
		c.asked = map[common.Hash]time.Time{}
	}
	c.asked[hash] = time.Now()
	if from == c.addr || !c.isValidator(from) || c.cfg.Relay { // with a relay the validator which passed the message on may not have the block
		c.broadcastLocked(msgGetBlock, hash)
		return
	}
	c.sendLocked(from, msgGetBlock, hash)
}

// ---------------------------------------------------------------------------------------------------------------------
// Rounds, certificates and commits.

// advanceLocked enters the round, entered by a TC (tc) or by a QC (nil).
func (c *Core) advanceLocked(round uint64, tc *types.FastHotStuffTC) {
	if round <= c.round {
		return
	}
	c.round = round
	c.tcLast = tc
	c.resends = 0
	if err := c.persistLocked(); err != nil {
		c.logger.Error("Safety data not saved", "err", err)
	}
	for r := range c.timeouts {
		if r < round-1 {
			delete(c.timeouts, r)
		}
	}
	for k := range c.votes {
		if k.round+1 < round {
			delete(c.votes, k)
		}
	}
	for r := range c.voted {
		if r+1 < round {
			delete(c.voted, r)
		}
	}
	c.pruneEvidenceLocked(round)
	c.armTimerLocked()
	c.notifyLocked()
}

// processQCLocked takes a QC which has been verified: it moves qc_high, the head and the commit, and the round.
// It returns false when the block of the QC is not there (it is asked for, and the QC is kept to be taken again).
func (c *Core) processQCLocked(qc *types.FastHotStuffQC, hint common.Address) bool {
	c.sawQCLocked(qc) // the QC was checked by the caller
	if qc.Round <= c.qcHigh.Round {
		return true
	}
	b := c.be.GetBlock(qc.Hash)
	if b == nil {
		if c.wantQC == nil || c.wantQC.Round < qc.Round {
			c.wantQC = qc
		}
		c.wantLocked(hint, qc.Hash)
		return false
	}
	if r, ok := blockRound(b); !ok || r != qc.Round {
		c.logger.Warn("A QC for a block of another round", "qc", qc.Round, "block", r)
		return true
	}
	if !c.wins.Descends(qc.Hash) {
		c.logger.Warn("A QC for a block of a branch which the final block is not on", "qc", qc.Round)
		return true
	}
	if err := c.be.StoreBlock(b); err != nil {
		c.logger.Warn("The block of a QC does not pass", "hash", qc.Hash, "err", err)
		return true
	}
	c.qcHigh = qc
	c.storedLocked(qc.Hash)
	if c.wantQC != nil && c.wantQC.Round <= qc.Round {
		c.wantQC = nil
	}
	if err := c.persistLocked(); err != nil {
		c.logger.Error("Safety data not saved", "err", err)
	}
	c.advanceLocked(qc.Round+1, nil)
	if err := c.be.SetHead(b); err != nil {
		c.logger.Error("The head could not be set", "hash", qc.Hash, "err", err)
	}
	// the 2-chain rule: the parent of a certified block of the round before is committed
	if p := c.be.GetBlock(b.ParentHash()); p != nil && qc.Round > 0 {
		if pr, ok := blockRound(p); ok && pr+1 == qc.Round && p.NumberU64() > c.committed {
			c.committed, c.commitRound = p.NumberU64(), qc.Round
			c.be.Finalize(p)
		}
	}
	c.notifyLocked()
	return true
}

func (c *Core) processTCLocked(tc *types.FastHotStuffTC, hint common.Address) {
	if tc.Round+1 <= c.round || tc.Round > c.round+maxRoundJump {
		return
	}
	if err := c.verifyTC(tc); err != nil {
		if errors.Is(err, errBlockUnknown) && tc.HighQC != nil {
			c.wantLocked(hint, tc.HighQC.Hash)
		}
		c.logger.Debug("A TC which does not hold", "err", err)
		return
	}
	if tc.HighQC.Round > 0 {
		c.processQCLocked(tc.HighQC, hint)
	}
	c.advanceLocked(tc.Round+1, tc)
}

// reconcileLocked puts the head of the chain back on the block of qc_high, after learning from the head what it knows:
// the QC in the header of a block is a QC.
func (c *Core) reconcileLocked(head *types.Block) {
	if head.NumberU64() > 0 {
		if e, err := types.ExtractFastHotStuffExtra(head.Header()); err == nil && e.QC != nil && e.QC.Hash == head.ParentHash() && c.verifyQC(e.QC) == nil {
			c.processQCLocked(e.QC, c.addr)
		}
	}
	if head.Hash() != c.qcHigh.Hash {
		if b := c.be.GetBlock(c.qcHigh.Hash); b != nil {
			if err := c.be.SetHead(b); err != nil {
				c.logger.Error("The head could not be put back", "err", err)
			}
		} else if c.qcHigh.Round > 0 {
			// the block of qc_high is gone (the chain was brought back by a crash): ask for it
			c.wantLocked(c.addr, c.qcHigh.Hash)
		}
	}
}

// OnHead is called when the head of the chain changed.
func (c *Core) OnHead(head *types.Block) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.started || head == nil || head.Hash() == c.qcHigh.Hash {
		return
	}
	c.reconcileLocked(head)
}

// ---------------------------------------------------------------------------------------------------------------------
// Proposals.

// Propose is the proposal of this validator, a block whose header is complete and signed. It is handled as if it came
// from the network, and sent to the others.
func (c *Core) Propose(b *types.Block) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.started {
		return errStopped
	}
	e, err := types.ExtractFastHotStuffExtra(b.Header())
	if err != nil {
		return err
	}
	if e.Round != c.round || c.leader(c.round) != c.addr || c.proposed >= c.round || b.ParentHash() != c.qcHigh.Hash {
		return fmt.Errorf("fasthotstuff: the proposal is not for the round (%d, now %d)", e.Round, c.round)
	}
	if e.TC != nil && e.Round != e.TC.Round+1 {
		return fmt.Errorf("fasthotstuff: the TC (round %d) is not the one of the round before the proposal (%d)", e.TC.Round, e.Round)
	}
	if !roundRuleHolds(e) {
		// a block which the header rules refuse: sealed, it would be a proof against this validator (a bad proposal)
		return fmt.Errorf("fasthotstuff: the round of the proposal (%d) does not follow from its QC (round %d) and its TC", e.Round, e.QC.Round)
	}
	if e.TC != nil && c.qcHigh.Round < e.TC.MaxHighQCRound() {
		return fmt.Errorf("fasthotstuff: the QC of the leader (%d) is below the highest QC of the TC (%d)", c.qcHigh.Round, e.TC.MaxHighQCRound())
	}
	c.proposed = c.round
	if err := c.persistLocked(); err != nil {
		return err
	}
	c.broadcastLocked(msgProposal, b)
	c.onProposalLocked(c.addr, b)
	return nil
}

func (c *Core) onProposalLocked(from common.Address, b *types.Block) {
	e, err := types.ExtractFastHotStuffExtra(b.Header())
	if err != nil || e.QC == nil || b.NumberU64() == 0 {
		return
	}
	hash := b.Hash()
	if _, ok := c.seen[hash]; ok {
		return
	}
	if e.Round < c.round {
		c.sawProposalLocked(b) // too old to vote for: still a second proposal of a leader is evidence
		return
	}
	if e.Round > c.round+maxAhead {
		return
	}
	if signer, err := types.FastHotStuffSigner(b.Header()); err != nil || signer != b.Coinbase() {
		return
	}
	if e.QC.Hash != b.ParentHash() {
		// a proposal of the leader whose QC is not for its parent: the leader is known when the parent is
		if l, ok := c.leaderOf(b.ParentHash(), e.Round); ok && b.Coinbase() == l && (c.cfg.Relay || from == b.Coinbase()) {
			c.sawBadProposalLocked(b, errQCOfAnotherBlock)
		}
		return
	}
	if !c.cfg.Relay && from != b.Coinbase() || !c.mayBeMember(b.Coinbase()) {
		return // only the leader proposes, and it is a validator: nothing which cannot be right waits for a block
	}
	leader, ok := c.leaderOf(b.ParentHash(), e.Round)
	if _, known := c.wins.After(b.ParentHash()); !ok || !known {
		// the validators of the block are the ones after its parent: they are known when the parent is
		c.parkUncheckedLocked(b)
		c.wantLocked(from, b.ParentHash())
		return
	}
	if (!c.cfg.Relay && from != leader) || b.Coinbase() != leader {
		return
	}
	c.sawProposalLocked(b)
	if err := c.verifyQC(e.QC); err != nil {
		c.sawBadProposalLocked(b, err)
		return
	}
	if e.TC != nil {
		if err := c.verifyTC(e.TC); err != nil {
			if errors.Is(err, errBlockUnknown) {
				// the leader proposes once in its round: the proposal waits for the block of the TC
				c.parkUncheckedLocked(b)
				c.wantLocked(from, e.TC.HighQC.Hash)
			} else {
				c.sawBadProposalLocked(b, err)
			}
			return
		}
	}
	if len(c.seen) > 4*verifiedMax {
		c.seen = map[common.Hash]struct{}{}
	}
	c.seen[hash] = struct{}{}
	if roundRuleHolds(e) {
		c.passOnLocked(leader, msgProposal, e.Round)
	} else {
		// the certificates hold, the round does not follow from them: the header rules refuse the block, so nobody votes for it. The proof is
		// kept and the block is not passed on; the node still takes the certificates it carries (they were checked), as for any other proposal
		c.sawBadProposalLocked(b, errRoundRule)
	}

	if c.be.GetBlock(b.ParentHash()) == nil {
		if len(c.pending) < maxPending {
			c.pending[hash] = b
		}
		c.wantLocked(from, b.ParentHash())
		return
	}
	c.handleProposalLocked(from, b, e)
}

// handleProposalLocked follows the order of the paper: the round, qc_high, the commit rule, then the vote.
func (c *Core) handleProposalLocked(from common.Address, b *types.Block, e *types.FastHotStuffExtra) {
	if e.TC != nil {
		c.processTCLocked(e.TC, from)
	}
	c.processQCLocked(e.QC, from)
	if e.Round != c.round {
		return // an old proposal, or one of a round which this node cannot enter yet
	}
	r := e.Round
	if r <= c.lastVote {
		return // nothing to vote: and a block of a validator which proposes many in its round is not executed
	}
	if c.qcHigh.Round < e.QC.Round {
		return // defence in depth (no test reaches it alone: the parent hash of the QC and the header rules refuse the same cases): no vote on a QC this validator did not take
	}
	if !roundRuleHolds(e) {
		return // the rule of verifyHeader: StoreBlock would refuse it
	}
	// the time of a block is not in the rules of the header (every node must say the same of a block whenever it looks
	// at it), but a validator does not vote for a block which is far ahead of its clock: it would stop the chain until then
	if !c.wins.Descends(b.ParentHash()) {
		return // a branch which the final block is not on
	}
	if drift := c.maxDrift(); b.Time() > uint64(c.now().Add(drift).Unix()) {
		c.logger.Warn("A proposal from the future, not voted for", "round", r, "time", b.Time(), "now", c.now().Unix())
		return
	}
	if err := c.be.StoreBlock(b); err != nil {
		c.logger.Warn("A proposal which does not pass", "round", e.Round, "hash", b.Hash(), "err", err)
		return
	}
	c.storedLocked(b.Hash())
	sig, who, err := c.signVote(r, b.Hash())
	if err != nil {
		c.logger.Error("A vote could not be signed", "err", err)
		return
	}
	c.lastVote = r
	if err := c.persistLocked(); err != nil {
		c.logger.Error("Safety data not saved, no vote", "err", err)
		return
	}
	c.sendLocked(c.leaderAfter(b.Hash(), r+1), msgVote, &voteMsg{Round: r, Hash: b.Hash(), Sig: sig, Signer: who})
}

// onBlockLocked takes a block which was asked for.
func (c *Core) onBlockLocked(from common.Address, b *types.Block) {
	hash := b.Hash()
	if c.be.GetBlock(hash) == nil && b.NumberU64() > 0 {
		// it is stored only if it is what was asked for
		_, wanted := c.wanted[hash]
		parentOf := false
		for _, p := range c.pending {
			if p.ParentHash() == hash {
				parentOf = true
			}
		}
		for _, p := range c.unchecked {
			if p.ParentHash() == hash {
				parentOf = true
			}
		}
		if !wanted && !parentOf {
			return
		}
		if c.be.GetBlock(b.ParentHash()) == nil {
			// a block which was sent as an answer is no proposal which was checked: it is checked as one when its parent is known
			c.wantLocked(from, b.ParentHash())
			c.parkUncheckedLocked(b)
			return
		}
		if err := c.be.StoreBlock(b); err != nil {
			c.logger.Debug("A block which was asked for does not pass", "err", err)
			return
		}
		delete(c.wanted, hash)
		c.sawProposalLocked(b) // a block which was asked for: the sibling of a block the leader sealed twice
		c.storedLocked(hash)
	}
	c.retryLocked(from)
}

// retryLocked takes again what waited for a block.
func (c *Core) retryLocked(from common.Address) {
	if w := c.wantQC; w != nil {
		if c.processQCLocked(w, from) {
			c.wantQC = nil
		}
	}
	if b := c.be.GetBlock(c.qcHigh.Hash); b != nil && c.qcHigh.Round > 0 {
		if err := c.be.SetHead(b); err != nil {
			c.logger.Debug("The head could not be set on the block of qc_high", "err", err)
		}
	}
	// what is taken again is not the message which is being handled: it is not passed on as if it were
	saved := c.in
	c.in = nil
	defer func() { c.in = saved }()
	for ph, p := range c.pending {
		if c.be.GetBlock(p.ParentHash()) != nil {
			delete(c.pending, ph)
			if e, err := types.ExtractFastHotStuffExtra(p.Header()); err == nil {
				c.handleProposalLocked(c.leaderAfter(p.ParentHash(), e.Round), p, e)
			}
		}
	}
	for ph, p := range c.unchecked {
		if _, ok := c.wins.After(p.ParentHash()); !ok || !c.leaderKnown(p.ParentHash()) {
			continue
		}
		e, err := types.ExtractFastHotStuffExtra(p.Header())
		if err != nil {
			delete(c.unchecked, ph)
			continue
		}
		if e.TC != nil && e.TC.HighQC != nil {
			if _, ok := c.wins.After(e.TC.HighQC.Hash); !ok {
				continue
			}
		}
		delete(c.unchecked, ph)
		leader := c.leaderAfter(p.ParentHash(), e.Round)
		if c.cfg.Relay {
			// the proposal is passed on as the leader sent it, the message which is being handled is another one
			if data, err := rlp.EncodeToBytes(p); err == nil {
				if payload, err := rlp.EncodeToBytes(&envelope{Code: msgProposal, Data: data}); err == nil {
					c.in = &inbound{from: leader, payload: payload}
				}
			}
		}
		c.onProposalLocked(leader, p)
		c.in = nil
	}
	c.replayEarlyLocked()
}

// ---------------------------------------------------------------------------------------------------------------------
// Votes and timeouts.

// storedLocked tells the core that the block is stored: the votes which waited for its validators are taken.
func (c *Core) storedLocked(hash common.Hash) {
	list := c.early[hash]
	if list == nil {
		return
	}
	delete(c.early, hash)
	saved := c.in
	defer func() { c.in = saved }()
	for _, e := range list {
		c.in = &inbound{from: e.from, payload: e.payload}
		c.onVoteLocked(e.from, e.v)
	}
}

// parkVoteLocked keeps a vote for a block which is not known: the validators which certify it are the ones of the block. What is
// kept is bounded.
func (c *Core) parkVoteLocked(from common.Address, v *voteMsg) {
	if v.Round+1 < c.round || v.Round > c.round+maxAhead || c.in == nil {
		return
	}
	list := c.early[v.Hash]
	if list == nil && len(c.early) >= maxPending {
		c.purgeLocked()
	}
	if list == nil && len(c.early) >= maxPending || len(list) >= 4*c.size() {
		return
	}
	c.early[v.Hash] = append(list, &earlyVote{from: from, payload: c.in.payload, v: v})
	c.wantLocked(from, v.Hash) // the block comes from whoever has it: with it the votes are counted
}

func (c *Core) onVoteLocked(from common.Address, v *voteMsg) {
	if v.Round+1 < c.round || v.Round > c.round+maxAhead {
		return // before the window of the block is looked up: it is a fold of the chain
	}
	w, ok := c.wins.Of(v.Hash)
	if ok && c.leaders != nil && !c.leaderKnown(v.Hash) {
		ok = false // the leader of the next round is drawn from the ancestors of the block: until they are here the vote waits
	}
	if !ok {
		if _, fixed := c.wins.(fixedWindows); fixed && w != nil {
			// the validators are the ones of the genesis, so the vote is checked before it waits: junk does not fill the table
			if !c.mayBeAuthor(v.Signer, from) {
				return
			}
			if signer, err := w.Certs.VoteSigner(v.Round, v.Hash, v.Sig, v.Signer); err != nil || !c.mayBeMember(signer) {
				return
			}
		}
		c.parkVoteLocked(from, v)
		return
	}
	if c.leaderAfter(v.Hash, v.Round+1) != c.addr {
		c.passVoteLocked(v, w)
		return
	}
	c.sawVoteLocked(from, v, w)
	if v.Round+1 < c.round || v.Round > c.round+maxAhead {
		return
	}
	if v.Round <= c.qcHigh.Round {
		c.noteLateVoteLocked(from, v, w) // the round has its QC: the vote is not counted
		return
	}
	// a validator which has voted in the round is not checked again: with BLS keys a check is a pairing
	if c.certs.BLS() {
		if _, dup := c.voted[v.Round][v.Signer]; dup {
			return
		}
	}
	if !c.mayBeAuthor(v.Signer, from) {
		return
	}
	signer, err := w.Certs.VoteSigner(v.Round, v.Hash, v.Sig, v.Signer)
	if err != nil || !c.isAuthorIn(w, signer, from) {
		return
	}
	// one vote of a validator in a round counts, whatever the block: more would let one validator fill the table
	if _, dup := c.voted[v.Round][signer]; dup {
		return
	}
	if c.voted[v.Round] == nil {
		c.voted[v.Round] = map[common.Address]*ballot{}
	}
	c.voted[v.Round][signer] = &ballot{hash: v.Hash, sig: common.CopyBytes(v.Sig)}
	key := voteKey{v.Round, v.Hash}
	set := c.votes[key]
	if set == nil {
		set = map[common.Address][]byte{}
		c.votes[key] = set
	}
	set[signer] = v.Sig
	signed := make(map[common.Address]bool, len(set))
	for a := range set {
		signed[a] = true
	}
	if !w.Certs.Holds(signed) {
		return
	}
	jq, err := w.Certs.BuildQC(v.Round, v.Hash, set)
	if err != nil {
		c.logger.Error("A QC could not be made", "round", v.Round, "err", err)
		return
	}
	qc := types.FastHotStuffQCOf(jq)
	delete(c.votes, key)
	c.remember(vkey(rlpHash(qc), w))
	c.processQCLocked(qc, c.addr)
}

func (c *Core) onTimerLocked(round uint64) {
	if !c.started || round != c.round {
		return
	}
	c.timeoutLocked(false)
}

func (c *Core) onTimer(round uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onTimerLocked(round)
}

// timeoutLocked stops voting in the round and sends the NEW-VIEW message (a signed timeout with the highest QC). The first
// one of a round goes to the leader of the next round only: it makes the AggQC from a quorum of them (Fast-HotStuff,
// Algorithm 3). It is sent again, with the timer doubled, until the round changes, and then to every validator (the
// paper leaves the synchroniser open: this is the one of Jolteon, kept for when the leader of the next round is not
// there). echo is true when f+1 validators were heard timing out: that one goes to all, too.
func (c *Core) timeoutLocked(echo bool) {
	r := c.round
	// the first timeout of a round which was itself entered after a failed round (r > qc_high+1) goes to all: the next leader
	// may be faulty too, and the leader-only message would cost a whole timer more for each faulty leader in a row
	wide := echo || r > c.qcHigh.Round+1
	if c.lastTimeout < r || c.lastVote < r {
		// the promise is written before the timeout leaves, and kept in memory only when it is written (a failed write is tried again by the timer)
		oldTimeout, oldVote := c.lastTimeout, c.lastVote
		c.lastTimeout = r
		if c.lastVote < r {
			c.lastVote = r
		}
		if err := c.persistLocked(); err != nil {
			c.lastTimeout, c.lastVote = oldTimeout, oldVote
			c.logger.Error("Safety data not saved, no timeout", "err", err)
			c.armTimerLocked()
			return
		}
	} else {
		c.resends++
		wide = true
	}
	sig, who, err := c.signTimeout(r, c.qcHigh.Round)
	if err != nil {
		c.logger.Error("A timeout could not be signed", "err", err)
		c.armTimerLocked() // as for a failed write: the timer tries again, the validator does not wait for a message to wake it
		return
	}
	t := &timeoutMsg{Round: r, HighQC: c.qcHigh, Sig: sig, Signer: who}
	if c.tcLast != nil && c.tcLast.Round+1 == r && c.qcHigh.Round != r-1 {
		t.TC = c.tcLast
	}
	c.logger.Debug("Round timed out", "round", r, "qc", c.qcHigh.Round)
	if wide {
		c.broadcastLocked(msgTimeout, t)
	} else if next := c.leader(r + 1); next != c.addr {
		c.sendLocked(next, msgTimeout, t)
	}
	c.onTimeoutLocked(c.addr, t)
	c.armTimerLocked()
}

func (c *Core) onTimeoutLocked(from common.Address, t *timeoutMsg) {
	if t.Round < c.round || t.HighQC == nil || t.HighQC.Round >= t.Round {
		return
	}
	if !c.mayBeAuthor(t.Signer, from) || t.HighQC.Round+4*maxAhead < c.qcHigh.Round {
		return // not signed by its sender, or of a QC so old that it counts for nothing (and its window is a long fold of the chain)
	}
	// the validators which a timeout counts for are the ones after the block of its highest QC (they make the TC with it)
	w, ok := c.wins.After(t.HighQC.Hash)
	if !ok {
		// the block is asked for, and the timeout comes again (the validators send it again, with the timer doubled)
		c.wantLocked(from, t.HighQC.Hash)
		return
	}
	signer, err := w.Certs.TimeoutSigner(t.Round, t.HighQC.Round, t.Sig, t.Signer)
	if err != nil || !c.isAuthorIn(w, signer, from) {
		return
	}
	// from is the peer: only a call of this validator itself (from == c.addr) is not checked, never a message of a peer
	// which has the signature of this validator
	if from != c.addr && c.verifyQC(t.HighQC) != nil {
		return
	}
	// the TC which the timeout carries is not signed by its validator: it is checked before the timeout is passed on
	if t.TC == nil || c.verifyTC(t.TC) == nil {
		c.passOnLocked(signer, msgTimeout, t.Round)
	}
	// The certificates prove themselves, however far ahead they are: a validator which was away follows them. Only what is
	// kept for a certificate of our own is bounded: else one which is more than maxAhead behind would drop the very messages
	// which bring it forward, and the chain would stop when its vote is needed.
	if t.TC != nil {
		c.processTCLocked(t.TC, from)
	}
	if t.HighQC.Round > 0 {
		c.processQCLocked(t.HighQC, from)
	}
	if t.Round < c.round || t.Round > c.round+maxAhead {
		return
	}
	set := c.timeouts[t.Round]
	if set == nil {
		set = map[common.Address]*timeoutMsg{}
		c.timeouts[t.Round] = set
	}
	if old, ok := set[signer]; ok && old.HighQC.Round >= t.HighQC.Round {
		return
	}
	set[signer] = t
	// f+1 validators which timed out in a round of this one or above make this one time out
	if c.lastTimeout < c.round {
		count := 0
		seen := map[common.Address]bool{}
		for r, s := range c.timeouts {
			if r >= c.round {
				for a := range s {
					if !seen[a] && c.isValidator(a) { // a validator which was dropped does not make this one time out
						seen[a] = true
						count++
					}
				}
			}
		}
		if count >= c.f()+1 {
			c.timeoutLocked(true)
		}
	}
	if t.Round >= c.round {
		c.formTCLocked(t.Round, set, from)
	}
}

// formTCLocked makes the TC of the round from its timeouts when a quorum holds: the TC has the highest QC of the timeouts it
// counts, and its quorums are the ones of the validators after the block of that QC. When the highest does not make a quorum
// there, the next one down is tried (the timeouts of a lower QC are counted by every higher one).
func (c *Core) formTCLocked(round uint64, set map[common.Address]*timeoutMsg, hint common.Address) {
	msgs := make([]*timeoutMsg, 0, len(set))
	for _, m := range set {
		msgs = append(msgs, m)
	}
	sort.Slice(msgs, func(i, j int) bool { return msgs[i].HighQC.Round > msgs[j].HighQC.Round })
	var last uint64 = ^uint64(0)
	for _, m := range msgs {
		high := m.HighQC
		if high.Round == last {
			continue
		}
		last = high.Round
		w, ok := c.wins.After(high.Hash)
		if !ok {
			continue
		}
		signed := map[common.Address]bool{}
		var timeouts []jcert.Timeout
		for a, x := range set {
			if x.HighQC.Round <= high.Round && w.Has(a) {
				signed[a] = true
				timeouts = append(timeouts, jcert.Timeout{Signer: a, HighQCRound: x.HighQC.Round, Sig: x.Sig})
			}
		}
		if !w.Certs.Holds(signed) {
			continue
		}
		jt, err := w.Certs.BuildTC(round, timeouts, high.AsJolteon())
		if err != nil {
			c.logger.Error("A TC could not be made", "round", round, "err", err)
			return
		}
		tc := types.FastHotStuffTCOf(jt)
		tc.HighQC = high
		// the timeouts were checked one by one, each against the window after its own highest QC; the TC is checked as a whole against
		// the window after the highest one, as the peers will check it: a leader never proposes (and never caches as checked) a TC which
		// they would refuse, which would be a bad proposal with its seal on it
		if err := verifyTCOnly(w.Certs, tc); err != nil {
			c.logger.Error("A TC which was made does not verify, the next QC down is tried", "round", round, "highQC", high.Round, "err", err)
			continue
		}
		c.remember(vkey(rlpHash(tc), w))
		if high.Round > 0 {
			if qw, ok := c.wins.Of(high.Hash); ok {
				c.remember(vkey(rlpHash(high), qw))
			}
		}
		c.processTCLocked(tc, hint)
		return
	}
}

// formOf tells whether the Signer of a vote or a timeout is of the form of the chain: it names the validator with BLS keys, and
// is zero (and not in the encoding) without them.
func (c *Core) formOf(signer common.Address) bool {
	return c.certs.BLS() || signer == (common.Address{})
}

// signVote signs a vote: with the key of the node in the form with signatures, with the BLS key in a chain which has them (and
// then the vote names its signer).
func (c *Core) signVote(round uint64, hash common.Hash) ([]byte, common.Address, error) {
	if !c.certs.BLS() {
		sig, err := c.be.Sign(types.FastHotStuffVoteHash(round, hash))
		return sig, common.Address{}, err
	}
	sig := c.wins.Head().Certs.SignVote(round, hash)
	if sig == nil {
		return nil, common.Address{}, errNoBLSKey
	}
	return sig, c.addr, nil
}

// signTimeout is signVote for a timeout.
func (c *Core) signTimeout(round, highQCRound uint64) ([]byte, common.Address, error) {
	if !c.certs.BLS() {
		sig, err := c.be.Sign(types.FastHotStuffTimeoutHash(c.genesis, round, highQCRound))
		return sig, common.Address{}, err
	}
	sig := c.wins.Head().Certs.SignTimeout(round, highQCRound)
	if sig == nil {
		return nil, common.Address{}, errNoBLSKey
	}
	return sig, c.addr, nil
}

// canonicalSigner tells whether the encoding of a vote or timeout is the one its fields give. The optional trailing Signer can be
// written as the zero address, which decodes to the same message and is 21 bytes longer: a peer could make a second payload of
// any message that way, which the relay would count as another one. Only a zero Signer can be written that way.
func canonicalSigner(data []byte, signer common.Address, v interface{}) bool {
	if signer != (common.Address{}) {
		return true
	}
	again, err := rlp.EncodeToBytes(v)
	return err == nil && bytes.Equal(again, data)
}
