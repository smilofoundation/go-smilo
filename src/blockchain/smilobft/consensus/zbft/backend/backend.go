package backend

import (
	"crypto/ecdsa"
	"errors"
	"go-smilo/src/blockchain/smilobft/consensus/reproposal"
	"go-smilo/src/blockchain/smilobft/params"
	"math"
	"reflect"
	"sync"
	"sync/atomic"
	"time"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/helpers"
	tendermintConfig "go-smilo/src/blockchain/smilobft/consensus/zbft/config"

	ring "github.com/zfjagann/golang-ring"

	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/constants"
	tendermintCore "go-smilo/src/blockchain/smilobft/consensus/zbft/core"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/interfaces"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/events"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/router"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/ethdb"

	"go-smilo/src/blockchain/smilobft/cmn/fixsizecache"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
)

const (
	// fetcherID is the ID indicates the block is from BFT engine
	fetcherID = "tendermint"
	// ring buffer to be able to handle at maximum 10 rounds, 100 committee and 3 messages types
	ringCapacity = 10 * 100 * 3
	// maximum number of future height messages
	maxFutureMsgs = 10 * 100 * 3
	// number of buckets to allocate in the fixed cache
	numBuckets = 5987
	// max number of entries in each packet
	numEntries = 10
)

var (
	// ErrStoppedEngine is returned if the engine is stopped
	ErrStoppedEngine = errors.New("stopped engine")
)

// New creates an Ethereum Backend for BFT core engine.
func New(
	database ethdb.Database,
	config *tendermintConfig.Config,
	nodeKey *ecdsa.PrivateKey,
	consensusKey blst.SecretKey,
	vmConfig *vm.Config,
	services *interfaces.Services,
	evMux *cmn.TypeMux,
	ms *tendermintCore.MsgStore,
	afdDispatchCh chan<- events.MessageEventer,
	logger log.Logger,
) *Backend {
	if config == nil {
		config = tendermintConfig.DefaultConfig()
	}
	if evMux == nil {
		evMux = new(cmn.TypeMux)
	}
	if ms == nil {
		ms = tendermintCore.NewMsgStore()
	}
	if logger == nil {
		logger = log.New("addr", crypto.PubkeyToAddress(nodeKey.PublicKey).String())
	}

	knownMessages := fixsizecache.New(numBuckets, numEntries, fixsizecache.HashKey)

	backend := &Backend{
		config:              config,
		database:            database,
		eventMux:            evMux,
		nodeKey:             nodeKey,
		consensusKey:        consensusKey,
		address:             crypto.PubkeyToAddress(nodeKey.PublicKey),
		logger:              logger,
		knownMessages:       knownMessages,
		relayKnown:          fixsizecache.New(numBuckets, numEntries, fixsizecache.HashKey),
		relayBudget:         newRelayBudget(),
		relayStore:          newRelayStore(),
		relayStop:           make(chan struct{}),
		reveals:             newRevealPool(),
		vmConfig:            vmConfig,
		MsgStore:            ms, //TODO: we use this only in tests, to easily reach the msg store when having a reference to the backend. It would be better to just have the `accountability` module as a part of the backend object.
		askSyncRateLimiter:  helpers.NewTimeWindowLimiter(constants.AskSyncInterval, 2),
		aggregatorMessageCh: make(chan events.UnverifiedMessageEvent, 5000),
		jailingCh:           make(chan common.Address, 1000),
		commitCh:            make(chan *types.Block, 1),
		afdDispatchCh:       afdDispatchCh, // to FD
		jailed: jailed{
			validators: make(map[common.Address]uint64),
		},
		future: future{
			messages:  make(map[uint64][]*events.UnverifiedMessageEvent),
			minHeight: math.MaxUint64,
		},
	}

	backend.pendingMessages.SetCapacity(ringCapacity)

	backend.router = router.Setup(nodeKey, backend.address, backend.logger)

	backend.gossiper = NewGossiper(
		backend.knownMessages,
		backend.address,
		backend.logger,
		backend.stopped,
		backend.router,
	)
	// apply custom services if needed (used for tests)
	if services != nil {
		backend.gossiper = services.Gossiper(backend)
		backend.router.SetPinger(services.Pinger(backend.router))
		backend.router.SetSelector(services.Selector(backend.router))
	}

	consensusCore := tendermintCore.New(backend, services, backend.address, logger)
	consensusCore.SetBlockPeriod(config.BlockPeriod)
	backend.core = consensusCore
	backend.coreEventDispatcher = consensusCore

	backend.aggregator = newAggregator(backend, consensusCore, logger, afdDispatchCh)

	return backend
}

