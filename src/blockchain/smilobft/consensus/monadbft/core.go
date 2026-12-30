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

// Package monadbft is the MonadBFT consensus engine (Jalalzai, Babel, Komatovic, Klenze, Das, Elsheimy, Setrin,
// Bergschneider, Gilkalaye, arXiv 2502.20692): chained, the 2-chain commit, a block which got the votes of f+1 correct
// validators is proposed again after a failed view (tail-forking resistance), a no-endorsement certificate lets a leader
// drop a block which too few validators voted for, and a block is speculatively committed on its QC. The core is the
// protocol, the backend puts it on the node. Not built: the backup QCs (leader fault isolation) and the QC made of the
// tip votes of the timeout messages: both are for latency, the validators still accept such a QC.
package monadbft

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/jevid"
	"go-smilo/src/blockchain/smilobft/consensus/monadcert"
	"go-smilo/src/blockchain/smilobft/consensus/relay"
	"go-smilo/src/blockchain/smilobft/consensus/reproposal"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// The messages of the engine.
const (
	msgProposal         = 1  // a proposal
	msgVote             = 2  // a vote, to the leader of the next view
	msgTimeout          = 3  // a validator timed out in a view
	msgTC               = 4  // a timeout certificate
	msgProposalRequest  = 5  // the leader of the next view asks for the block of the high tip (a TC)
	msgProposalResponse = 6  // the block
	msgNERequest        = 7  // the leader of the next view asks for a no-endorsement (a TC)
	msgNE               = 8  // a no-endorsement
	msgGetBlock         = 9  // the hash of a block which the sender is missing
	msgBlock            = 10 // the answer
	// msgSignedRequest is a request of the leader of the next view which is signed, for a network with a relay (Config.Relay): the
	// request which a validator passes on has to say who made it
	msgSignedRequest = 11
	// msgQC is a QC which a validator sends: the backup QC which the leader of its view makes of the votes sent to it, or the QC of a
	// proposal or a timeout which a validator sends to the leader of its view (fastrecovery.go)
	msgQC = 12
)

const (
	maxAhead   = 32
	maxPending = 32
	// commitStall times the number of validators views without a commit double the round timer once more.
	commitStall   = 4
	maxTimerShift = 5
	maxTimer      = 60 * time.Second
	getBlockEvery = 500 * time.Millisecond
	verifiedMax   = 4096
	votedWindow   = 128 // the proposal ids the validator remembers to have voted for
)

var (
	errStopped    = errors.New("monadbft: the core is stopped")
	errNotMember  = errors.New("monadbft: the sender is not a validator")
	errBadMessage = errors.New("monadbft: bad message")
)

// Host is what the core needs of the node.
type Host interface {
	Address() common.Address
	Validators() []common.Address
	Genesis() common.Hash
	Sign(hash common.Hash) ([]byte, error)
	Send(to common.Address, payload []byte) error
	Broadcast(payload []byte) error
	// IsPeer tells whether a validator is a peer of this node, and Forward sends a payload to the validators which are,
	// except the ones named: both are for a network in which the validators are not all peers of each other (Config.Relay).
	IsPeer(to common.Address) bool
	Forward(payload []byte, except ...common.Address) error
	// GetBlock returns a block the node has, in the chain or not. StoreBlock checks it (the header rules, the execution) and keeps it
	// without making it the head; idempotent.
	GetBlock(hash common.Hash) *types.Block
	StoreBlock(b *types.Block) error
	// SetHead makes the block the head of the chain (the block of the highest QC). Safe says the block is speculatively committed,
	// Finalize that it is committed (with its ancestors). FinalizedNumber is the number of the finalized block of the chain.
	SetHead(b *types.Block) error
	FinalizedNumber() uint64
	Safe(b *types.Block)
	Finalize(b *types.Block)
	// Save keeps the safety data on disk before a message which depends on it leaves; Load returns what was saved, nil if nothing.
	Save(data []byte) error
	Load() ([]byte, error)
}

// Config is the clock of the core.
type Config struct {
	BlockPeriod  time.Duration
	RoundTimeout time.Duration
	MaxDrift     time.Duration
	Now          func() time.Time
	// Relay makes the validator pass on what it has checked of the others and send what has to reach one validator through its
	// peers when that validator is not one: for a network whose validators are not all peers of each other (relay.go).
	Relay bool
	// Certs makes and checks the BLS certificates of a chain with "bls-keys" (consensus/monadcert). Nil: the chain has lists of
	// signatures, which the types check themselves, as the engine has since its first release.
	Certs *monadcert.Certifier
	// Evidence keeps what the core finds of validators which signed two things where one is allowed, or signed a proposal which does not
	// hold (evidence.go). Nil: nothing is kept.
	Evidence *jevid.Store
}

// safety is what is written to disk: what the validator promised.
type safety struct {
	View         uint64
	HighestVoted uint64
	Proposed     uint64
	HighQC       *types.MonadQC
	LocalTip     *types.MonadTip `rlp:"nil"`
	LastTC       *types.MonadTC  `rlp:"nil"`
	Voted        []common.Hash
	NESent       []uint64
}

type proposalMsg struct {
	View  uint64
	Block *types.Block
	Sig   []byte
	TC    *types.MonadTC  `rlp:"nil"`
	NEC   *types.MonadNEC `rlp:"nil"`
	// Bind is the signature of the leader over the proposal id and the hashes of the TC and the NEC (types.MonadBindHash): the signature of
	// the proposal covers the id only, and a TC or an NEC which the leader did not sign proves nothing against it. A proposal which has
	// one of them carries it, and one which has neither does not (nil, not empty). Trailing and optional, so a proposal without a TC and an NEC
	// encodes as before.
	Bind []byte `rlp:"optional"`
}

type voteMsg struct {
	View      uint64
	BlockHash common.Hash
	Sig       []byte
	// Signer names the validator in a chain with BLS keys: a BLS signature cannot be recovered to an address. Zero (and not in the
	// encoding) without them.
	Signer common.Address `rlp:"optional"`
}

type timeoutMsg struct {
	View    uint64
	Tip     *types.MonadTip `rlp:"nil"`
	TipVote []byte
	QC      *types.MonadQC `rlp:"nil"`
	LastQC  *types.MonadQC `rlp:"nil"`
	LastTC  *types.MonadTC `rlp:"nil"`
	Sig     []byte
	// Signer names the validator in a chain with BLS keys, as in voteMsg. It signs the timeout, and the TipVote, which is a vote.
	Signer common.Address `rlp:"optional"`
}

type neMsg struct {
	View   uint64
	QCView uint64
	Sig    []byte
	// Signer names the validator in a chain with BLS keys, as in voteMsg.
	Signer common.Address `rlp:"optional"`
}

// earlyVote is a vote which came before the block it is for.
type earlyVote struct {
	from common.Address
	v    *voteMsg
}

// earlyMax bounds the votes which wait for a block; a validator has its share.
const (
	earlyMax   = 8 * maxPending
	earlyShare = 2 * maxAhead
)

type envelope struct {
	Code uint8
	Data []byte
}

type servedKey struct {
	to   common.Address
	hash common.Hash
}

type reqKey struct {
	from common.Address
	view uint64
}

// Need is what the leader of the view has to make a block of: the QC the block extends, and what proves the leader may.
type Need struct {
	View uint64
	QC   *types.MonadQC
	TC   *types.MonadTC
	NEC  *types.MonadNEC
}

// Snapshot is what Seal needs to know of the core.
type Snapshot struct {
	View   uint64
	Leader common.Address
	HighQC *types.MonadQC
	Need   *Need // nil when this node has nothing to make a block for
}

// recovery is the block recovery of the leader which has a TC with a high tip whose block it does not have.
type recovery struct {
	tc        *types.MonadTC
	nes       map[common.Address][]byte
	requested map[common.Address]bool
	timer     *time.Timer
}

// Core is the protocol of one validator.
type Core struct {
	be      Host
	cfg     Config
	addr    common.Address
	chain   types.MonadChain
	wins    Windows // the validators of a block: the host's when the validators change by votes, else the ones of the genesis for every block
	dyn     bool    // the validators change by votes (the host has windows)
	n, q    int
	genesis common.Hash
	logger  log.Logger

	mu           sync.Mutex
	started      bool
	view         uint64
	highestVoted uint64
	proposed     uint64
	highQC       *types.MonadQC
	localTip     *types.MonadTip
	lastTC       *types.MonadTC
	voted        []common.Hash
	neSent       []uint64
	committed    uint64
	commitRound  uint64 // the view of the certificate of the last commit, or the one the node started in
	safeNumber   uint64
	resends      uint
	timedOut     uint64 // the view this node broadcast a timeout in last

	need     *Need
	rec      *recovery
	votes    map[common.Hash]map[common.Address][]byte
	voteView map[common.Hash]uint64
	voters   map[uint64]map[common.Address]struct{}
	timeouts map[uint64]map[common.Address]*timeoutMsg
	seen     map[common.Hash]struct{}
	pending  map[common.Hash]*proposalMsg
	early    map[common.Hash][]earlyVote // the votes for a block this node does not have yet (a chain with votes: the voters are the validators of the window of the block)
	earlyN   int
	pendFrom map[common.Hash]common.Address // the validator a proposal which waits for its parent came from (a chain with votes: it is checked when the parent is there)
	asked    map[common.Hash]time.Time
	served   map[servedKey]time.Time
	reqs     map[reqKey]struct{}
	wanted   map[common.Hash]struct{}
	wantQC   *types.MonadQC
	verified map[common.Hash]struct{}
	gate     *relay.Gate            // what was passed on (Config.Relay)
	in       *inbound               // the message which is being handled, for the relay
	expected map[common.Hash]uint64 // the blocks which a request which was passed on asks for, with the view of its TC
	timer    *time.Timer
	changed  chan struct{}

	// evidence (evidence.go): the first proposal of each leader in a view, the first vote of each validator, the first QC of a view, the ids
	// which were looked at, and the budgets of what is verified for them
	props      map[propKey]*firstProp
	ballots    map[uint64]map[common.Address]*ballot
	qcs        map[uint64]*types.MonadQC
	certDone   map[uint64]struct{}
	sawID      map[common.Hash]struct{}
	altChecks  map[checkKey]int
	lateChecks map[checkKey]int
	propChecks map[checkKey]int
	badChecks  map[checkKey]int
	faults     faultKit // the faults of a validator for the live tests (fault_on.go), nothing in a release build

	// fast recovery (fastrecovery.go): what was done with a QC (sent, broadcast, passed on) so that it is done once, the QCs of each sender which
	// were verified in a view, and the tip votes of the timeouts of a view
	qcSent         map[qcDuty]struct{}
	qcChecks       map[checkKey]int
	tipVotes       map[common.Hash]map[common.Address][]byte
	tipView        map[common.Hash]uint64
	propSeen       map[uint64]struct{} // the views of which a valid proposal came (the backup QC is not sent to a leader which proposed)
	noFastRecovery bool                // the engine without the backup QC and the QC of tip votes, for the tests which show what they are for
	// leaders is the host's leader reputation (reputation.go), nil for the rotation; waits says that the leader of a view needs blocks which
	// may not be here yet (a chain whose validators change, or with a reputation)
	leaders Leaders
	waits   bool
}

