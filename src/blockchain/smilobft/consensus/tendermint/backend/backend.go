package backend

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/bft"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/interfaces"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	tctypes "go-smilo/src/blockchain/smilobft/consensus/tendermint/core/types"
	"math/big"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"go-smilo/src/blockchain/smilobft/accounts/abi"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus"
	tendermintConfig "go-smilo/src/blockchain/smilobft/consensus/tendermint/config"
	tendermintCore "go-smilo/src/blockchain/smilobft/consensus/tendermint/core"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/events"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/node"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/trie"

	lru "github.com/hashicorp/golang-lru"
	ring "github.com/zfjagann/golang-ring"
)

const (
	// fetcherID is the ID indicates the block is from BFT engine
	fetcherID = "tendermint"
	// ring buffer to be able to handle at maximum 10 rounds, 20 committee and 3 messages types
	ringCapacity = 10 * 20 * 3
)

var (
	// ErrUnauthorizedAddress is returned when given address cannot be found in
	// current validator set.
	ErrUnauthorizedAddress = errors.New("unauthorized address")
	// ErrStoppedEngine is returned if the engine is stopped
	ErrStoppedEngine = errors.New("stopped engine")
)

// New creates an Ethereum Backend for BFT core engine.
func New(config *tendermintConfig.Config,
	privateKey *ecdsa.PrivateKey,
	db ethdb.Database,
	chainConfig *params.ChainConfig,
	vmConfig *vm.Config,
	services *node.TendermintServices,
	evMux *cmn.TypeMux,
	ms *tendermintCore.MsgStore,
	logger log.Logger) *Backend {
	if evMux == nil {
		evMux = new(cmn.TypeMux)
	}
	if ms == nil {
		ms = tendermintCore.NewMsgStore()
	}
	if logger == nil {
		logger = log.New("addr", crypto.PubkeyToAddress(privateKey.PublicKey).String())
	}
	if chainConfig.Tendermint.BlockPeriod != 0 {
		config.BlockPeriod = chainConfig.Tendermint.BlockPeriod
	}

	if config.MinBlocksEmptyMining == nil {
		config.MinBlocksEmptyMining = tendermintConfig.DefaultConfig().MinBlocksEmptyMining
	}
	recents, _ := lru.NewARC(inmemorySnapshots)
	recentMessages, _ := lru.NewARC(inmemoryPeers)
	knownMessages, _ := lru.NewARC(inmemoryMessages)

	backend := &Backend{
		config:         config,
		eventMux:       evMux,
		privateKey:     privateKey,
		address:        crypto.PubkeyToAddress(privateKey.PublicKey),
		logger:         logger,
		db:             db,
		commitCh:       make(chan *types.Block, 1),
		recents:        recents,
		coreStarted:    false,
		recentMessages: recentMessages,
		knownMessages:  knownMessages,
		vmConfig:       vmConfig,
		MsgStore:       ms,
		jailed:         make(map[common.Address]uint64),
	}

	backend.pendingMessages.SetCapacity(ringCapacity)
	core := tendermintCore.New(backend)
	core.SetBlockPeriod(config.BlockPeriod)
	if services != nil {
		core.SetBroadcaster(services.Broadcaster)
		core.SetPrevoter(services.Prevoter)
		core.SetPrecommitter(services.Precommitter)
		core.SetProposer(services.Proposer)
	}
	backend.core = core
	return backend
}

// ----------------------------------------------------------------------------

type Backend struct {
	config       *tendermintConfig.Config
	eventMux     *cmn.TypeMux
	privateKey   *ecdsa.PrivateKey
	address      common.Address
	logger       log.Logger
	db           ethdb.Database
	blockchain   *core.BlockChain
	currentBlock func() *types.Block
	hasBadBlock  func(hash common.Hash) bool

	// the channels for tendermint engine notifications
	commitCh          chan *types.Block
	proposedBlockHash common.Hash
	sealMu            sync.Mutex
	coreStarted       bool
	core              interfaces.Tendermint
	stopped           chan struct{}
	wg                sync.WaitGroup
	coreMu            sync.RWMutex

	// Snapshots for recent block to speed up reorgs
	recents *lru.ARCCache

	// we save the last received p2p.messages in the ring buffer
	pendingMessages ring.Ring

	// event subscription for ChainHeadEvent event
	Broadcaster consensus.Broadcaster

	//TODO: ARCChace is patented by IBM, so probably need to stop using it
	//Update: patent has expired https://patents.google.com/patent/US7167953B2/en
	recentMessages *lru.ARCCache // the cache of peer's messages
	knownMessages  *lru.ARCCache // the cache of self messages

	contractsMu sync.RWMutex //todo(youssef): is that necessary?
	vmConfig    *vm.Config

	MsgStore   *tendermintCore.MsgStore
	jailed     map[common.Address]uint64
	jailedLock sync.RWMutex
}