// ----------------------------------------------------------------------------

type Backend struct {
	config       *tendermintConfig.Config
	eventMux     *cmn.TypeMux
	nodeKey      *ecdsa.PrivateKey
	consensusKey blst.SecretKey
	address      common.Address
	logger       log.Logger
	blockchain   *core.BlockChain
	database     ethdb.Database
	currentBlock func() *types.Block
	hasBadBlock  func(hash common.Hash) bool

	// the channels for tendermint engine notifications
	proposalVerifiedCh  chan<- *types.Block
	commitCh            chan *types.Block
	aggregatorMessageCh chan events.UnverifiedMessageEvent // to send events to the aggregator
	afdDispatchCh       chan<- events.MessageEventer       // to send events to the fault detector
	jailingCh           chan common.Address

	zbft                *params.ZBFTConfig // the config of the genesis (SetStaticMembers)
	proposedBlockHash   common.Hash
	sealMu              sync.Mutex
	coreStarting        atomicBool
	coreRunning         atomicBool
	core                interfaces.Core
	coreEventDispatcher interfaces.EventDispatcher
	stopped             chan struct{}
	wg                  sync.WaitGroup

	// used to save consensus messages while core is stopped
	pendingMessages ring.Ring

	// interface to find peers
	Broadcaster consensus.Broadcaster
	// interface to enqueue blocks to fetcher
	Enqueuer consensus.Enqueuer
	// interface to gossip consensus messages
	gossiper interfaces.Gossiper

	knownMessages  *fixsizecache.Cache // the cache of self messages
	relayKnown     *fixsizecache.Cache // the messages this node has relayed (engine transport), apart from the ones of its core
	relayBudget    *relayBudget        // what each peer may send to be relayed
	relayStore     *relayStore         // the messages offered again to the peers which lack them (engine transport)
	relayStop      chan struct{}       // ends the offer loop
	reveals        *revealPool         // the reveals of the beacon which were checked
	revealSending  sync.Map            // the sends of reveals in flight (revealSend): one at a time to a peer for a reveal
	revealSentAt   sync.Map            // when a reveal was sent to a peer (revealSend -> time.Time): it is sent again after revealResend, until it is on the chain
	payout         common.Address      // the staker which gets the fees of the blocks of this node (a chain with terms)
	keyMu          sync.RWMutex        // the keys of the node (address, seal key, BLS key) change with the term
	termKeys       map[uint64]termSecret
	relayOnce      sync.Once
	evidenceMu     sync.Mutex
	evidenceSender func(data []byte) error        // sends the evidence of an equivocation as a transaction (SetEvidenceSender)
	guiltyHook     func(seal common.Address) bool // for a test: another answer to "is the key guilty on the chain"
	evidenceSent   map[[32]byte]struct{}          // the evidence which was sent (by the hash of its data)
	relayCloseOnce sync.Once
	vmConfig       *vm.Config

	// measure is true on a chain which measures the participation of its keys (rewards or a penalty for silent keys): the precommits are
	// kept in MsgStore so that a proposer can put the activity proof in its header (see precommit_store.go)
	measure atomic.Bool
	// rules is true on a chain which enforces the rules of the paper (slash-rule-bps): the messages of the heights of the range are kept in
	// MsgStore, a rule engine looks for the faults and the node answers the accusations of its keys (rules.go)
	rules atomic.Bool
	// stopLogged is the last height at which the stop of a refused rotation was logged (once for a height: the miner tries again at every head)
	stopLogged  atomic.Uint64
	ruleMu      sync.Mutex
	ruleSent    map[[32]byte]struct{} // the proofs which were sent (by what they accuse)
	answerSent  map[[32]byte]uint64   // the proofs of innocence which were sent, and the block (by accusation)
	ruleScanned uint64                // the last height the rule engine looked at
	sentInPass  int                   // the proofs sent in the pass of the rules loop (only that goroutine uses it)
	sendFailed  bool                  // a proof of the height looked at could not be sent (the account of the node is locked or short of coin): the height is looked at again
	failHeight  uint64                // the height whose proofs failed to be sent, and how many passes in a row
	failCount   int
	// MsgStore contains recent consensus messages for accountability and peer state recovery.
	MsgStore           *tendermintCore.MsgStore
	askSyncRateLimiter *helpers.TimeWindowLimiter
	cleanupTicker      *time.Ticker

	router interfaces.Router

	aggregator *aggregator

	jailed jailed // metadata for p2p jailed validators
	future future // buffer for future height events and related metadata
}