// NewCore makes the core of a validator.
func NewCore(be Host, cfg Config) *Core {
	vals := be.Validators()
	chain := types.MonadChain{Validators: vals, Genesis: be.Genesis()}
	if cfg.Certs != nil { // not a typed nil in the interface: the chain without BLS keys has the zero value
		chain.Certs = cfg.Certs
	}
	c := &Core{
		be: be, cfg: cfg, addr: be.Address(), chain: chain, n: len(vals), wins: fixedWindows{&Win{Chain: chain, Certs: cfg.Certs}},
		q: types.JolteonQuorum(len(vals)), genesis: be.Genesis(), logger: log.New("engine", "monadbft", "validator", be.Address()),
		votes: map[common.Hash]map[common.Address][]byte{}, voteView: map[common.Hash]uint64{}, voters: map[uint64]map[common.Address]struct{}{},
		timeouts: map[uint64]map[common.Address]*timeoutMsg{}, seen: map[common.Hash]struct{}{}, pending: map[common.Hash]*proposalMsg{},
		asked: map[common.Hash]time.Time{}, served: map[servedKey]time.Time{}, reqs: map[reqKey]struct{}{}, wanted: map[common.Hash]struct{}{},
		verified: map[common.Hash]struct{}{}, changed: make(chan struct{}),
		gate: relay.New(relayAgain(cfg)), expected: map[common.Hash]uint64{}, pendFrom: map[common.Hash]common.Address{}, early: map[common.Hash][]earlyVote{},
		props: map[propKey]*firstProp{}, ballots: map[uint64]map[common.Address]*ballot{}, qcs: map[uint64]*types.MonadQC{}, certDone: map[uint64]struct{}{},
		sawID: map[common.Hash]struct{}{}, altChecks: map[checkKey]int{}, lateChecks: map[checkKey]int{}, propChecks: map[checkKey]int{}, badChecks: map[checkKey]int{},
		faults: newFaultKit(),
		qcSent: map[qcDuty]struct{}{}, qcChecks: map[checkKey]int{}, tipVotes: map[common.Hash]map[common.Address][]byte{}, tipView: map[common.Hash]uint64{}, propSeen: map[uint64]struct{}{},
	}
	if l, ok := be.(Leaders); ok && l.ReputationOn() {
		c.leaders = l
		c.chain.Leaders = l.LeaderAfter
		c.wins = fixedWindows{&Win{Chain: chain, Certs: cfg.Certs, RepOn: true}}
	}
	if w, ok := be.(Windows); ok {
		c.wins, c.dyn = w, true
		c.chain.Windows = winAdapter{w}
	}
	c.waits = c.dyn || c.leaders != nil
	return c
}

// head is the validators this node talks to: the lists in effect and pending after the head of the chain (the ones of the genesis, on a chain
// whose validators are fixed).
func (c *Core) head() *Win { return c.wins.Head() }

func (c *Core) f() int                            { return c.head().F() }
func (c *Core) size() int                         { return len(c.head().Union()) }
func (c *Core) minQuorum() int                    { return c.head().MinQuorum() }
func (c *Core) isValidator(a common.Address) bool { return c.head().Has(a) }

// leaderAfter is the leader of the view among the validators of a block which extends the block with this hash and carries a QC of the
// view qcView for it, false when the block is not known. The leader of a view is not a function of the view: a checkpoint which a QC
// commits changes the list in effect for the blocks which carry that QC, and not for the ones which carry an older one (a view which follows
// a TC).
func (c *Core) leaderAfter(hash common.Hash, qcView, view uint64) (common.Address, bool) {
	if c.leaders != nil {
		// with a leader reputation the leader comes from the ancestors of the block too: false until their headers are here
		return c.leaders.LeaderAfter(hash, qcView, view)
	}
	w, ok := c.wins.After(hash, qcView)
	if !ok {
		return common.Address{}, false
	}
	return w.Leader(view), true
}

// leader is the leader of the view as the high QC says: for the view after the QC it is the one of the block which extends it, for a later one
// the best this node knows before the TC is. Where the certificate of the view is known (a proposal, a vote, a TC, a need) the exact one is
// asked for: leaderAfter, tcLeader.
func (c *Core) leader(view uint64) common.Address {
	l, _ := c.leaderAfter(c.highQC.BlockHash, c.highQC.View, view)
	return l
}

// tcWindow is the window of the block which the proposal after the TC extends: the one of the high QC, or the one of the parent of the block
// of the high tip (a proposal again of the tip has that parent, and so has the block made with an NEC).
func (c *Core) tcWindow(tc *types.MonadTC) (*Win, bool) {
	switch {
	case tc.HighQC != nil:
		return c.wins.After(tc.HighQC.BlockHash, tc.HighQC.View)
	case tc.HighTip != nil && tc.HighTip.Header != nil:
		qv, ok := safeTipQCView(tc.HighTip)
		if !ok {
			return nil, false
		}
		return c.wins.After(tc.HighTip.Header.ParentHash, qv)
	}
	return nil, false
}

// tcLeader is the leader of the view after the TC, zero when its window is not known.
func (c *Core) tcLeader(tc *types.MonadTC) common.Address {
	if c.leaders != nil {
		// the block which the proposal after the TC extends, and the QC view it carries (tcWindow)
		switch {
		case tc.HighQC != nil:
			l, _ := c.leaderAfter(tc.HighQC.BlockHash, tc.HighQC.View, tc.View+1)
			return l
		case tc.HighTip != nil && tc.HighTip.Header != nil:
			qv, ok := safeTipQCView(tc.HighTip)
			if !ok {
				return common.Address{}
			}
			l, _ := c.leaderAfter(tc.HighTip.Header.ParentHash, qv, tc.View+1)
			return l
		}
		return common.Address{}
	}
	if w, ok := c.tcWindow(tc); ok {
		return w.Leader(tc.View + 1)
	}
	return common.Address{}
}

// anchorHashes are the blocks which the window of a certificate depends on.
func anchorHashes(qc *types.MonadQC, tc *types.MonadTC, tip *types.MonadTip) []common.Hash {
	var out []common.Hash
	if qc != nil {
		out = append(out, qc.BlockHash)
	}
	if tc != nil {
		if tc.HighQC != nil {
			out = append(out, tc.HighQC.BlockHash)
		}
		if tc.HighTip != nil && tc.HighTip.Header != nil {
			out = append(out, tc.HighTip.Header.ParentHash)
		}
	}
	if tip != nil && tip.Header != nil {
		out = append(out, tip.Header.ParentHash)
	}
	return out
}

// askUnknown asks the validator which sent a certificate for the block it could not be judged by, when that was the reason: the window of a
// block is known only with the block. The certificate is not kept (it has not been checked): it comes again, with the timer.
func (c *Core) askUnknown(err error, hashes []common.Hash) {
	if !c.waits || !errors.Is(err, types.ErrMonadBlockUnknown) { // a chain without votes and without a leader reputation has no window which waits for a block
		return
	}
	from := c.addr
	if c.in != nil {
		from = c.in.from
	}
	for _, h := range hashes {
		if h != (common.Hash{}) && c.be.GetBlock(h) == nil {
			c.wantLocked(from, h)
		}
	}
}

// bls tells whether the chain has BLS keys: its certificates are aggregates, and its votes, timeouts and no-endorsements name their signer.
func (c *Core) bls() bool { return c.cfg.Certs != nil }

// formOf tells whether the Signer of a vote, a timeout or a no-endorsement is of the form of the chain: it names the validator with BLS
// keys (a zero one is refused), and is zero (and not in the encoding) without them.
func (c *Core) formOf(signer common.Address) bool {
	return c.bls() == (signer != common.Address{})
}

// canonicalSigner tells whether the encoding of a vote, a timeout or a no-endorsement leaves out the optional trailing Signer when it is the
// zero address. The Signer can be written as the zero address, which decodes to the same message and is 21 bytes longer: a peer could
// make a second payload of any message that way, which the relay would count as another one. It is a count of the items of the list
// (the Signer is the last field of the struct), not an encoding of the message again: on a chain without BLS keys it costs nothing, and
// it adds no rule about any other part of the message (before the Signer existed an item more than the fields was a decode error).
func canonicalSigner(data []byte, signer common.Address, v interface{}) bool {
	if signer != (common.Address{}) {
		return true
	}
	content, _, err := rlp.SplitList(data)
	if err != nil {
		return false
	}
	items, err := rlp.CountValues(content)
	if err != nil {
		return false
	}
	return items == reflect.TypeOf(v).Elem().NumField()-1
}

// mayBeAuthor is the check of isAuthor which needs no signature, for the claim of a message of the BLS form (a pairing is paid only for a
// message which can be accepted): the signer is a validator, and without a relay it is the peer the message came from.
func (c *Core) mayBeAuthor(claimed, from common.Address) bool {
	if !c.bls() {
		return true
	}
	return c.isValidator(claimed) && (c.cfg.Relay || claimed == from)
}

var errNoBLSKey = errors.New("monadbft: this node has no BLS key to sign with: the one registered for the validator is not the one it holds")

// signVote signs a vote (and the TipVote of a timeout, which is one): with the key of the node without BLS keys, with the BLS key on a
// chain which has them (and then the message names its signer).
func (c *Core) signVote(view uint64, hash common.Hash) ([]byte, common.Address, error) {
	if !c.bls() {
		sig, err := c.be.Sign(types.MonadVoteHash(view, hash))
		return sig, common.Address{}, err
	}
	sig := c.cfg.Certs.SignVote(view, hash)
	if sig == nil {
		return nil, common.Address{}, errNoBLSKey
	}
	return sig, c.addr, nil
}