// GetCurrentHeightMessages returns the consensus messages of the current height.
func (sb *Backend) GetCurrentHeightMessages() []*message.Message {
	return sb.core.CurrentHeightMessages()
}

func (sb *Backend) BlockChain() *core.BlockChain {
	return sb.blockchain
}

// Address implements tendermint.Backend.Address
func (sb *Backend) Address() common.Address {
	return sb.address
}

// Broadcast implements tendermint.Backend.SignAndBroadcast
func (sb *Backend) Broadcast(ctx context.Context, committee types.Committee, payload []byte) error {
	// send to others
	sb.Gossip(ctx, committee, payload)
	// send to self
	msg := events.MessageEvent{
		Payload: payload,
	}
	sb.postEvent(msg)
	return nil
}

func (sb *Backend) postEvent(event interface{}) {
	go sb.Post(event)
}

func (sb *Backend) AskSync(header *types.Header) {
	sb.logger.Info("Consensus liveness lost, broadcasting sync request..")

	targets := make(map[common.Address]struct{})
	for _, val := range header.Committee {
		if val.Address != sb.Address() {
			targets[val.Address] = struct{}{}
		}
	}

	if sb.Broadcaster != nil && len(targets) > 0 {
		for {
			ps := sb.Broadcaster.FindPeers(targets)
			// If we didn't find any peers try again in 10ms or exit if we have
			// been stopped.
			if len(ps) == 0 {
				t := time.NewTimer(10 * time.Millisecond)
				select {
				case <-t.C:
					continue
				case <-sb.stopped:
					return
				}
			}
			count := new(big.Int)
			for addr, p := range ps {
				//ask to a quorum nodes to sync, 1 must then be honest and updated
				if count.Cmp(bft.Quorum(header.TotalVotingPower())) >= 0 {
					break
				}
				sb.logger.Debug("Asking sync to", "addr", addr)
				go p.Send(SyncMsg, []byte{}) //nolint

				member := header.CommitteeMember(addr)
				if member == nil {
					sb.logger.Error("could not retrieve member from address")
					continue
				}
				count.Add(count, member.VotingPower)
			}
			break
		}
	}
}

// Broadcast implements tendermint.Backend.Gossip
func (sb *Backend) Gossip(ctx context.Context, committee types.Committee, payload []byte) {
	hash := types.RLPHash(payload)
	sb.knownMessages.Add(hash, true)

	targets := make(map[common.Address]struct{})
	for _, val := range committee {
		if val.Address != sb.Address() {
			targets[val.Address] = struct{}{}
		}
	}

	if sb.Broadcaster != nil && len(targets) > 0 {
		ps := sb.Broadcaster.FindPeers(targets)
		if len(ps) == 0 {
			log.Warn("Gossip FindPeers returned zero peers ....")
		}
		for addr, p := range ps {
			ms, ok := sb.recentMessages.Get(addr)
			var m *lru.ARCCache
			if ok {
				m, _ = ms.(*lru.ARCCache)
				if _, k := m.Get(hash); k {
					// This peer had this event, skip it
					continue
				}
			} else {
				m, _ = lru.NewARC(inmemoryMessages)
			}

			m.Add(hash, true)
			sb.recentMessages.Add(addr, m)

			err := p.Send(TendermintMsg, payload) //nolint
			if err != nil {
				log.Error("Gossip, TendermintMsg message, FAIL!!!", "payload hash", hash.Hex(), "peer", p.String(), "err", err)
			} else {
				log.Debug("Gossip, TendermintMsg message, OK!!!", "payload hash", hash.Hex(), "peer", p.String())
			}
		}
	}
}

// KnownMsgHash dumps the known messages in case of gossiping.
func (sb *Backend) KnownMsgHash() []common.Hash {
	m := make([]common.Hash, 0, sb.knownMessages.Len())
	for _, v := range sb.knownMessages.Keys() {
		m = append(m, v.(common.Hash))
	}
	return m
}

func (sb *Backend) Logger() log.Logger {
	return sb.logger
}