type future struct {
	messages            map[uint64][]*events.UnverifiedMessageEvent // UnverifiedMessageEvent is used slightly inappropriately here, as the messages height messages still need to pass the checks in `handleDecodedMsg` before being posted to the aggregator.
	minHeight           uint64                                      // lowest future height buffered in the message store
	maxHeight           uint64                                      // highest future height buffered in the message store
	size                uint64                                      // number of messages in the message store
	lastProcessedHeight uint64                                      // last future height processed by Core. It is needed to avoid race condition which could delay a message.
	heightThreshold     uint64                                      // messages up to this many heights ahead of the core are always buffered (see params.BootingTime)
	sync.RWMutex
	// the epoch info used to tell whether a message is too far in the future, guarded by the lock above
	nextEpochBlock uint64
	epochPeriod    uint64
}

type jailed struct {
	validators map[common.Address]uint64 // maps validator address to the epoch in which he was jailed in
	sync.RWMutex
}

func (sb *Backend) BlockChain() *core.BlockChain {
	return sb.blockchain
}

func (sb *Backend) EpochByHeight(height uint64) (*types.EpochInfo, error) {
	return sb.BlockChain().EpochByHeight(height)
}

func (sb *Backend) CommitteeByHeight(height uint64) (*types.Committee, error) {
	return sb.BlockChain().CommitteeByHeight(height)
}

func (sb *Backend) MinNonExpiredHeight(coreHeight uint64) (uint64, error) {
	heightRange, err := sb.blockchain.AccountabilityParamsByHeight(coreHeight)
	if err != nil {
		return 0, err
	}
	return helpers.MinNonExpiredHeight(coreHeight, heightRange.Range.Uint64()), nil
}

func (sb *Backend) MessageCh() <-chan events.UnverifiedMessageEvent {
	return sb.aggregatorMessageCh
}

// Address implements tendermint.Backend.Address
func (sb *Backend) Address() common.Address {
	sb.keyMu.RLock()
	defer sb.keyMu.RUnlock()
	return sb.address
}

// Broadcast implements tendermint.Backend.Broadcast
func (sb *Backend) Broadcast(committee *types.Committee, message message.Msg) {
	sb.relayStore.remember(message)
	sb.recordPrecommit(message)
	// send to self (directly to Core and FD, no need to verify local messages)
	go sb.gossiper.Gossip(committee, message, sb.Address())
	// a goroutine is required here to avoid creating a deadlock, broadcast can be called from the messageEventHandler itself
	go sb.DispatchToCore(events.NewMessageEvent(message, nil, sb.Address(), time.Now(), true)) // core
	sb.DispatchToFD(events.NewMessageEvent(message, nil, sb.Address(), time.Now(), true))      // FD
}