// signTimeout is signVote for a timeout.
func (c *Core) signTimeout(view, tipView, qcView uint64) ([]byte, common.Address, error) {
	if !c.bls() {
		sig, err := c.be.Sign(types.MonadTimeoutHash(c.genesis, view, tipView, qcView))
		return sig, common.Address{}, err
	}
	sig := c.cfg.Certs.SignTimeout(view, tipView, qcView)
	if sig == nil {
		return nil, common.Address{}, errNoBLSKey
	}
	return sig, c.addr, nil
}

// signNE is signVote for a no-endorsement.
func (c *Core) signNE(view, qcView uint64) ([]byte, common.Address, error) {
	if !c.bls() {
		sig, err := c.be.Sign(types.MonadNEHash(c.genesis, view, qcView))
		return sig, common.Address{}, err
	}
	sig := c.cfg.Certs.SignNE(view, qcView)
	if sig == nil {
		return nil, common.Address{}, errNoBLSKey
	}
	return sig, c.addr, nil
}

// voteSigner is the validator which signed a vote: the one the signature recovers to, or the one the message names with BLS keys, if its
// key verifies the signature.
func (c *Core) voteSigner(w *Win, view uint64, hash common.Hash, sig []byte, claimed common.Address) (common.Address, error) {
	if c.bls() {
		return w.Certs.VoteSigner(view, hash, sig, claimed)
	}
	if claimed != (common.Address{}) {
		return common.Address{}, monadcert.ErrSigner
	}
	return types.JolteonRecover(types.MonadVoteHash(view, hash), sig)
}

// timeoutSigner is voteSigner for a timeout.
func (c *Core) timeoutSigner(w *Win, view, tipView, qcView uint64, sig []byte, claimed common.Address) (common.Address, error) {
	if c.bls() {
		return w.Certs.TimeoutSigner(view, tipView, qcView, sig, claimed)
	}
	if claimed != (common.Address{}) {
		return common.Address{}, monadcert.ErrSigner
	}
	return types.JolteonRecover(types.MonadTimeoutHash(c.genesis, view, tipView, qcView), sig)
}

// neSigner is voteSigner for a no-endorsement.
func (c *Core) neSigner(w *Win, view, qcView uint64, sig []byte, claimed common.Address) (common.Address, error) {
	if c.bls() {
		return w.Certs.NESigner(view, qcView, sig, claimed)
	}
	if claimed != (common.Address{}) {
		return common.Address{}, monadcert.ErrSigner
	}
	return types.JolteonRecover(types.MonadNEHash(c.genesis, view, qcView), sig)
}

// buildQC is the QC of the votes (each already checked): the signatures in the order of the addresses, or the aggregate of a chain with
// BLS keys.
func (c *Core) buildQC(w *Win, view uint64, hash common.Hash, votes map[common.Address][]byte) (*types.MonadQC, error) {
	if c.bls() {
		return w.Certs.BuildQC(view, hash, votes)
	}
	qc := &types.MonadQC{View: view, BlockHash: hash}
	for _, a := range sortedAddrs(votes) {
		qc.Sigs = append(qc.Sigs, votes[a])
	}
	return qc, nil
}

// buildNEC is buildQC for the no-endorsements.
func (c *Core) buildNEC(w *Win, view, qcView uint64, nes map[common.Address][]byte) (*types.MonadNEC, error) {
	if c.bls() {
		return w.Certs.BuildNEC(view, qcView, nes)
	}
	nec := &types.MonadNEC{View: view, HighTipQCView: qcView}
	for _, a := range sortedAddrs(nes) {
		nec.Sigs = append(nec.Sigs, nes[a])
	}
	return nec, nil
}

func sortedAddrs(m map[common.Address][]byte) []common.Address {
	out := make([]common.Address, 0, len(m))
	for a := range m {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return string(out[i][:]) < string(out[j][:]) })
	return out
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

// Start loads what the validator promised and enters the view.
func (c *Core) Start(head *types.Block) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.started {
		return errors.New("monadbft: the core is started")
	}
	data, err := c.be.Load()
	if err != nil {
		return err
	}
	c.highQC = &types.MonadQC{View: 0, BlockHash: c.genesis}
	if len(data) > 0 {
		var s safety
		if err := rlp.DecodeBytes(data, &s); err != nil {
			return fmt.Errorf("the safety data is not readable: %w", err)
		}
		// what the file holds is checked in the form of the chain: a file of the other form (the chain was changed under it, or the file
		// is another's) would make a validator which signs and sends certificates which every other validator refuses
		if s.HighQC != nil {
			// a certificate of a block this node does not have (yet) cannot be judged: the file is this validator's own, and it
			// was checked before it was written
			if err := c.verifyQC(s.HighQC); err != nil && !errors.Is(err, types.ErrMonadBlockUnknown) {
				return fmt.Errorf("the safety data holds a QC which does not hold on this chain: %w", err)
			}
		}
		if s.LocalTip != nil {
			if err := c.verifyTip(s.LocalTip); err != nil && !errors.Is(err, types.ErrMonadBlockUnknown) {
				return fmt.Errorf("the safety data holds a tip which does not hold on this chain: %w", err)
			}
		}
		if s.LastTC != nil {
			if err := c.verifyTC(s.LastTC); err != nil && !errors.Is(err, types.ErrMonadBlockUnknown) {
				return fmt.Errorf("the safety data holds a TC which does not hold on this chain: %w", err)
			}
		}
		c.view, c.highestVoted, c.proposed = s.View, s.HighestVoted, s.Proposed
		if s.HighQC != nil {
			c.highQC = s.HighQC
		}
		c.localTip, c.lastTC, c.voted, c.neSent = s.LocalTip, s.LastTC, s.Voted, s.NESent
	}
	if c.view <= c.highQC.View {
		c.view = c.highQC.View + 1
	}
	c.committed = c.be.FinalizedNumber()
	c.safeNumber, c.commitRound = c.committed, c.view
	c.started = true
	if len(data) == 0 {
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

// Stop stops the timers; messages are refused.
func (c *Core) Stop() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.started = false
	if c.timer != nil {
		c.timer.Stop()
	}
	if c.rec != nil && c.rec.timer != nil {
		c.rec.timer.Stop()
	}
}

// Snapshot is the state Seal needs.
func (c *Core) Snapshot() Snapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := Snapshot{View: c.view, Leader: c.leader(c.view), HighQC: c.highQC}
	if c.need != nil && c.need.View == c.view && c.proposed < c.view {
		n := *c.need
		s.Need = &n
		// the leader of the view which has a need is the one of the window of the QC the block carries
		if l, ok := c.leaderAfter(n.QC.BlockHash, n.QC.View, n.View); ok {
			s.Leader = l
		}
	}
	return s
}

// Changed returns a channel which is closed when the view, the QC or the need changes.
func (c *Core) Changed() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.changed
}

func (c *Core) notifyLocked() {
	close(c.changed)
	c.changed = make(chan struct{})
}

// Committed is the number of the highest committed block.
func (c *Core) Committed() uint64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.committed
}

func (c *Core) persistLocked() error {
	voted := c.voted
	if len(voted) > votedWindow {
		voted = voted[len(voted)-votedWindow:]
		c.voted = voted
	}
	ne := c.neSent
	if len(ne) > votedWindow {
		ne = ne[len(ne)-votedWindow:]
		c.neSent = ne
	}
	data, err := rlp.EncodeToBytes(&safety{View: c.view, HighestVoted: c.highestVoted, Proposed: c.proposed, HighQC: c.highQC,
		LocalTip: c.localTip, LastTC: c.lastTC, Voted: voted, NESent: ne})
	if err != nil {
		return err
	}
	return c.be.Save(data)
}

