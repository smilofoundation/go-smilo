package backend

import (
	"bytes"
	"crypto/ecdsa"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	ring "github.com/zfjagann/golang-ring"

	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/cmn/fixsizecache"
	"go-smilo/src/blockchain/smilobft/consensus"
	tendermintConfig "go-smilo/src/blockchain/smilobft/consensus/tendermint/config"
	tendermintCore "go-smilo/src/blockchain/smilobft/consensus/tendermint/core"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/constants"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/interfaces"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/events"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/trie"
)

const (
	// fetcherID is the ID indicates the block is from BFT engine
	fetcherID = "tendermint"
	// ring buffer to be able to handle at maximum 10 rounds, 100 committee and 3 messages types
	ringCapacity = 10 * 100 * 3
	// maximum number of future height messages
	maxFutureMsgs = 10 * 100 * 3
	// while asking sync for consensus messages, if we do not find any peers we try again after 10 ms
	retryPeriod = 10
	// number of buckets to allocate in the fixed cache
	numBuckets = 4999
	// max number of entries in each bucket
	numEntries = 10
)

var (
	// ErrStoppedEngine is returned if the engine is stopped
	ErrStoppedEngine = errors.New("stopped engine")
)

// New creates an Ethereum Backend for BFT core engine.
func New(config *tendermintConfig.Config,
	nodeKey *ecdsa.PrivateKey,
	consensusKey blst.SecretKey,
	db ethdb.Database,
	chainConfig *params.ChainConfig,
	vmConfig *vm.Config,
	services *interfaces.Services,
	evMux *cmn.TypeMux,
	ms *tendermintCore.MsgStore,
	logger log.Logger, noGossip bool) *Backend {
	if evMux == nil {
		evMux = new(cmn.TypeMux)
	}
	if ms == nil {
		ms = tendermintCore.NewMsgStore()
	}
	if logger == nil {
		logger = log.New("addr", crypto.PubkeyToAddress(nodeKey.PublicKey).String())
	}
	if chainConfig.Tendermint.BlockPeriod != 0 {
		config.BlockPeriod = chainConfig.Tendermint.BlockPeriod
	}
	if config.MinBlocksEmptyMining == nil {
		config.MinBlocksEmptyMining = tendermintConfig.DefaultConfig().MinBlocksEmptyMining
	}

	knownMessages := fixsizecache.New(numBuckets, numEntries, fixsizecache.HashKey)

	backend := &Backend{
		config:          config,
		eventMux:        evMux,
		nodeKey:         nodeKey,
		consensusKey:    consensusKey,
		address:         crypto.PubkeyToAddress(nodeKey.PublicKey),
		logger:          logger,
		db:              db,
		commitCh:        make(chan *types.Block, 1),
		knownMessages:   knownMessages,
		vmConfig:        vmConfig,
		MsgStore:        ms, //TODO: we use this only in tests, to easily reach the msg store when having a reference to the backend. It would be better to just have the `accountability` module as a part of the backend object.
		messageCh:       make(chan events.UnverifiedMessageEvent, 5000),
		jailed:          make(map[common.Address]uint64),
		future:          make(map[uint64][]*events.UnverifiedMessageEvent),
		futureMinHeight: math.MaxUint64,
	}

	backend.pendingMessages.SetCapacity(ringCapacity)

	backend.gossiper = NewGossiper(backend.knownMessages, backend.address, backend.logger, backend.stopped)
	if services != nil {
		backend.gossiper = services.Gossiper(backend)
	}

	core := tendermintCore.New(backend, services, backend.address, logger, noGossip)
	core.SetBlockPeriod(config.BlockPeriod)
	backend.core = core
	backend.evDispatcher = core

	backend.aggregator = newAggregator(backend, core, logger, backend.knownMessages)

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
	db           ethdb.Database
	blockchain   *core.BlockChain
	currentBlock func() *types.Block
	hasBadBlock  func(hash common.Hash) bool

	// the channels for tendermint engine notifications
	commitCh          chan *types.Block
	messageCh         chan events.UnverifiedMessageEvent // to send events to the aggregator
	proposedBlockHash common.Hash
	sealMu            sync.Mutex
	coreStarting      atomicBool
	coreRunning       atomicBool
	core              interfaces.Core
	evDispatcher      interfaces.EventDispatcher
	stopped           chan struct{}
	wg                sync.WaitGroup

	// used to save consensus messages while core is stopped
	pendingMessages ring.Ring

	// interface to find peers
	Broadcaster consensus.Broadcaster
	// interface to enqueue blocks to fetcher
	Enqueuer consensus.Enqueuer
	// interface to gossip consensus messages
	gossiper interfaces.Gossiper

	knownMessages *fixsizecache.Cache // the cache of self messages

	contractsMu sync.RWMutex //todo(youssef): is that necessary?
	vmConfig    *vm.Config

	MsgStore   *tendermintCore.MsgStore //TODO: we use this only in tests, to easily reach the msg store when having a reference to the backend. It would be better to just have the `accountability` module as a part of the backend object.
	jailed     map[common.Address]uint64
	jailedLock sync.RWMutex

	aggregator *aggregator

	// buffer for future height events and related metadata
	// TODO(lorenzo) refinements, wrap this stuff into a separate struct?
	future          map[uint64][]*events.UnverifiedMessageEvent // UnverifiedMessageEvent is used slightly inappropriately here, as the future height messages still need to pass the checks in `handleDecodedMsg` before being posted to the aggregator.
	futureMinHeight uint64
	futureMaxHeight uint64
	futureSize      uint64
	futureLock      sync.RWMutex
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

// GetCurrentHeightMessages returns the consensus messages of the current height.
func (sb *Backend) GetCurrentHeightMessages() []message.Msg {
	return sb.core.CurrentHeightMessages()
}

func (sb *Backend) BlockChain() *core.BlockChain {
	return sb.blockchain
}

func (sb *Backend) MessageCh() <-chan events.UnverifiedMessageEvent {
	return sb.messageCh
}

// Address implements tendermint.Backend.Address
func (sb *Backend) Address() common.Address {
	return sb.address
}

// Broadcast implements tendermint.Backend.Broadcast
func (sb *Backend) Broadcast(committee types.Committee, message message.Msg) {
	// send to others
	sb.Gossip(committee, message)
	// send to self (directly to Core and FD, no need to verify local messages)
	go sb.Post(events.MessageEvent{
		Message: message,
		ErrCh:   nil,
		Posted:  time.Now(),
	})
}

func (sb *Backend) AskSync(header *types.Header) {
	sb.gossiper.AskSync(header)
}

// Gossip implements tendermint.Backend.Gossip
func (sb *Backend) Gossip(committee types.Committee, msg message.Msg) {
	sb.gossiper.Gossip(committee, msg)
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

// Commit implements tendermint.Backend.Commit
func (sb *Backend) Commit(proposal *types.Block, round int64, quorumCertificate types.AggregateSignature) error {
	// Check if the proposal is a valid block
	block := &proposal
	if block == nil {
		sb.logger.Error("Invalid proposal, %v", proposal)
		return errInvalidProposal
	}

	h := (*block).Header()
	// Append the quorum certificate and the round into extra-data
	if err := types.WriteQuorumCertificate(h, quorumCertificate); err != nil {
		return err
	}
	if err := types.WriteRound(h, round); err != nil {
		return err
	}
	// update block's header
	updatedBlock := (*block).WithSeal(h)

	sb.logger.Info("Committed block", "hash", proposal.Hash(), "height", proposal.Number().Uint64())
	// - if the proposed and committed blocks are the same, send the proposed hash
	//   to resultCh channel, which is being watched inside the worker.ResultLoop() function.
	// - otherwise, we try to insert the block.
	// -- if success, the ChainHeadEvent event will be broadcasted, try to build
	//    the next block and the previous Seal() will be stopped.
	// -- otherwise, a error will be returned and a round change event will be fired.
	if sb.proposedBlockHash == updatedBlock.Hash() && sb.commitCh != nil {
		// feed block hash to Seal() and wait the Seal() result
		sb.logger.Debug("SUCCESS to compare proposedBlockHash with actual sealed updatedBlock hash", "proposedBlockHash", sb.proposedBlockHash, "updatedBlock.Hash", updatedBlock.Hash())
		select {
		case sb.commitCh <- updatedBlock:
		case <-sb.stopped:
		}
		return nil
	}

	if sb.Enqueuer != nil {
		sb.logger.Debug("enqueuer Enqueue fetcherID updatedBlock")
		sb.Enqueuer.Enqueue(fetcherID, updatedBlock)
	} else {
		sb.logger.Debug("Failed broadcast Enqueue fetcherID updatedBlock, wtf ? ", "proposedBlockHash", sb.proposedBlockHash, "updatedBlock.Hash", updatedBlock.Hash())
	}
	return nil
}

func (sb *Backend) Post(ev interface{}) {
	switch ev := ev.(type) {
	case events.CommitEvent:
		sb.evDispatcher.Post(ev)
	case events.NewCandidateBlockEvent:
		sb.evDispatcher.Post(ev)
	case events.UnverifiedMessageEvent:
		sb.messageCh <- ev
	default:
		sb.eventMux.Post(ev)
	}
}

func (sb *Backend) Subscribe(types ...interface{}) *cmn.TypeMuxSubscription {
	return sb.eventMux.Subscribe(types...)
}

var (
	errMismatchTxhashes = errors.New("mismatch transactions hashes")
	// errProposalNotOnHead is returned for a proposal which does not extend the
	// head of the chain.
	errProposalNotOnHead = errors.New("the proposed block does not extend the head of the chain")
	errInvalidProposal   = errors.New("invalid proposal")
)

// VerifyProposal implements tendermint.Backend.VerifyProposal
func (sb *Backend) VerifyProposal(proposal *types.Block) (time.Duration, error) {
	// Check if the proposal is a valid block
	block := proposal
	if block == nil {
		sb.logger.Error("Invalid proposal, %v", proposal)
		return 0, errInvalidProposal
	}

	// check bad block
	if sb.HasBadProposal(block.Hash()) {
		sb.logger.Error("Invalid proposal, core.ErrBannedHash %v", proposal)
		return 0, core.ErrBannedHash
	}

	// verify if the proposal block is already included in the node's local chain.
	// This scenario can happen when we are processing a proposal, but in the meantime other peers already reached quorum on it,
	// therefore we already received the finalized block through p2p block propagation. The core takes it as a
	// decided height, while any other error of a proposal with a quorum of precommits is a fatal safety error.
	// NOTE: this function execution is not atomic, the block could be not included at the time of this check
	// and become included right after we passed it: the check of the head below looks again.
	if sb.blockchain.HasHeader(block.Hash(), block.NumberU64()) {
		return 0, constants.ErrAlreadyHaveBlock
	}

	// check block body
	txnHash := types.DeriveSha(block.Transactions(), new(trie.Trie))
	uncleHash := types.CalcUncleHash(block.Uncles())
	if txnHash != block.Header().TxHash {
		sb.logger.Error("Invalid proposal, errMismatchTxhashes %v", proposal)
		return 0, errMismatchTxhashes
	}
	if uncleHash != nilUncleHash {
		sb.logger.Error("Invalid proposal, errInvalidUncleHash %v", proposal)
		return 0, errInvalidUncleHash
	}

	// The proposal has to be the next block of the chain, otherwise a quorum could
	// form on a second block for a height which is decided already.
	if head := sb.currentBlock(); block.NumberU64() != head.NumberU64()+1 || block.ParentHash() != head.Hash() {
		if sb.blockchain.HasHeader(block.Hash(), block.NumberU64()) {
			return 0, constants.ErrAlreadyHaveBlock
		}
		return 0, errProposalNotOnHead
	}

	// verify the header of proposed block
	log.Debug("VerifyProposal, verify the header of proposed block", "block.Number", block.Header().Number, "header.MixDigest", block.Header().MixDigest, "header.Extra", len(block.Header().Extra))
	err := sb.VerifyHeader(sb.blockchain, block.Header(), false)
	// ignore errEmptyQuorumCertificate error because we don't have the quorum certificate yet
	if err == nil || errors.Is(err, types.ErrEmptyQuorumCertificate) {
		var (
			receipts types.Receipts

			usedGas        = new(uint64)
			gp             = new(core.GasPool).AddGas(proposal.GasLimit())
			header         = proposal.Header()
			proposalNumber = header.Number.Uint64()
			parent         = sb.blockchain.GetBlock(proposal.ParentHash(), proposal.NumberU64()-1)
		)

		// We need to process all of the transaction to get the latest state to get the latest validators
		state, vaultstate, stateErr := sb.blockchain.StateAt(parent.Root())
		if stateErr != nil {
			log.Error("VerifyProposal, could not get StateAt ", "block.Number", block.Header().Number, "header.MixDigest", block.Header().MixDigest, "header.Extra", block.Header().Extra)
			return 0, stateErr
		}

		// Validate the body of the proposal
		if err = sb.blockchain.Validator().ValidateBody(proposal); err != nil {
			return 0, err
		}

		// sb.blockchain.Processor().Process() was not called because it calls back Finalize() and would have modified the proposal
		// Instead only the transactions are applied to the copied state
		for i, tx := range proposal.Transactions() {
			state.Prepare(tx.Hash(), i)
			// Might be vulnerable to DoS Attack depending on gaslimit
			// Todo : Double check
			receipt, _, err := core.ApplyTransaction(sb.blockchain.Config(), sb.blockchain, nil, gp, state, vaultstate, header, tx, usedGas, *sb.vmConfig)
			if err != nil {
				sb.logger.Error("Error when ApplyTransaction ", "err", err)
				return 0, err
			}
			receipts = append(receipts, receipt)
		}

		state.Prepare(cmn.ACHash(block.Number()), len(block.Transactions()))
		block, err := sb.Finalize(sb.blockchain, header, state, block.Transactions(), nil, receipts)
		if err != nil {
			sb.logger.Error("Error when Finalize ", "err", err)
			return 0, err
		}
		// Finalize writes the committee computed by the contract into the header of the
		// assembled block, while the proposal still carries what the proposer claims.
		committeeSet := block.Header().Committee
		proposed := proposal.Header().Committee
		//Validate the state of the proposal
		if err = sb.blockchain.Validator().ValidateState(block, parent, state, receipts, *usedGas); err != nil {
			sb.logger.Error("Error when ValidateState ", "err", err)
			return 0, err
		}

		//Perform the actual comparison
		if len(proposed) != len(committeeSet) {
			sb.logger.Error("wrong committee set",
				"proposalNumber", proposalNumber,
				"extraLen", len(proposed),
				"currentLen", len(committeeSet),
				"committee", proposed,
				"current", committeeSet,
			)
			return 0, consensus.ErrInconsistentCommitteeSet
		}

		// (the decoded consensus key of a member is made from its bytes, which are compared)
		for i := range committeeSet {
			if proposed[i].Address != committeeSet[i].Address ||
				proposed[i].VotingPower.Cmp(committeeSet[i].VotingPower) != 0 ||
				!bytes.Equal(proposed[i].ConsensusKeyBytes, committeeSet[i].ConsensusKeyBytes) ||
				proposed[i].Index != committeeSet[i].Index {
				sb.logger.Error("wrong committee member in the set",
					"index", i,
					"currentVerifier", sb.address.String(),
					"proposalNumber", proposalNumber,
					"headerCommittee", proposed[i],
					"computedCommittee", committeeSet[i],
					"fullHeader", proposed,
					"fullComputed", committeeSet,
				)
				return 0, consensus.ErrInconsistentCommitteeSet
			}
		}
		// At this stage committee field is consistent with the validator list returned by Soma-contract

		return 0, nil
	} else if errors.Is(err, consensus.ErrFutureBlock) {
		sb.logger.Error("Error when ErrFutureBlock ", "err", err)

		return time.Unix(int64(block.Header().Time), 0).Sub(now()), consensus.ErrFutureBlock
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
	signature := sb.consensusKey.Sign(data[:])
	return signature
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

func (sb *Backend) GetContractABI() *abi.ABI {
	// after the contract is upgradable, call it from contract object rather than from conf.
	return sb.blockchain.ProtocolContracts().ABI()
}

func (sb *Backend) CoreState() interfaces.CoreState {
	return sb.core.CoreState()
}

// CommitteeEnodes retrieve the list of validators enodes for the current block
func (sb *Backend) CommitteeEnodes() []string {
	db, _, err := sb.blockchain.State()
	if err != nil {
		sb.logger.Error("Failed to get state", "err", err)
		return nil
	}
	enodes, err := sb.blockchain.ProtocolContracts().CommitteeEnodes(sb.blockchain.CurrentBlock(), db, false)
	if err != nil {
		sb.logger.Error("Failed to get block committee", "err", err)
		return nil
	}
	return enodes.StrList
}

// SyncPeer Synchronize new connected peer with current height messages
func (sb *Backend) SyncPeer(address common.Address) {
	if sb.Broadcaster == nil {
		return
	}
	sb.logger.Debug("Syncing", "peer", address)
	peer, ok := sb.Broadcaster.FindPeer(address)
	if !ok {
		return
	}
	messages := sb.core.CurrentHeightMessages()
	sb.logger.Debug("sent current height messages", "peer", address, "n", len(messages), "msgs", messages)
	for _, msg := range messages {
		//We do not save sync messages in the arc cache as recipient could not have been able to process some previous sent.
		go peer.SendRaw(NetworkCodes[msg.Code()], msg.Payload()) //nolint
	}
}

// called by tendermint core to dump core state
func (sb *Backend) FutureMsgs() []message.Msg {
	sb.futureLock.RLock()
	defer sb.futureLock.RUnlock()

	var msgs []message.Msg
	for _, evs := range sb.future {
		for _, ev := range evs {
			msgs = append(msgs, ev.Message)
		}
	}

	return msgs
}

// Close implements consensus.Engine.Close. It stops the engine if it is running.
func (sb *Backend) Close() error {
	if err := sb.Stop(); err != nil && err != ErrStoppedEngine {
		return err
	}
	return nil
}