func (sb *Backend) AskSync(committee *types.Committee, syncMsg *message.AskSyncMsg) error {
	clusteringThreshold := router.DefaultScaleThresholdForClustering
	if threshold, err := sb.blockchain.ClusteringThresholdByHeight(syncMsg.Height); err == nil {
		clusteringThreshold = threshold.Int64()
	} else {
		sb.logger.Error("Failed to get clustering threshold, using default", "err", err, "height", syncMsg.Height)
	}
	return sb.gossiper.AskSync(committee, syncMsg, clusteringThreshold)
}

// Gossip implements tendermint.Backend.Gossip
func (sb *Backend) Gossip(committee *types.Committee, msg message.Msg, sender common.Address) {
	sb.relayStore.remember(msg)
	sb.gossiper.Gossip(committee, msg, sender)
}

func (sb *Backend) SlowGossip(committee *types.Committee, msg message.Msg, sender common.Address) {
	clusteringThreshold := router.DefaultScaleThresholdForClustering
	if threshold, err := sb.blockchain.ClusteringThresholdByHeight(msg.H()); err == nil {
		clusteringThreshold = threshold.Int64()
	} else {
		sb.logger.Error("Failed to get clustering threshold, using default", "err", err, "height", msg.H())
	}
	sb.relayStore.remember(msg)
	sb.gossiper.SlowGossip(committee, msg, sender, clusteringThreshold)
}

// UpdateStopChannel implements tendermint.Backend.Gossip
func (sb *Backend) UpdateStopChannel(stopCh chan struct{}) {
	sb.gossiper.UpdateStopChannel(stopCh)
}

// KnownMsgHash dumps the known messages in case of gossiping.
func (sb *Backend) KnownMsgHash() []common.Hash {
	return sb.knownMessages.Keys()
}

func (sb *Backend) Logger() log.Logger {
	return sb.logger
}

func (sb *Backend) Gossiper() interfaces.Gossiper {
	return sb.gossiper
}

func (sb *Backend) Router() interfaces.Router {
	return sb.router
}

// Commit implements tendermint.Backend.Commit
func (sb *Backend) Commit(proposal *types.Block, round int64, quorumCertificate *types.AggregateSignature) error {
	h := proposal.Header()

	// update block header with quorum certificate and commit round
	h.QuorumCertificate = quorumCertificate
	h.Round = uint64(round)
	proposal = proposal.WithSeal(h)
	sb.logger.Info("Quorum of Precommits received", "proposal", proposal.Hash(), "round", round, "height", proposal.Number().Uint64())

	// - if the proposed and committed blocks are the same, send the committed block to Seal(), which is waiting for
	//   it (the miner takes it from there).
	// - otherwise, we try to insert the block.
	// -- if success, the ChainHeadEvent event will be broadcasted, try to build
	//    the next block and the previous Seal() will be stopped.
	// -- otherwise, a error will be returned and a round change event will be fired.
	if sb.proposedBlockHash == proposal.Hash() && sb.commitCh != nil {
		select {
		case sb.commitCh <- proposal:
		case <-sb.stopped:
		}
		return nil
	}

	if sb.Enqueuer != nil {
		sb.Enqueuer.Enqueue(fetcherID, proposal)
	}
	return nil
}

func (sb *Backend) Post(ev interface{}) {
	switch msg := ev.(type) {
	case events.CommitEvent:
		sb.coreEventDispatcher.Post(msg)
	case events.NewCandidateBlockEvent:
		sb.coreEventDispatcher.Post(msg)
	case events.UnverifiedMessageEvent:
		sb.aggregatorMessageCh <- msg
	default:
		sb.eventMux.Post(msg)
	}
}