func (c *Core) timerLocked() time.Duration {
	shift := uint(0)
	if c.view > c.highQC.View+1 {
		shift = uint(c.view - c.highQC.View - 1)
	}
	shift += c.resends
	// A view which needs a little more than the timer would else time out every other time, while certificates are made and
	// no views in a row are certified: so the timer also grows while nothing is committed.
	if c.view > c.commitRound {
		shift += uint((c.view - c.commitRound) / uint64(commitStall*c.size()))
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
	view := c.view
	c.timer = time.AfterFunc(c.timerLocked(), func() { c.onTimer(view) })
}

func (c *Core) onTimer(view uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.started || view != c.view {
		return
	}
	c.timeoutLocked()
}

// blockExtra is the extra data of a block, and ok false for the genesis (view 0).
func blockView(b *types.Block) (uint64, *types.MonadExtra, bool) {
	if b.NumberU64() == 0 {
		return 0, nil, true
	}
	e, err := types.ExtractMonadExtra(b.Header())
	if err != nil || e.QC == nil {
		return 0, nil, false
	}
	return e.BlockView, e, true
}

func rlpHash(x interface{}) common.Hash {
	b, _ := rlp.EncodeToBytes(x)
	return types.RLPHash(b)
}

func (c *Core) remember(h common.Hash) {
	if len(c.verified) >= verifiedMax {
		c.verified = map[common.Hash]struct{}{}
	}
	c.verified[h] = struct{}{}
}

func (c *Core) verifyQC(qc *types.MonadQC) error {
	if qc == nil {
		return types.ErrInvalidMonadQC
	}
	if qc.View == 0 {
		return c.chain.VerifyQC(qc)
	}
	h := rlpHash(qc)
	if _, ok := c.verified[h]; ok {
		return nil
	}
	if err := c.chain.VerifyQC(qc); err != nil {
		c.askUnknown(err, anchorHashes(qc, nil, nil))
		return err
	}
	c.remember(h)
	return nil
}

func (c *Core) verifyTC(tc *types.MonadTC) error {
	h := rlpHash(tc)
	if _, ok := c.verified[h]; ok {
		return nil
	}
	if err := tc.Verify(c.chain); err != nil {
		c.askUnknown(err, anchorHashes(nil, tc, nil))
		return err
	}
	c.remember(h)
	c.noteTipLocked(tc.HighTip) // checked with the TC: its signature is its leader's
	return nil
}

// verifyTip is ValidFreshTip, with a cache.
func (c *Core) verifyTip(t *types.MonadTip) error {
	if t == nil {
		return types.ErrInvalidMonadTip
	}
	h := rlpHash(t)
	if _, ok := c.verified[h]; ok {
		return nil
	}
	if err := c.chain.VerifyFreshTip(t); err != nil {
		c.askUnknown(err, anchorHashes(nil, nil, t))
		return err
	}
	c.remember(h)
	c.noteTipLocked(t)
	return nil
}

// HandleMessage handles a message of the validator from.
func (c *Core) HandleMessage(from common.Address, payload []byte) (err error) {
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
	if c.leaders != nil {
		// with a leader reputation the leader of a view is read from the headers of the ancestors of a block: a certificate for a block whose
		// headers are not here is not judged, the block is asked for (askUnknown) and the certificate comes again; the peer is not at fault
		defer func() {
			if errors.Is(err, types.ErrMonadBlockUnknown) {
				err = nil
			}
		}()
	}
	decode := func(v interface{}) error {
		if err := rlp.DecodeBytes(env.Data, v); err != nil {
			return errBadMessage
		}
		return nil
	}
	switch env.Code {
	case msgProposal:
		var p proposalMsg
		if err := decode(&p); err != nil || p.Block == nil || reproposal.CheckBody(p.Block) != nil {
			return errBadMessage
		}
		return c.onProposalLocked(from, &p)
	case msgVote:
		var v voteMsg
		if err := decode(&v); err != nil || !c.formOf(v.Signer) || !canonicalSigner(env.Data, v.Signer, &v) {
			return errBadMessage
		}
		return c.onVoteLocked(from, &v)
	case msgTimeout:
		var t timeoutMsg
		if err := decode(&t); err != nil || !c.formOf(t.Signer) || !canonicalSigner(env.Data, t.Signer, &t) {
			return errBadMessage
		}
		return c.onTimeoutMsgLocked(from, &t)
	case msgTC:
		var tc types.MonadTC
		if err := decode(&tc); err != nil {
			return err
		}
		return c.onTCLocked(from, &tc)
	case msgProposalRequest, msgNERequest:
		var tc types.MonadTC
		if err := decode(&tc); err != nil {
			return err
		}
		return c.onRequestLocked(from, env.Code, &tc)
	case msgProposalResponse:
		var b types.Block
		if err := decode(&b); err != nil {
			return err
		}
		if reproposal.CheckBody(&b) != nil {
			return errBadMessage
		}
		c.passResponseLocked(&b)
		c.onProposalResponseLocked(from, &b)
	case msgNE:
		var ne neMsg
		if err := decode(&ne); err != nil || !c.formOf(ne.Signer) || !canonicalSigner(env.Data, ne.Signer, &ne) {
			return errBadMessage
		}
		c.passNELocked(&ne)
		return c.onNELocked(from, &ne)
	case msgQC:
		var qc types.MonadQC
		if err := decode(&qc); err != nil {
			return errBadMessage
		}
		return c.onQCMsgLocked(from, &qc)
	case msgSignedRequest:
		var rm requestMsg
		if !c.cfg.Relay || decode(&rm) != nil {
			return errBadMessage
		}
		return c.onSignedRequestLocked(from, &rm)
	case msgGetBlock:
		var h common.Hash
		if err := decode(&h); err != nil {
			return err
		}
		key := servedKey{from, h}
		if t, ok := c.served[key]; ok && time.Since(t) < getBlockEvery {
			break
		}
		if len(c.served) > 1024 {
			c.served = map[servedKey]time.Time{}
		}
		c.served[key] = time.Now()
		if b := c.be.GetBlock(h); b != nil {
			c.sendLocked(from, msgBlock, b)
		}
	case msgBlock:
		var b types.Block
		if err := decode(&b); err != nil {
			return err
		}
		if reproposal.CheckBody(&b) != nil {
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
	data := encode(code, v)
	if to == c.addr {
		go func() { _ = c.HandleMessage(c.addr, data) }()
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

func (c *Core) wantLocked(from common.Address, hash common.Hash) {
	if len(c.wanted) < 4*maxPending {
		c.wanted[hash] = struct{}{}
	}
	c.requestLocked(from, hash)
}

// ---------------------------------------------------------------------------------------------------------------------
// Views, QCs and commits.

// incrementLocked is IncrementView: the view after the certificate (a QC, or a TC), if it is higher than this one.
func (c *Core) incrementLocked(certView uint64, tc *types.MonadTC) {
	if certView+1 <= c.view {
		return
	}
	c.view = certView + 1
	c.lastTC = tc
	c.resends = 0
	c.need = nil
	if c.rec != nil {
		if c.rec.timer != nil {
			c.rec.timer.Stop()
		}
		c.rec = nil
	}
	if err := c.persistLocked(); err != nil {
		c.logger.Error("Safety data not saved", "err", err)
	}
	for v := range c.timeouts {
		if v+1 < c.view {
			delete(c.timeouts, v)
		}
	}
	for v := range c.voters {
		if v+1 < c.view {
			delete(c.voters, v)
		}
	}
	for id, v := range c.voteView {
		if v+1 < c.view {
			delete(c.voteView, id)
			delete(c.votes, id)
		}
	}
	for id, p := range c.pending {
		if p.View < c.view {
			delete(c.pending, id)
			delete(c.pendFrom, id)
		}
	}
	for k := range c.reqs {
		if k.view+1 < c.view {
			delete(c.reqs, k)
		}
	}
	c.pruneFastRecoveryLocked()
	c.pruneEvidenceLocked(c.view)
	c.armTimerLocked()
	c.notifyLocked()
}

// processQCLocked takes a QC which has been verified: it moves the high QC, the head, the commits and the view.
func (c *Core) processQCLocked(qc *types.MonadQC, hint common.Address) {
	c.sawQCLocked(qc) // before the branch is judged: a QC of a branch which was left is the very one to compare
	// the validators of a block are the ones its own branch says: a quorum of validators which were voted out of the final chain can certify a
	// block of a branch which forked before the vote, and it must not become the high QC
	if c.dyn && qc.View > 0 && !c.wins.Descends(qc.BlockHash) {
		c.logger.Warn("A QC for a block of a branch which the final block is not on", "qc", qc.View)
		return
	}
	if qc.View > c.highQC.View {
		c.highQC = qc
		if err := c.persistLocked(); err != nil {
			c.logger.Error("Safety data not saved", "err", err)
		}
		c.notifyLocked()
	}
	if qc.View == 0 {
		return
	}
	c.incrementLocked(qc.View, nil)
	b := c.be.GetBlock(qc.BlockHash)
	if b == nil {
		if c.wantQC == nil || c.wantQC.View < qc.View {
			c.wantQC = qc
		}
		c.wantLocked(hint, qc.BlockHash)
		return
	}
	bv, _, ok := blockView(b)
	if !ok || bv > qc.View {
		c.logger.Warn("A QC for a block of a later view", "qc", qc.View, "block", bv)
		return
	}
	if err := c.be.StoreBlock(b); err != nil {
		c.logger.Warn("The block of a QC does not pass", "hash", qc.BlockHash, "err", err)
		return
	}
	if qc.View >= c.highQC.View {
		if err := c.be.SetHead(b); err != nil {
			c.logger.Error("The head could not be set", "hash", qc.BlockHash, "err", err)
		}
	}
	c.commitLocked(qc, b, bv)
}

// commitLocked is CommitAndSpecCommit: a QC of the view of the block (a fresh proposal) commits the block speculatively; with the QC of its
// parent in the view before, it commits the parent.
func (c *Core) commitLocked(qc *types.MonadQC, b *types.Block, bv uint64) {
	if b.NumberU64() == 0 || bv != qc.View {
		return // not a fresh proposal: a QC of a proposal again never commits
	}
	if b.NumberU64() > c.safeNumber {
		c.safeNumber = b.NumberU64()
		c.be.Safe(b)
	}
	_, e, _ := blockView(b)
	if e == nil || qc.View != e.QC.View+1 {
		return
	}
	if g := c.be.GetBlock(e.QC.BlockHash); g != nil && g.NumberU64() > c.committed {
		c.committed, c.commitRound = g.NumberU64(), qc.View
		c.be.Finalize(g)
	}
}

// reconcileLocked puts the head back on the block of the high QC, after learning from the head what it knows.
func (c *Core) reconcileLocked(head *types.Block) {
	if head.NumberU64() > 0 {
		if _, e, ok := blockView(head); ok && e != nil && e.QC.BlockHash == head.ParentHash() && c.verifyQC(e.QC) == nil {
			c.processQCLocked(e.QC, c.addr)
		}
	}
	target := c.highQC.BlockHash
	if c.need != nil && c.need.View == c.view {
		target = c.need.QC.BlockHash // the block the leader must extend: the head stays there for the worker
	}
	if head.Hash() != target {
		if b := c.be.GetBlock(target); b != nil {
			if err := c.be.SetHead(b); err != nil {
				c.logger.Error("The head could not be put back", "err", err)
			}
		} else if target == c.highQC.BlockHash && c.highQC.View > 0 {
			c.wantLocked(c.addr, c.highQC.BlockHash)
		}
	}
}

// OnHead is called when the head of the chain changed.
func (c *Core) OnHead(head *types.Block) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.started || head == nil {
		return
	}
	c.reconcileLocked(head)
}

// ---------------------------------------------------------------------------------------------------------------------
// Proposals.

func isFresh(p *proposalMsg, e *types.MonadExtra) bool { return freshShape(e, p.View, p.TC, p.NEC) }

// tipOf is the tip of a fresh proposal: without the TC when it has an NEC, with a TC which has a high QC otherwise.
func tipOf(p *proposalMsg) *types.MonadTip {
	return freshTip(p.Block.Header(), p.View, p.Sig, p.TC, p.NEC)
}

// validProposalLocked is ValidProposal, without the execution of the block: the signature of the leader, the Bind of a proposal which has a
// TC or an NEC, and then the rules of proposalRules. The error of a rule is the second return value: a proposal which was signed and bound
// by its leader and does not hold is what evidence is made of.
func (c *Core) validProposalLocked(p *proposalMsg, e *types.MonadExtra, lead common.Address) error {
	hash := p.Block.Hash()
	id := types.MonadProposalID(hash, p.View)
	if signer, err := types.JolteonRecover(id, p.Sig); err != nil || signer != lead {
		return errors.New("not signed by the leader of its view")
	}
	if p.TC != nil || p.NEC != nil {
		th, nh := types.MonadAttachmentHashes(p.TC, p.NEC)
		if signer, err := types.JolteonRecover(types.MonadBindHash(id, th, nh), p.Bind); err != nil || signer != lead {
			return errors.New("the TC and the NEC of the proposal are not bound by its leader")
		}
	} else if p.Bind != nil {
		return errors.New("a Bind on a proposal which has no TC and no NEC")
	}
	if err := proposalRules(c, p.Block.Header(), p.View, p.Sig, e, p.TC, p.NEC); err != nil {
		return ruleError{err}
	}
	return nil
}

// ruleError is a rule of a proposal which does not hold, for a proposal whose leader signed it (and its Bind): the evidence of a bad proposal.
type ruleError struct{ error }

func (r ruleError) Unwrap() error { return r.error }

func (c *Core) onProposalLocked(from common.Address, p *proposalMsg) error {
	if p.View+evidenceViews < c.view || p.View > c.view+maxAhead {
		return nil
	}
	_, e, ok := blockView(p.Block)
	if !ok || e == nil || p.Block.NumberU64() == 0 {
		return nil
	}
	// a second proposal of a view is compared before the checks which drop it: the view may have moved, the parent may not be known yet, the
	// sender may not be the leader (the signature is)
	c.sawProposalLocked(from, p, e)
	if p.View < c.view {
		// the view went on by the QC (the backup QC, a QC of tip votes) before the proposal came: its block is the one the QC certifies, if the
		// hash says so, and then there is no need to ask for it
		if _, wanted := c.wanted[p.Block.Hash()]; wanted {
			c.onBlockLocked(from, p.Block)
		}
		return nil
	}
	id := types.MonadProposalID(p.Block.Hash(), p.View)
	if _, dup := c.seen[id]; dup {
		return nil
	}
	if c.waits && c.be.GetBlock(p.Block.ParentHash()) == nil {
		// the leader of the view, and the validators whose quorums the QC needs, are the ones of the window of the parent: it cannot be
		// judged before the parent is here. It waits (and is checked then), within bounds.
		c.parkLocked(from, id, p)
		return nil
	}
	// the leader of the view, and the one of the block, among the validators of the window of the block: the parent which it extends and the
	// QC it carries
	lead, known := c.leaderAfter(p.Block.ParentHash(), e.QC.View, p.View)
	if !known || (!c.cfg.Relay && from != lead) {
		return nil
	}
	if bl, _ := c.leaderAfter(p.Block.ParentHash(), e.QC.View, e.BlockView); p.Block.Coinbase() != bl {
		return nil
	}
	if err := c.validProposalLocked(p, e, lead); err != nil {
		var rule ruleError
		if errors.As(err, &rule) {
			c.sawBadProposalLocked(from, p, lead, rule.error)
		}
		c.logger.Debug("A proposal which is not valid", "view", p.View, "err", err)
		return fmt.Errorf("monadbft: a proposal which is not valid: %w", err)
	}
	if len(c.seen) > 4*verifiedMax {
		c.seen = map[common.Hash]struct{}{}
	}
	c.seen[id] = struct{}{}
	c.propSeen[p.View] = struct{}{}
	c.passOnLocked(lead, msgProposal, p.View)
	if c.be.GetBlock(p.Block.ParentHash()) == nil {
		if len(c.pending) < maxPending {
			c.pending[id] = p
		}
		c.wantLocked(from, p.Block.ParentHash())
		return nil
	}
	c.handleProposalLocked(from, p, e)
	return nil
}

// parkLocked keeps a proposal which waits for its parent, and asks for the parent. Nothing of it has been checked: the table is bounded, and
// no validator takes more than its share of it, so that one which sends proposals for blocks which do not exist cannot push the others'
// out. A coalition of more validators than the share allows can fill it: the proposals which were pushed out come again with the timer.
func (c *Core) parkLocked(from common.Address, id common.Hash, p *proposalMsg) {
	if _, dup := c.pending[id]; dup {
		return
	}
	share := maxPending / (c.f() + 1)
	if share < 2 {
		share = 2
	}
	held := 0
	for pid := range c.pending {
		if c.pendFrom[pid] == from {
			held++
		}
	}
	if len(c.pending) >= maxPending || held >= share {
		return // no room for this sender: nothing is kept and nothing is asked for (junk proposals would make requests for made up parents)
	}
	c.pending[id] = p
	c.pendFrom[id] = from
	c.wantLocked(from, p.Block.ParentHash())
}

func (c *Core) handleProposalLocked(from common.Address, p *proposalMsg, e *types.MonadExtra) {
	// the certificates of the proposal: the view and the high QC (the QC of the block is the one of its parent)
	if p.TC != nil {
		if p.TC.HighQC != nil {
			c.processQCLocked(p.TC.HighQC, from)
		}
		c.incrementLocked(p.TC.View, p.TC)
	}
	c.processQCLocked(e.QC, from)
	if p.TC == nil && p.NEC == nil && e.QC.View+1 == p.View {
		// the proposal after a QC: the leader of its view broadcasts it, the others send it to that leader; after the vote, which is first in the queues
		defer c.qcDutiesLocked(e.QC, false)
	}
	if p.View != c.view || p.View <= c.highestVoted {
		return
	}
	if !c.wins.Descends(p.Block.ParentHash()) {
		return // a branch which the final block is not on
	}
	if drift := c.maxDrift(); p.Block.Time() > uint64(c.now().Add(drift).Unix()) {
		c.logger.Warn("A proposal from the future, not voted for", "view", p.View, "time", p.Block.Time())
		return
	}
	if err := c.be.StoreBlock(p.Block); err != nil {
		c.logger.Warn("A proposal which does not pass", "view", p.View, "hash", p.Block.Hash(), "err", err)
		return
	}
	defer c.replayEarlyLocked() // the votes which waited for this block, after this validator's own vote (they can move the view)
	tip := c.tipForVote(p, e)
	sig, signer, err := c.signVote(c.view, tip.Header.Hash())
	if err != nil {
		c.logger.Warn("No vote: it cannot be signed", "view", c.view, "err", err)
		return
	}
	prevTip, prevVoted, prevList := c.localTip, c.highestVoted, c.voted
	c.localTip = tip
	c.highestVoted = c.view
	c.voted = append(c.voted[:len(c.voted):len(c.voted)], types.MonadProposalID(tip.Header.Hash(), c.view))
	if err := c.persistLocked(); err != nil {
		// what was not saved is not kept: the timeout of this view would sign a vote for this tip (its TipVote) from memory, and after a
		// restart the validator, which has no record of it, could vote for another block of the view: two votes, which are evidence
		c.localTip, c.highestVoted, c.voted = prevTip, prevVoted, prevList
		c.logger.Error("Safety data not saved, no vote", "err", err)
		return
	}
	c.sendVoteLocked(&voteMsg{View: c.view, BlockHash: tip.Header.Hash(), Sig: sig, Signer: signer})
}

// tipForVote is GetTip: the tip of a fresh proposal, the high tip of the TC of a proposal again.
func (c *Core) tipForVote(p *proposalMsg, e *types.MonadExtra) *types.MonadTip {
	if isFresh(p, e) {
		return tipOf(p)
	}
	return p.TC.HighTip
}

func (c *Core) onBlockLocked(from common.Address, b *types.Block) {
	hash := b.Hash()
	if c.be.GetBlock(hash) == nil && b.NumberU64() > 0 {
		_, wanted := c.wanted[hash]
		parentOf := false
		for _, p := range c.pending {
			if p.Block.ParentHash() == hash {
				parentOf = true
			}
		}
		if !wanted && !parentOf {
			return
		}
		if c.be.GetBlock(b.ParentHash()) == nil {
			c.wantLocked(from, b.ParentHash())
			// the block is kept as a proposal which waits: no, it has no proposal; the parent is asked and the block is asked again
			return
		}
		if err := c.be.StoreBlock(b); err != nil {
			c.logger.Debug("A block which was asked for does not pass", "err", err)
			return
		}
		delete(c.wanted, hash)
	}
	c.retryLocked(from)
}

func (c *Core) retryLocked(from common.Address) {
	defer c.replayEarlyLocked()
	defer func() {
		// the leader of the view after a TC could not be told before the block of the TC was here
		if c.leaders != nil && c.lastTC != nil && c.lastTC.View+1 == c.view && (c.need == nil || c.need.View != c.view) {
			c.createProposalOnTCLocked(c.lastTC)
		}
	}()
	if w := c.wantQC; w != nil {
		if c.be.GetBlock(w.BlockHash) != nil {
			c.wantQC = nil
			c.processQCLocked(w, from)
		}
	}
	if b := c.be.GetBlock(c.highQC.BlockHash); b != nil && c.highQC.View > 0 {
		if err := c.be.SetHead(b); err != nil {
			c.logger.Debug("The head could not be set on the block of the high QC", "err", err)
		}
	}
	for id, p := range c.pending {
		if c.be.GetBlock(p.Block.ParentHash()) != nil {
			delete(c.pending, id)
			from := c.pendFrom[id]
			delete(c.pendFrom, id)
			if c.waits {
				// parked before it was checked: the whole check now
				_ = c.onProposalLocked(from, p)
				continue
			}
			if _, e, ok := blockView(p.Block); ok && e != nil {
				c.handleProposalLocked(c.leader(p.View), p, e)
			}
		}
	}
}

// ---------------------------------------------------------------------------------------------------------------------
// Votes, timeouts, certificates.

func (c *Core) onVoteLocked(from common.Address, v *voteMsg) error {
	// the leader of the next view is the one of the window of a block which extends the voted block, with the QC these votes make; the voters
	// are the ones of the window of the voted block, and a QC needs a quorum of each of its lists
	next, known := c.leaderAfter(v.BlockHash, v.View, v.View+1)
	w, wok := c.wins.Of(v.BlockHash)
	if !known || !wok {
		if c.waits && c.be.GetBlock(v.BlockHash) == nil {
			c.parkVoteLocked(from, v) // before the block: counted when it is here
		}
		c.passVoteLocked(v)
		return nil
	}
	// the leader of the view of the vote counts it too (the backup QC, fastrecovery.go); the vote goes on towards the leader of the next view
	cur, curKnown := c.voteLeader(v)
	counts := next == c.addr || (!c.noFastRecovery && curKnown && cur == c.addr)
	if !counts {
		c.passVoteLocked(v)
		return nil
	}
	stale := v.View < c.view || v.View > c.view+maxAhead || v.View <= c.highQC.View
	if v.View <= c.highQC.View {
		// the view has its QC: a vote which is not counted any more is compared with the first one of its validator
		signer, checked := c.secondVoteLocked(from, v, w, true)
		if stale && next != c.addr {
			if checked {
				c.passCheckedVoteLocked(v, signer) // its signature was checked above: once
			} else {
				c.passVoteLocked(v)
			}
		}
		if stale {
			return nil
		}
	}
	if stale {
		if next != c.addr {
			c.passVoteLocked(v)
		}
		return nil
	}
	// the cheap checks first: with BLS keys the check of the signature is a pairing, paid only for a vote which can be counted
	if !c.mayBeAuthor(v.Signer, from) {
		return fmt.Errorf("monadbft: a vote which is not the sender's")
	}
	if _, dup := c.voters[v.View][v.Signer]; dup && c.bls() {
		c.secondVoteLocked(from, v, w, false) // the vote of this validator was counted: a vote for another block is the fault
		return nil
	}
	if c.bls() && !w.Has(v.Signer) {
		return fmt.Errorf("monadbft: a vote of a validator which is not in the window of the block")
	}
	signer, err := c.voteSigner(w, v.View, v.BlockHash, v.Sig, v.Signer)
	if err != nil || !c.isAuthor(signer, from) || !w.Has(signer) {
		return fmt.Errorf("monadbft: a vote which is not the sender's")
	}
	c.passCheckedVoteLocked(v, signer)                   // towards the leader which does not count it here (relay only: nothing without it); the gate lets it by once
	c.noteVoteLocked(signer, v.View, v.BlockHash, v.Sig) // the first vote of the validator in the view, or a second one for another block
	if _, dup := c.voters[v.View][signer]; dup {
		return nil
	}
	if c.voters[v.View] == nil {
		c.voters[v.View] = map[common.Address]struct{}{}
	}
	c.voters[v.View][signer] = struct{}{}
	id := types.MonadProposalID(v.BlockHash, v.View)
	set := c.votes[id]
	if set == nil {
		set = map[common.Address][]byte{}
		c.votes[id] = set
		c.voteView[id] = v.View
	}
	set[signer] = v.Sig
	if !holdsOf(w, set) {
		return nil
	}
	qc, err := c.buildQC(w, v.View, v.BlockHash, set)
	if err != nil {
		c.logger.Error("A QC could not be built", "view", v.View, "err", err)
		return nil
	}
	delete(c.votes, id)
	delete(c.voteView, id)
	c.remember(rlpHash(qc))
	c.processQCLocked(qc, c.addr)
	if cur == c.addr && curKnown {
		c.broadcastQCLocked(qc) // the backup QC: the leader of the view makes it, whoever leads the next view
	}
	c.proposeOnQCLocked(qc)
	return nil
}

// parkVoteLocked keeps a vote for a block this node does not have: the validators it needs to count for, and the leader which counts it, are
// the ones of the window of the block. Nothing of it has been checked, so the table is bounded and a validator has its share; the block is asked
// for from the validator which sent the vote.
func (c *Core) parkVoteLocked(from common.Address, v *voteMsg) {
	if v.View < c.view || v.View > c.view+maxAhead || v.View <= c.highQC.View {
		return
	}
	held := 0
	for _, l := range c.early {
		for _, e := range l {
			if e.from == from {
				held++
			}
		}
	}
	if c.earlyN >= earlyMax || held >= earlyShare {
		return
	}
	for _, e := range c.early[v.BlockHash] {
		// the same vote again: the signature is the same (the signer field is empty on a chain without BLS keys, and the votes of several
		// validators come through one peer with a relay)
		if e.from == from && e.v.View == v.View && e.v.Signer == v.Signer && bytes.Equal(e.v.Sig, v.Sig) {
			return
		}
	}
	c.early[v.BlockHash] = append(c.early[v.BlockHash], earlyVote{from, v})
	c.earlyN++
	c.wantLocked(from, v.BlockHash)
}

// replayEarlyLocked counts the votes which waited for a block, for the blocks which are known now, and drops the ones of views which are gone.
func (c *Core) replayEarlyLocked() {
	if c.earlyN == 0 {
		return
	}
	var ready []common.Hash
	for h, l := range c.early {
		if c.be.GetBlock(h) != nil {
			ready = append(ready, h)
			continue
		}
		kept := l[:0]
		for _, e := range l {
			if e.v.View >= c.view {
				kept = append(kept, e)
			}
		}
		c.earlyN -= len(l) - len(kept)
		if len(kept) == 0 {
			delete(c.early, h)
		} else {
			c.early[h] = kept
		}
	}
	for _, h := range ready {
		l := c.early[h]
		delete(c.early, h)
		c.earlyN -= len(l)
		// a vote which waited is not the message in hand: the proposal or the block which made it ready is c.in, and a vote which is not for
		// this node to count must not be passed on as if it were that message
		in := c.in
		c.in = nil
		for _, e := range l {
			_ = c.onVoteLocked(e.from, e.v)
		}
		c.in = in
	}
}

// proposeOnQCLocked is CreateProposalBasedOnQC: this validator leads the view after the QC, and needs a block which extends it.
func (c *Core) proposeOnQCLocked(qc *types.MonadQC) {
	if lead, _ := c.leaderAfter(qc.BlockHash, qc.View, qc.View+1); lead != c.addr || c.view != qc.View+1 || c.proposed >= c.view {
		return
	}
	if n := c.need; n != nil && n.View == c.view && n.TC == nil && n.NEC == nil && n.QC.View == qc.View && n.QC.BlockHash == qc.BlockHash {
		return // the QC came by another way too (the votes, the backup QC, the tip votes)
	}
	c.setNeedLocked(&Need{View: c.view, QC: c.faultQC(qc)}) // the QC itself in a release build
}

// setNeedLocked puts the head on the block the next block extends, and tells Seal.
func (c *Core) setNeedLocked(n *Need) {
	c.need = n
	if b := c.be.GetBlock(n.QC.BlockHash); b != nil && n.QC.View > 0 {
		if err := c.be.SetHead(b); err != nil {
			c.logger.Debug("The head could not be set on the block to extend", "err", err)
		}
	}
	c.notifyLocked()
}

// Propose is the proposal of a block which this validator made: its header is complete and sealed.
func (c *Core) Propose(b *types.Block) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.started {
		return errStopped
	}
	n := c.need
	lead := common.Address{}
	if n != nil {
		lead, _ = c.leaderAfter(n.QC.BlockHash, n.QC.View, n.View)
	}
	if n == nil || n.View != c.view || lead != c.addr || c.proposed >= c.view {
		return fmt.Errorf("monadbft: no block to make in view %d", c.view)
	}
	_, e, ok := blockView(b)
	if !ok || e == nil || e.BlockView != c.view || e.QC.BlockHash != n.QC.BlockHash || e.QC.View != n.QC.View || b.ParentHash() != n.QC.BlockHash {
		return errors.New("monadbft: the block is not the one the view needs")
	}
	return c.broadcastProposalLocked(b, n.TC, n.NEC)
}

func (c *Core) broadcastProposalLocked(b *types.Block, tc *types.MonadTC, nec *types.MonadNEC) error {
	id := types.MonadProposalID(b.Hash(), c.view)
	sig, err := c.be.Sign(id)
	if err != nil {
		return err
	}
	p := &proposalMsg{View: c.view, Block: b, Sig: sig, TC: tc, NEC: nec}
	if tc != nil || nec != nil {
		// both signatures are made before the proposal is written to disk: a proposal is not sent without the Bind which makes the TC and the NEC its own
		th, nh := types.MonadAttachmentHashes(tc, nec)
		if p.Bind, err = c.be.Sign(types.MonadBindHash(id, th, nh)); err != nil {
			return err
		}
	}
	c.proposed = c.view
	c.need = nil
	if err := c.persistLocked(); err != nil {
		c.proposed = c.view - 1
		return err
	}
	c.broadcastLocked(msgProposal, p)
	c.onProposalLocked(c.addr, p)
	return nil
}

// createProposalOnTCLocked is CreateProposalBasedOnTC.
func (c *Core) createProposalOnTCLocked(tc *types.MonadTC) {
	lead := c.tcLeader(tc)
	if lead == (common.Address{}) && c.leaders != nil && c.view == tc.View+1 && c.proposed < c.view {
		// with a leader reputation nobody leads while the block of the TC (or the headers of its window) is not here: it is asked for, and the
		// proposal is made when it comes (retryLocked)
		c.askUnknown(types.ErrMonadBlockUnknown, anchorHashes(nil, tc, nil))
		return
	}
	if lead != c.addr || c.view != tc.View+1 || c.proposed >= c.view {
		return
	}
	if tc.HighQC != nil {
		c.setNeedLocked(&Need{View: c.view, QC: tc.HighQC, TC: tc})
		return
	}
	tipHash := tc.HighTip.Header.Hash()
	if b := c.be.GetBlock(tipHash); b != nil && c.be.StoreBlock(b) == nil {
		if err := c.broadcastProposalLocked(b, tc, nil); err != nil {
			c.logger.Error("A proposal again could not be made", "err", err)
		}
		return
	}
	c.recoverLocked(tc)
}

// recoverLocked is Recover (Algorithm 7): ask for the block and for the no-endorsements.
func (c *Core) recoverLocked(tc *types.MonadTC) {
	if c.rec != nil && c.rec.tc.View == tc.View {
		return
	}
	c.rec = &recovery{tc: tc, nes: map[common.Address][]byte{}, requested: map[common.Address]bool{}}
	c.askLocked(common.Address{}, msgNERequest, tc)
	c.requestBatchLocked()
	// the leader is one of the 2f+1: its own no-endorsement counts, if the rule allows it
	if ne := c.makeNELocked(tc); ne != nil {
		c.rec.nes[c.addr] = ne.Sig
	}
}

// requestBatchLocked asks f+1 validators which were not asked for the block, those who timed out with the high tip first, and again later.
func (c *Core) requestBatchLocked() {
	r := c.rec
	if r == nil {
		return
	}
	asked := 0
	// the validators of the window of the block the proposal extends: the ones which have the high tip, and those which no-endorse it
	win, ok := c.tcWindow(r.tc)
	if !ok {
		win = c.head()
	}
	for pass := 0; pass < 2 && asked < c.f()+1; pass++ {
		for _, v := range win.Union() {
			if v == c.addr || r.requested[v] || asked >= c.f()+1 {
				continue
			}
			if m := c.timeouts[r.tc.View][v]; pass == 0 && (m == nil || m.Tip == nil || m.Tip.Header.Hash() != r.tc.HighTip.Header.Hash()) {
				continue
			}
			r.requested[v] = true
			asked++
			c.askLocked(v, msgProposalRequest, r.tc)
		}
	}
	interval := c.cfg.RoundTimeout / 2
	if interval < 50*time.Millisecond {
		interval = 50 * time.Millisecond
	}
	view := r.tc.View
	if r.timer != nil {
		r.timer.Stop()
	}
	r.timer = time.AfterFunc(interval, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.started && c.rec != nil && c.rec.tc.View == view {
			c.requestBatchLocked()
		}
	})
}

func (c *Core) onProposalResponseLocked(from common.Address, b *types.Block) {
	r := c.rec
	if r == nil || r.tc.HighTip == nil || b.Hash() != r.tc.HighTip.Header.Hash() || c.view != r.tc.View+1 {
		return
	}
	if err := c.be.StoreBlock(b); err != nil {
		c.logger.Warn("The block of the high tip does not pass: it counts as missing", "err", err)
		return
	}
	tc := r.tc
	if r.timer != nil {
		r.timer.Stop()
	}
	c.rec = nil
	if c.proposed < c.view {
		if err := c.broadcastProposalLocked(b, tc, nil); err != nil {
			c.logger.Error("A proposal again could not be made", "err", err)
		}
	}
}

func (c *Core) onNELocked(from common.Address, ne *neMsg) error {
	r := c.rec
	if r == nil || ne.View != r.tc.View+1 || ne.QCView != tipQCView(r.tc.HighTip) {
		return nil
	}
	// the no-endorsers are the validators of the window of the NEC: the one of a block which extends the parent of the high tip
	w, ok := c.wins.After(r.tc.HighTip.Header.ParentHash, ne.QCView)
	if !ok {
		return nil
	}
	if !c.mayBeAuthor(ne.Signer, from) {
		return fmt.Errorf("monadbft: a no-endorsement which is not the sender's")
	}
	if _, dup := r.nes[ne.Signer]; dup && c.bls() {
		return nil
	}
	if c.bls() && !w.Has(ne.Signer) {
		return fmt.Errorf("monadbft: a no-endorsement of a validator which is not in the window of the NEC")
	}
	signer, err := c.neSigner(w, ne.View, ne.QCView, ne.Sig, ne.Signer)
	if err != nil || !c.isAuthor(signer, from) || !w.Has(signer) {
		return fmt.Errorf("monadbft: a no-endorsement which is not the sender's")
	}
	if _, dup := r.nes[signer]; dup {
		return nil
	}
	r.nes[signer] = ne.Sig
	if !holdsOf(w, r.nes) || c.proposed >= c.view {
		return nil
	}
	nec, err := c.buildNEC(w, ne.View, ne.QCView, r.nes)
	if err != nil {
		c.logger.Error("An NEC could not be built", "view", ne.View, "err", err)
		return nil
	}
	tc := r.tc
	if r.timer != nil {
		r.timer.Stop()
	}
	c.rec = nil
	// a fresh block on the QC of the tip, with the TC and the NEC
	qc := tipQC(tc.HighTip)
	c.setNeedLocked(&Need{View: c.view, QC: qc, TC: tc, NEC: nec})
	return nil
}

func tipQC(t *types.MonadTip) *types.MonadQC {
	e, _ := types.ExtractMonadExtra(t.Header)
	return e.QC
}

func tipQCView(t *types.MonadTip) uint64 { return tipQC(t).View }

// onRequestLocked is a ProposalRequest or an NERequest: from the leader of the view after the TC, with a TC which has a high tip.
func (c *Core) onRequestLocked(from common.Address, code uint8, tc *types.MonadTC) error {
	if tc.View+1 < c.view || tc.View > c.view+maxAhead || tc.HighTip == nil {
		return nil
	}
	if lead := c.tcLeader(tc); from != lead {
		if lead == (common.Address{}) {
			c.askUnknown(types.ErrMonadBlockUnknown, anchorHashes(nil, tc, nil)) // no leader for a window which is not known
		}
		return nil
	}
	key := reqKey{from, tc.View*16 + uint64(code)}
	if _, dup := c.reqs[key]; dup {
		return nil
	}
	if err := c.verifyTC(tc); err != nil {
		return fmt.Errorf("monadbft: a request with a TC which does not hold: %w", err)
	}
	c.reqs[key] = struct{}{}
	c.incrementLocked(tc.View, tc)
	switch code {
	case msgProposalRequest:
		if b := c.be.GetBlock(tc.HighTip.Header.Hash()); b != nil {
			c.answerLocked(from, msgProposalResponse, b)
		}
	case msgNERequest:
		if ne := c.makeNELocked(tc); ne != nil {
			c.answerLocked(from, msgNE, ne)
		}
	}
	return nil
}

// makeNELocked is ProcessNERequest: the no-endorsement of this validator for the high tip of the TC, or nil. None for a block this
// validator voted for, and one in a view; it is written to disk before it is given out.
func (c *Core) makeNELocked(tc *types.MonadTC) *neMsg {
	id := tc.HighTip.ProposalID()
	for _, v := range c.voted {
		if v == id {
			return nil
		}
	}
	for _, v := range c.neSent {
		if v == tc.View+1 {
			return nil
		}
	}
	qcView := tipQCView(tc.HighTip)
	sig, signer, err := c.signNE(tc.View+1, qcView)
	if err != nil {
		c.logger.Warn("No no-endorsement: it cannot be signed", "view", tc.View+1, "err", err)
		return nil
	}
	c.neSent = append(c.neSent, tc.View+1)
	if err := c.persistLocked(); err != nil {
		c.neSent = c.neSent[:len(c.neSent)-1]
		c.logger.Error("Safety data not saved, no NE", "err", err)
		return nil
	}
	return &neMsg{View: tc.View + 1, QCView: qcView, Sig: sig, Signer: signer}
}

// timeoutLocked stops voting in the view and tells the validators; it is sent again, with the timer doubled, until the view changes.
func (c *Core) timeoutLocked() {
	view := c.view
	if c.highestVoted < view {
		c.highestVoted = view
		if err := c.persistLocked(); err != nil {
			c.highestVoted = view - 1
			c.logger.Error("Safety data not saved, no timeout", "err", err)
			c.armTimerLocked()
			return
		}
	} else if c.timedOut == view {
		c.resends++
	}
	c.timedOut = view
	m := &timeoutMsg{View: view}
	if c.highQC.View == view-1 {
		m.LastQC = c.highQC
	} else if c.lastTC != nil && c.lastTC.View == view-1 {
		m.LastTC = c.lastTC
	} else {
		c.armTimerLocked()
		return
	}
	var sig []byte
	var err error
	if c.localTip == nil || c.localTip.View <= c.highQC.View {
		m.QC = c.highQC
		sig, m.Signer, err = c.signTimeout(view, 0, c.highQC.View)
	} else {
		m.Tip = c.localTip
		m.TipVote, _, err = c.signVote(view, c.localTip.Header.Hash())
		if err == nil {
			sig, m.Signer, err = c.signTimeout(view, c.localTip.View, tipQCView(c.localTip))
		}
	}
	if err != nil {
		c.logger.Warn("No timeout: it cannot be signed", "view", view, "err", err)
		c.armTimerLocked()
		return
	}
	m.Sig = sig
	c.logger.Debug("View timed out", "view", view, "qc", c.highQC.View)
	c.broadcastLocked(msgTimeout, m)
	c.onTimeoutMsgLocked(c.addr, m)
	c.armTimerLocked()
}

// validTimeoutLocked is ValidTimeoutMessage. It gives the validator which signed the timeout: the peer it came from, or with a
// relay any validator. The order is the cost: the shape of the message, who it claims to be from, the signatures of the sender (a
// pairing each with BLS keys), and only then the certificates it carries.
func (c *Core) validTimeoutLocked(from common.Address, m *timeoutMsg) (common.Address, error) {
	switch {
	case m.LastQC != nil && m.LastTC == nil:
		if m.LastQC.View+1 != m.View {
			return common.Address{}, errors.New("the certificate is not of the view before")
		}
	case m.LastTC != nil && m.LastQC == nil:
		if m.LastTC.View+1 != m.View {
			return common.Address{}, errors.New("the certificate is not of the view before")
		}
	default:
		return common.Address{}, errors.New("one certificate of the view before")
	}
	if (m.Tip == nil) == (m.QC == nil) {
		return common.Address{}, errors.New("a tip or a QC, one of them")
	}
	if m.Tip != nil && m.Tip.View > m.View {
		return common.Address{}, errors.New("a tip of a later view")
	}
	if m.QC != nil && m.QC.View >= m.View {
		return common.Address{}, errors.New("a QC of a later view")
	}
	if !c.mayBeAuthor(m.Signer, from) {
		return common.Address{}, errors.New("the timeout is not signed by the sender")
	}
	var signer common.Address
	if m.Tip != nil {
		qcView, ok := safeTipQCView(m.Tip)
		if !ok {
			return common.Address{}, types.ErrInvalidMonadTip
		}
		var err error
		signer, err = c.timeoutSigner(c.head(), m.View, m.Tip.View, qcView, m.Sig, m.Signer)
		if err != nil || !c.isAuthor(signer, from) {
			return common.Address{}, errors.New("the timeout is not signed by the sender")
		}
		if vote, err := c.voteSigner(c.head(), m.View, m.Tip.Header.Hash(), m.TipVote, m.Signer); err != nil || vote != signer {
			return common.Address{}, errors.New("the tip vote is not the sender's")
		}
		if err := c.verifyTip(m.Tip); err != nil {
			return common.Address{}, err
		}
	} else {
		var err error
		signer, err = c.timeoutSigner(c.head(), m.View, 0, m.QC.View, m.Sig, m.Signer)
		if err != nil || !c.isAuthor(signer, from) {
			return common.Address{}, errors.New("the timeout is not signed by the sender")
		}
		if err := c.verifyQC(m.QC); err != nil {
			return common.Address{}, err
		}
	}
	if m.LastQC != nil {
		if err := c.verifyQC(m.LastQC); err != nil {
			return common.Address{}, err
		}
	} else if err := c.verifyTC(m.LastTC); err != nil {
		return common.Address{}, err
	}
	return signer, nil
}

// safeTipQCView is the view of the QC of the header of a tip which came from a peer: false when the header holds none.
func safeTipQCView(t *types.MonadTip) (uint64, bool) {
	if t == nil || t.Header == nil {
		return 0, false
	}
	e, err := types.ExtractMonadExtra(t.Header)
	if err != nil || e.QC == nil {
		return 0, false
	}
	return e.QC.View, true
}

func (c *Core) onTimeoutMsgLocked(from common.Address, m *timeoutMsg) error {
	if m.View < c.view {
		return nil
	}
	if old := c.timeouts[m.View][from]; old != nil && !c.cfg.Relay {
		return nil
	}
	signer, err := c.validTimeoutLocked(from, m)
	if err != nil {
		c.logger.Debug("A timeout which is not valid", "err", err)
		return err
	}
	c.passOnLocked(signer, msgTimeout, m.View)
	if m.Tip != nil {
		// the TipVote is a vote in the view of the timeout, which validTimeoutLocked checked: it is compared with the vote the validator gave
		c.noteVoteLocked(signer, m.View, m.Tip.Header.Hash(), m.TipVote)
	}
	if old := c.timeouts[m.View][signer]; old != nil {
		return nil // with a relay the signer is known only now
	}
	// The certificates prove themselves, however far ahead they are: a validator which was away follows them. Only what is
	// kept for a certificate of our own is bounded: else one which is more than maxAhead behind would drop the very messages
	// which bring it forward, and the chain would stop when its vote is needed.
	//
	// the certificate of the view before takes this validator to the view of the timeout
	if m.LastTC != nil {
		if c.timedOut < m.LastTC.View && c.timeouts[m.LastTC.View][c.addr] == nil {
			c.broadcastLocked(msgTC, m.LastTC)
		}
		c.incrementLocked(m.LastTC.View, m.LastTC)
		if m.LastTC.HighQC != nil {
			c.processQCLocked(m.LastTC.HighQC, from)
		}
		c.createProposalOnTCLocked(m.LastTC)
	}
	if m.LastQC != nil && m.LastQC.View > 0 {
		c.processQCLocked(m.LastQC, from)
		c.proposeOnQCLocked(m.LastQC)
		c.qcDutiesLocked(m.LastQC, true)
	}
	if m.QC != nil && m.QC.View > 0 {
		c.processQCLocked(m.QC, from)
	}
	if m.View < c.view || m.View > c.view+maxAhead {
		return nil
	}
	// 2f+1 tip votes for one block are a QC of this view (fastrecovery.go), and it comes before the TC of the timeouts: the TC is not made
	// when the QC moved the view
	if c.tipVoteLocked(signer, from, m) {
		return nil
	}
	if c.timeouts[m.View] == nil {
		c.timeouts[m.View] = map[common.Address]*timeoutMsg{}
	}
	c.timeouts[m.View][signer] = m
	// f+1 validators which timed out in a view of this one or above make this one time out
	if c.timedOut < c.view {
		seen := map[common.Address]bool{}
		for v, s := range c.timeouts {
			if v >= c.view {
				for a := range s {
					seen[a] = true
				}
			}
		}
		if len(seen) >= c.f()+1 {
			c.timeoutLocked()
		}
	}
	if set := c.timeouts[m.View]; len(set) >= c.minQuorum() && m.View >= c.view {
		c.formTCLocked(m.View, set, from)
	}
	return nil
}

// tcAttempt is one way to make a TC of the timeouts: the TC of a high tip, or the one of a high QC of a view. Which of the two the paper's TC is
// depends on the timeouts which are in it, and the window which judges them depends on the high tip or the high QC: with validators which
// change, the highest of all the timeouts may be judged by a window which some of the signers are not in, and then the TC is made of the
// others (the highest of those).
type tcAttempt struct {
	tip    *types.MonadTip // the high tip, nil for a high QC
	qcView uint64          // the view of the high QC, or of the QC of the high tip
}

// tcAttemptsLocked are the attempts, the natural one (the highest of all the timeouts) first, then the others from the highest down.
func tcAttempts(set map[common.Address]*timeoutMsg, addrs []common.Address) []tcAttempt {
	var maxTip, maxQC, bestTipQC uint64
	var bestTip *types.MonadTip
	for _, a := range addrs {
		m := set[a]
		var qv uint64
		if m.Tip != nil {
			qv = tipQCView(m.Tip)
			if m.Tip.View > maxTip || (m.Tip.View == maxTip && qv > bestTipQC) {
				maxTip, bestTip, bestTipQC = m.Tip.View, m.Tip, qv
			}
		} else {
			qv = m.QC.View
		}
		if qv > maxQC {
			maxQC = qv
		}
	}
	var out []tcAttempt
	if maxTip > maxQC {
		out = append(out, tcAttempt{tip: bestTip, qcView: bestTipQC})
	} else {
		out = append(out, tcAttempt{qcView: maxQC})
	}
	// the others: every tip, then every QC view, from the highest
	var rest []tcAttempt
	seenTip := map[common.Hash]bool{}
	seenQC := map[uint64]bool{}
	for _, a := range addrs {
		m := set[a]
		if m.Tip != nil {
			if h := m.Tip.Header.Hash(); !seenTip[h] {
				seenTip[h] = true
				rest = append(rest, tcAttempt{tip: m.Tip, qcView: tipQCView(m.Tip)})
			}
			if qv := tipQCView(m.Tip); !seenQC[qv] {
				seenQC[qv] = true
				rest = append(rest, tcAttempt{qcView: qv})
			}
		} else if !seenQC[m.QC.View] {
			seenQC[m.QC.View] = true
			rest = append(rest, tcAttempt{qcView: m.QC.View})
		}
	}
	sort.SliceStable(rest, func(i, j int) bool {
		vi, vj := attemptKey(rest[i]), attemptKey(rest[j])
		return vi > vj
	})
	for _, r := range rest {
		if r.tip != nil && len(out) > 0 && out[0].tip != nil && r.tip.Header.Hash() == out[0].tip.Header.Hash() {
			continue
		}
		if r.tip == nil && out[0].tip == nil && r.qcView == out[0].qcView {
			continue
		}
		out = append(out, r)
		if len(out) >= maxTCAttempts {
			break
		}
	}
	return out
}

// maxTCAttempts bounds the work of one set of timeouts.
const maxTCAttempts = 8

// attemptKey orders the attempts: a tip by its view, a QC by its view (a tip above a QC of the same view).
func attemptKey(a tcAttempt) uint64 {
	if a.tip != nil {
		return a.tip.View*2 + 1
	}
	return a.qcView * 2
}

// formTCLocked is HandleTimeout of Algorithm 3: the TC of a quorum of timeouts, with the high tip or the high QC.
func (c *Core) formTCLocked(view uint64, set map[common.Address]*timeoutMsg, hint common.Address) {
	addrs := make([]common.Address, 0, len(set))
	for a := range set {
		addrs = append(addrs, a)
	}
	sort.Slice(addrs, func(i, j int) bool { return string(addrs[i][:]) < string(addrs[j][:]) })
	for _, at := range tcAttempts(set, addrs) {
		tc, ok := c.tcOfLocked(view, set, addrs, at)
		if !ok {
			continue
		}
		c.remember(rlpHash(tc))
		if tc.HighQC != nil && tc.HighQC.View > 0 {
			c.remember(rlpHash(tc.HighQC))
		}
		c.acceptTCLocked(tc, hint)
		return
	}
}

// tcOfLocked is the TC of an attempt: the timeouts of the validators of the window of its anchor which the high tip or the high QC does not
// contradict (none above it), when they hold a quorum of every list of the window.
func (c *Core) tcOfLocked(view uint64, set map[common.Address]*timeoutMsg, addrs []common.Address, at tcAttempt) (*types.MonadTC, bool) {
	var anchor common.Hash
	var highQC *types.MonadQC
	if at.tip != nil {
		anchor = at.tip.Header.ParentHash
	} else {
		// the QC of the view: the one of a timeout (of a tip, or of its own)
		for _, a := range addrs {
			if m := set[a]; m.QC != nil && m.QC.View == at.qcView {
				highQC = m.QC
			} else if m.Tip != nil && highQC == nil && tipQCView(m.Tip) == at.qcView {
				highQC = tipQC(m.Tip)
			}
		}
		if highQC == nil {
			return nil, false
		}
		anchor = highQC.BlockHash
	}
	w, ok := c.wins.After(anchor, at.qcView)
	if !ok {
		return nil, false
	}
	tc := &types.MonadTC{View: view}
	var timeouts []monadcert.Timeout
	signed := map[common.Address]bool{}
	var maxTip, maxQC uint64
	for _, a := range addrs {
		m := set[a]
		if !w.Has(a) {
			continue
		}
		e := types.MonadTimeout{Sig: m.Sig}
		if m.Tip != nil {
			e.TipView, e.QCView = m.Tip.View, tipQCView(m.Tip)
		} else {
			e.QCView = m.QC.View
		}
		// what the high element contradicts: a high QC has no tip and no QC above it, a high tip has no tip above it, no QC at or above it, and no
		// tip of its view with a higher QC
		if at.tip != nil {
			if e.TipView > at.tip.View || e.QCView >= at.tip.View || (e.TipView == at.tip.View && e.QCView > at.qcView) {
				continue
			}
		} else if e.TipView > at.qcView || e.QCView > at.qcView {
			continue
		}
		if e.TipView > maxTip {
			maxTip = e.TipView
		}
		if e.QCView > maxQC {
			maxQC = e.QCView
		}
		signed[a] = true
		tc.Entries = append(tc.Entries, e)
		timeouts = append(timeouts, monadcert.Timeout{Signer: a, TipView: e.TipView, QCView: e.QCView, Sig: m.Sig})
	}
	if at.tip != nil && maxTip != at.tip.View || at.tip == nil && maxQC != at.qcView {
		return nil, false // the timeout which names the high element is not one of the window
	}
	if !w.Holds(signed) {
		return nil, false
	}
	if c.bls() {
		built, err := w.Certs.BuildTC(view, timeouts)
		if err != nil {
			c.logger.Error("A TC could not be built", "view", view, "err", err)
			return nil, false
		}
		tc.Entries, tc.Groups = nil, built.Groups
	}
	if at.tip != nil {
		tc.HighTip = at.tip
	} else {
		tc.HighQC = highQC
	}
	return tc, true
}

func (c *Core) onTCLocked(from common.Address, tc *types.MonadTC) error {
	if tc.View < c.view {
		return nil
	}
	if err := c.verifyTC(tc); err != nil {
		return fmt.Errorf("monadbft: a TC which does not hold: %w", err)
	}
	c.passOnLocked(common.Address{}, msgTC, tc.View) // a certificate proves itself: it has no signer
	if c.timedOut < tc.View && c.timeouts[tc.View][c.addr] == nil {
		c.broadcastLocked(msgTC, tc)
	}
	c.acceptTCLocked(tc, from)
	return nil
}

// acceptTCLocked enters the view after the TC, and makes the proposal if this validator leads it.
func (c *Core) acceptTCLocked(tc *types.MonadTC, hint common.Address) {
	if tc.HighQC != nil && tc.HighQC.View > 0 {
		c.processQCLocked(tc.HighQC, hint)
	}
	c.incrementLocked(tc.View, tc)
	c.createProposalOnTCLocked(tc)
}