// Commit implements tendermint.Backend.Commit
func (sb *Backend) Commit(proposal *types.Block, round int64, seals [][]byte) error {
	// Check if the proposal is a valid block
	block := &proposal
	if block == nil {
		sb.logger.Error("Invalid proposal, %v", proposal)
		return errInvalidProposal
	}

	h := (*block).Header()
	// Append seals into extra-data
	err := types.WriteCommittedSeals(h, seals)
	if err != nil {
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

	if sb.Broadcaster != nil {
		sb.logger.Debug("broadcaster Enqueue fetcherID updatedBlock")
		sb.Broadcaster.Enqueue(fetcherID, updatedBlock)
	} else {
		sb.logger.Debug("Failed broadcast Enqueue fetcherID updatedBlock, wtf ? ", "proposedBlockHash", sb.proposedBlockHash, "updatedBlock.Hash", updatedBlock.Hash())
	}
	return nil
}

func (sb *Backend) Post(ev interface{}) {
	sb.eventMux.Post(ev)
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
		return 0, errProposalNotOnHead
	}

	// verify the header of proposed block
	log.Debug("VerifyProposal, verify the header of proposed block", "block.Number", block.Header().Number, "header.MixDigest", block.Header().MixDigest, "header.Extra", len(block.Header().Extra))
	err := sb.VerifyHeader(sb.blockchain, block.Header(), false)
	// ignore errEmptyCommittedSeals error because we don't have the committed seals yet
	if err == nil || err == types.ErrEmptyCommittedSeals {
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

		for i := range committeeSet {
			if proposed[i].Address != committeeSet[i].Address ||
				proposed[i].VotingPower.Cmp(committeeSet[i].VotingPower) != 0 {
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
	} else if err == consensus.ErrFutureBlock {
		sb.logger.Error("Error when ErrFutureBlock ", "err", err)

		return time.Unix(int64(block.Header().Time), 0).Sub(now()), consensus.ErrFutureBlock
	}
	return 0, err
}

// Sign implements tendermint.Backend.Sign
func (sb *Backend) Sign(data []byte) ([]byte, error) {
	hashData := crypto.Keccak256(data)
	return crypto.Sign(hashData, sb.privateKey)
}

// CheckSignature implements tendermint.Backend.VerifySignature
func (sb *Backend) CheckSignature(data []byte, address common.Address, sig []byte) error {
	signer, err := types.GetSignatureAddress(data, sig)
	if err != nil {
		sb.logger.Error("Failed to get signer address", "err", err)
		return err
	}
	// Compare derived addresses
	if signer != address {
		return types.ErrInvalidSignature
	}
	return nil
}

func (sb *Backend) HeadBlock() (*types.Block, common.Address) {
	block := sb.currentBlock()
	var proposer common.Address
	if block.Number().Cmp(common.Big0) > 0 {
		var err error
		proposer, err = sb.Author(block.Header())
		if err != nil {
			sb.logger.Error("Failed to get block proposer", "err", err)
			return new(types.Block), common.Address{}
		}
	}

	// Return header only block here since we don't need block body
	return block, proposer
}

func (sb *Backend) HasBadProposal(hash common.Hash) bool {
	if sb.hasBadBlock == nil {
		return false
	}
	return sb.hasBadBlock(hash)
}

//func (sb *Backend) GetContractAddress() common.Address {
//	return sb.blockchain.ProtocolContracts().Address()
//}

func (sb *Backend) GetContractABI() *abi.ABI {
	// after the contract is upgradable, call it from contract object rather than from conf.
	return sb.blockchain.ProtocolContracts().ABI()
}

func (sb *Backend) CoreState() tctypes.TendermintState {
	return sb.core.CoreState()
}

// Whitelist for the current block
func (sb *Backend) CommitteeEnodes() []string {
	state, _, err := sb.blockchain.State()
	if err != nil {
		sb.logger.Error("Failed to get state", "err", err)
		return nil
	}

	enodes, err := sb.blockchain.ProtocolContracts().CommitteeEnodes(sb.blockchain.CurrentBlock(), state)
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

	sb.logger.Info("Syncing", "peer", address)
	targets := map[common.Address]struct{}{address: {}}
	ps := sb.Broadcaster.FindPeers(targets)
	p, connected := ps[address]
	if !connected {
		return
	}
	messages := sb.core.CurrentHeightMessages()
	for _, msg := range messages {
		//We do not save sync messages in the arc cache as recipient could not have been able to process some previous sent.
		go p.Send(TendermintMsg, msg.GetBytes()) //nolint
	}
}

func (sb *Backend) ResetPeerCache(address common.Address) {
	ms, ok := sb.recentMessages.Get(address)
	var m *lru.ARCCache
	if ok {
		m, _ = ms.(*lru.ARCCache)
		m.Purge()
	}
}

func (sb *Backend) RemoveMessageFromLocalCache(payload []byte) {
	// Note: ARC is thread-safe
	hash := types.RLPHash(payload)
	sb.knownMessages.Remove(hash)
}

// Close implements consensus.Engine.Close. It stops the engine if it is running.
func (sb *Backend) Close() error {
	if err := sb.Stop(); err != nil && err != ErrStoppedEngine {
		return err
	}
	return nil
}