func (sb *Backend) DispatchToCore(ev interface{}) {
	switch ev := ev.(type) {
	case events.MessageEvent:
		sb.coreEventDispatcher.Post(ev)
	case events.OldMessageEvent:
		// ignore old height messages for Core
	default:
		panic("unknown event " + reflect.TypeOf(ev).String())
	}
	return
}

func (sb *Backend) DispatchToFD(ev interface{}) {
	switch ev := ev.(type) {
	case events.MessageEventer:
		sb.recordForRules(ev.Message())
		sb.afdDispatchCh <- ev
	}
	return
}

func (sb *Backend) Subscribe(types ...interface{}) *cmn.TypeMuxSubscription {
	return sb.eventMux.Subscribe(types...)
}

var (
	// errProposalNotOnHead is returned for a proposal which does not extend the head of the chain.
	errProposalNotOnHead = errors.New("the proposed block does not extend the head of the chain")
	errInvalidProposal   = errors.New("invalid proposal")
)

// VerifyProposal implements tendermint.Backend.VerifyProposal and verify if the proposal is valid
func (sb *Backend) VerifyProposal(proposalBlock *types.Block) (time.Duration, error) {
	if proposalBlock == nil {
		sb.logger.Error("Invalid proposal, nil block")
		return 0, errInvalidProposal
	}

	if sb.HasBadProposal(proposalBlock.Hash()) {
		return 0, core.ErrBannedHash
	}

	// verify if the proposal block is already included in the node's local chain.
	// This scenario can happen when we are processing a proposal, but in the meantime other peers already reached quorum on it,
	// therefore we already received the finalized block through p2p block propagation. The core takes it as a
	// decided height, while interface{} other error of a proposal with a quorum of precommits is a fatal safety error.
	// NOTE: this function execution is not atomic, the block could be not included at the time of this check
	// and become included right after we passed it: the check of the head below looks again.
	if sb.blockchain.HasHeader(proposalBlock.Hash(), proposalBlock.NumberU64()) {
		return 0, constants.ErrAlreadyHaveBlock
	}

	// The proposal has to be the next block of the chain, otherwise a quorum could
	// form on a second block for a height which is decided already.
	if head := sb.currentBlock(); proposalBlock.NumberU64() != head.NumberU64()+1 || proposalBlock.ParentHash() != head.Hash() {
		if sb.blockchain.HasHeader(proposalBlock.Hash(), proposalBlock.NumberU64()) {
			return 0, constants.ErrAlreadyHaveBlock
		}
		return 0, errProposalNotOnHead
	}

	// verify the header of proposed proposal
	err := sb.VerifyHeader(sb.blockchain, proposalBlock.Header(), false)
	// ignore errEmptyQuorumCertificate error because we don't have the quorum certificate yet
	if err == nil || errors.Is(err, errEmptyQuorumCertificate) {
		var (
			header         = proposalBlock.Header()
			proposalNumber = header.Number.Uint64()
			parent         = sb.blockchain.GetBlock(proposalBlock.ParentHash(), proposalBlock.NumberU64()-1)
		)

		// We need to process all the transaction to get the latest state to get the latest committee
		state, privateState, stateErr := sb.blockchain.StateAtHeader(parent.Header())
		if stateErr != nil {
			return 0, stateErr
		}

		// Validate the body of the proposal
		if err = sb.blockchain.Validator().ValidateBody(proposalBlock); err != nil {
			return 0, err
		}

		receipts, privateReceipts, logs, usedGas, epochInfo, contractsConfig, err := sb.blockchain.Processor().Process(proposalBlock, state, privateState, *sb.vmConfig)
		if err != nil {
			sb.logger.Error("state processing failed", "error", err, "height", proposalNumber)
			return 0, err
		}
		//Validate the state of the proposal
		if err = sb.blockchain.Validator().ValidateState(proposalBlock, parent, state, receipts, usedGas); err != nil {
			sb.logger.Error("proposal proposed, bad root state", "error", err)
			return 0, err
		}
		// As the epoch infos(committee, lastEpochBlock, nextEpochBlock) are saving in the contract state, thus the
		// consistency of them are checked by the state validation, moreover that since the epoch info in block header
		// is a factor to compute the block hash, thus they are immutable in the hash chain once there are quorum
		// certificates to finalize the block. Thus, the epoch boundary checking is not required anymore, however
		// the epoch info in the proposal's header should be equal to the epoch info dumped from the contract state.
		if !proposalBlock.Header().Epoch.Equal(epochInfo) {
			sb.logger.Error("inconsistent epoch info",
				"currentVerifier", sb.address.String(),
				"proposalNumber", proposalNumber,
				"headerEpoch", header.Epoch,
				"computedEpoch", epochInfo,
			)
			return 0, consensus.ErrInconsistentEpochInfo
		}

		// cache verified proposal state
		sb.blockchain.CacheProposalState(proposalBlock.Hash(), receipts, privateReceipts, logs, usedGas, state, privateState, contractsConfig)

		return 0, nil
	} else if errors.Is(err, consensus.ErrFutureBlock) {
		return reproposal.FutureDelay(proposalBlock.Time(), now()), consensus.ErrFutureBlock
	}

	// Here we are considering this proposal invalid because we pruned the parent's state
	// however this is our local node fault, not the remote proposer fault.
	if errors.Is(err, consensus.ErrPrunedAncestor) {
		sb.logger.Error("Rejecting a proposal because local node has pruned parent's state")
		sb.logger.Error("Please check your pruning settings")
	}
	return 0, err
}

// Sign implements tendermint.Backend.Sign
func (sb *Backend) Sign(data common.Hash) blst.Signature {
	sb.keyMu.RLock()
	key := sb.consensusKey
	sb.keyMu.RUnlock()
	return key.Sign(data[:])
}

func (sb *Backend) HeadBlock() *types.Block {
	return sb.currentBlock()
}

func (sb *Backend) HasBadProposal(hash common.Hash) bool {
	if sb.hasBadBlock == nil {
		return false
	}
	return sb.hasBadBlock(hash)
}

// GetContractABI is the ABI of the Autonity contract: a ZBFT chain has none.
func (sb *Backend) GetContractABI() *abi.ABI {
	return nil
}

// Evidence is the evidence of equivocations the node has seen at the current height (the data of the transactions to the staking account).
func (sb *Backend) Evidence() []hexutil.Bytes {
	if c, ok := sb.core.(interface{ Evidence() []hexutil.Bytes }); ok {
		return c.Evidence()
	}
	return nil
}

func (sb *Backend) CoreState() interfaces.CoreState {
	return sb.core.CoreState()
}

// called by tendermint core to dump core state
func (sb *Backend) FutureMsgs() []message.Msg {
	sb.future.RLock()
	defer sb.future.RUnlock()

	var msgs []message.Msg
	for _, evs := range sb.future.messages {
		for _, ev := range evs {
			msgs = append(msgs, ev.Message)
		}
	}

	return msgs
}

// atomicBool is the atomic.Bool of Go 1.19 (go-smilo's language level is 1.15).
type atomicBool struct{ v uint32 }

func (b *atomicBool) Load() bool { return atomic.LoadUint32(&b.v) == 1 }

func (b *atomicBool) Store(val bool) {
	if val {
		atomic.StoreUint32(&b.v, 1)
	} else {
		atomic.StoreUint32(&b.v, 0)
	}
}

// CompareAndSwap sets the value to new if it is old, and tells whether it did.
func (b *atomicBool) CompareAndSwap(old, new bool) bool {
	var o, n uint32
	if old {
		o = 1
	}
	if new {
		n = 1
	}
	return atomic.CompareAndSwapUint32(&b.v, o, n)
}

type termSecret struct {
	seal *ecdsa.PrivateKey
	bls  blst.SecretKey
}
