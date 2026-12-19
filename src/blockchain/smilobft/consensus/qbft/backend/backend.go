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

package backend

import (
	"crypto/ecdsa"
	"math/big"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	lru "github.com/hashicorp/golang-lru"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul/validator"
	qbftCore "go-smilo/src/blockchain/smilobft/consensus/qbft/core"
	"go-smilo/src/blockchain/smilobft/consensus/reproposal"
	"go-smilo/src/blockchain/smilobft/consensus/valvote"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/trie"
)

const (
	// fetcherID is the ID indicates the block is from the QBFT engine
	fetcherID = "qbft"
)

// DefaultMaxTimeout is the longest wait of a round, in seconds.
const DefaultMaxTimeout = 60

// New creates the QBFT engine: the Ethereum side of the core. The settings are the ones of the chain config, with the
// defaults of the engine where the genesis has none. statePath is the file of the safety data of the validator ("" keeps
// it in memory: tests). New refuses a validator which lost that file (see checkSafety).
func New(chainConfig *params.QBFTConfig, privateKey *ecdsa.PrivateKey, db ethdb.Database, vmConfig *vm.Config, statePath string) (*Backend, error) {
	config := &istanbul.Config{
		RequestTimeout:       istanbul.DefaultConfig.RequestTimeout,
		MaxTimeout:           DefaultMaxTimeout,
		BlockPeriod:          istanbul.DefaultConfig.BlockPeriod,
		Epoch:                istanbul.DefaultConfig.Epoch,
		ProposerPolicy:       istanbul.ProposerPolicy(chainConfig.ProposerPolicy),
		MinBlocksEmptyMining: istanbul.DefaultConfig.MinBlocksEmptyMining,
	}
	if chainConfig.Epoch != 0 {
		config.Epoch = chainConfig.Epoch
	}
	if chainConfig.RequestTimeout != 0 {
		config.RequestTimeout = chainConfig.RequestTimeout
	}
	if chainConfig.BlockPeriod != 0 {
		config.BlockPeriod = chainConfig.BlockPeriod
	}

	recentMessages, _ := lru.NewARC(inmemoryPeers)
	knownMessages, _ := lru.NewARC(inmemoryMessages)
	backend := &Backend{
		config:         config,
		qbftEventMux:   new(cmn.TypeMux),
		privateKey:     privateKey,
		address:        crypto.PubkeyToAddress(privateKey.PublicKey),
		logger:         log.New(),
		db:             db,
		commitCh:       make(chan *types.Block, 1),
		recentMessages: recentMessages,
		knownMessages:  knownMessages,
		vmConfig:       vmConfig,
		statePath:      statePath,
		voting:         valvote.New(chainConfig.ValidatorVoteBlock, chainConfig.Epoch),
	}
	if statePath != "" {
		if err := backend.checkSafety(); err != nil {
			return nil, err
		}
	}
	backend.core = qbftCore.New(backend, backend.config)
	return backend, nil
}

// ----------------------------------------------------------------------------

// Backend is the QBFT engine of a node: it implements consensus.Engine for the blockchain and the Backend of the core.
type Backend struct {
	config       *istanbul.Config
	qbftEventMux *cmn.TypeMux
	privateKey   *ecdsa.PrivateKey
	address      common.Address
	core         qbftCore.Engine
	logger       log.Logger
	db           ethdb.Database
	blockchain   *core.BlockChain
	currentBlock func() *types.Block
	hasBadBlock  func(hash common.Hash) bool

	// the channel of the blocks which the miner waits for
	commitCh          chan *types.Block
	proposedBlockHash common.Hash
	proposedMu        sync.Mutex // proposedBlockHash and commitCh, see engine.go
	sealMu            sync.Mutex
	coreStarted       bool
	coreMu            sync.RWMutex

	broadcaster consensus.Broadcaster
	enqueuer    consensus.Enqueuer

	recentMessages *lru.ARCCache // the cache of peer's messages
	knownMessages  *lru.ARCCache // the cache of self messages

	vmConfig *vm.Config // the configuration of the EVM which executes the proposals

	voting *valvote.Voting // the changes of the validators by the votes in the headers

	statePath string // the file of the safety data of the core, "" keeps it in memory (tests)
	stateMu   sync.Mutex
	state     []byte
}

// Address implements qbftCore.Backend.Address
func (sb *Backend) Address() common.Address {
	return sb.address
}

// Validators implements qbftCore.Backend.Validators: the set which validates the block with the given number.
func (sb *Backend) Validators(number uint64) istanbul.ValidatorSet {
	validators, err := sb.retrieveSavedValidators(number, sb.blockchain)
	if err != nil {
		return validator.NewSet(nil, sb.config.GetProposerPolicy())
	}
	return validator.NewSet(validators, sb.config.GetProposerPolicy())
}

// Broadcast implements qbftCore.Backend.Broadcast: to the other validators and to this one.
func (sb *Backend) Broadcast(valSet istanbul.ValidatorSet, payload []byte) error {
	_ = sb.Gossip(valSet, payload)
	go func() {
		_ = sb.qbftEventMux.Post(istanbul.MessageEvent{Payload: payload})
	}()
	return nil
}

// Gossip implements qbftCore.Backend.Gossip
func (sb *Backend) Gossip(valSet istanbul.ValidatorSet, payload []byte) error {
	hash := types.RLPHash(payload)
	sb.knownMessages.Add(hash, true)

	var targets []common.Address
	for _, val := range valSet.List() {
		if val.Address() != sb.Address() {
			targets = append(targets, val.Address())
		}
	}

	if sb.broadcaster != nil && len(targets) > 0 {
		ps := sb.broadcaster.FindPeers(targets)
		if len(ps) == 0 {
			log.Warn("QBFT: Gossip found no peers")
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

			if err := p.Send(qbftMsg, payload); err != nil {
				log.Error("QBFT: Gossip failed", "payload hash", hash.Hex(), "peer", p.String(), "err", err)
			}
		}
	}
	return nil
}

// Commit implements qbftCore.Backend.Commit: the block gets the committed seals and the round of the seals.
func (sb *Backend) Commit(proposal istanbul.Proposal, seals [][]byte, round *big.Int) error {
	block, ok := proposal.(*types.Block)
	if !ok {
		sb.logger.Error("Invalid proposal", "proposal", proposal)
		return errInvalidProposal
	}

	h := block.Header()
	if err := writeCommittedSeals(h, seals, round); err != nil {
		return err
	}
	block = block.WithSeal(h)

	sb.logger.Info("Committed", "address", sb.Address(), "hash", proposal.Hash(), "number", proposal.Number().Uint64(), "round", round)
	// - if the proposed and committed blocks are the same, send the block to the commit channel, which is watched
	//   inside Seal().
	// - otherwise, insert the block through the fetcher: the ChainHeadEvent which follows starts the next height.
	// (a send which cannot be made at once means that nobody waits in Seal: the block goes the other way, and the core
	// is never blocked)
	if sb.sendToSeal(block) {
		return nil
	}
	if sb.enqueuer != nil {
		sb.enqueuer.Enqueue(fetcherID, block)
	} else {
		sb.logger.Warn("QBFT: no enqueuer for the committed block", "hash", block.Hash())
	}
	return nil
}

// EventMux implements qbftCore.Backend.EventMux
func (sb *Backend) EventMux() *cmn.TypeMux {
	return sb.qbftEventMux
}

// Verify implements qbftCore.Backend.Verify: the proposal is the next block of the chain with a valid header, and it
// executes: its state root, gas used and receipts are the ones of its header (verifyState).
func (sb *Backend) Verify(proposal istanbul.Proposal) (time.Duration, error) {
	block, ok := proposal.(*types.Block)
	if !ok {
		sb.logger.Error("Invalid proposal", "proposal", proposal)
		return 0, errInvalidProposal
	}
	if sb.HasBadProposal(block.Hash()) {
		return 0, core.ErrBannedHash
	}

	if err := reproposal.CheckSize(block); err != nil {
		return 0, err
	}

	// check block body
	if txnHash := types.DeriveSha(block.Transactions(), trie.NewStackTrie(nil)); txnHash != block.Header().TxHash {
		return 0, errMismatchTxhashes
	}
	if types.CalcUncleHash(block.Uncles()) != nilUncleHash {
		return 0, errInvalidUncleHash
	}

	// The proposal has to be the next block of the chain, otherwise a quorum could form on a second block for a height
	// which is decided already.
	if head := sb.currentBlock(); block.NumberU64() != head.NumberU64()+1 || block.ParentHash() != head.Hash() {
		return 0, errProposalNotOnHead
	}

	// the header, without the seals which it does not have yet
	err := sb.VerifyHeader(sb.blockchain, block.Header(), false)
	if err == nil || err == types.ErrEmptyCommittedSeals {
		// ... and the state: a validator only prepares a block which it can insert. A block with a wrong state root which
		// a quorum prepared could not be imported by anybody, and every justification of the next rounds would have to
		// carry it as the prepared block.
		return 0, sb.verifyState(block)
	}
	if err == consensus.ErrFutureBlock {
		return time.Unix(int64(block.Header().Time), 0).Sub(now()), consensus.ErrFutureBlock
	}
	return 0, err
}

// Sign implements qbftCore.Backend.Sign
func (sb *Backend) Sign(data []byte) ([]byte, error) {
	return crypto.Sign(crypto.Keccak256(data), sb.privateKey)
}

// CheckSignature implements qbftCore.Backend.CheckSignature
func (sb *Backend) CheckSignature(data []byte, address common.Address, sig []byte) error {
	signer, err := types.GetSignatureAddress(data, sig)
	if err != nil {
		return err
	}
	if signer != address {
		return types.ErrInvalidSignature
	}
	return nil
}

// LastProposal implements qbftCore.Backend.LastProposal
func (sb *Backend) LastProposal() (istanbul.Proposal, common.Address) {
	block := sb.currentBlock()

	var proposer common.Address
	if block.Number().Cmp(common.Big0) > 0 {
		var err error
		proposer, err = sb.Author(block.Header())
		if err != nil {
			sb.logger.Error("Failed to get block proposer", "err", err)
			return nil, common.Address{}
		}
	}
	return block, proposer
}

func (sb *Backend) HasBadProposal(hash common.Hash) bool {
	if sb.hasBadBlock == nil {
		return false
	}
	return sb.hasBadBlock(hash)
}

func (sb *Backend) Close() error {
	return nil
}

// verifyState executes the block on the state of its parent, and compares what comes out with the header: the body, the
// gas used, the receipts and the state root.
func (sb *Backend) verifyState(block *types.Block) error {
	parent := sb.blockchain.GetBlock(block.ParentHash(), block.NumberU64()-1)
	if parent == nil {
		return consensus.ErrUnknownAncestor
	}
	state, privateState, err := sb.blockchain.StateAt(parent.Root())
	if err != nil {
		return err
	}
	if err := sb.blockchain.Validator().ValidateBody(block); err != nil {
		return err
	}
	vmConfig := vm.Config{}
	if sb.vmConfig != nil {
		vmConfig = *sb.vmConfig
	}
	receipts, _, _, usedGas, _, _, err := sb.blockchain.Processor().Process(block, state, privateState, vmConfig)
	if err != nil {
		sb.logger.Warn("QBFT: the proposal does not execute", "number", block.NumberU64(), "err", err)
		return err
	}
	if err := sb.blockchain.Validator().ValidateState(block, parent, state, receipts, usedGas); err != nil {
		sb.logger.Warn("QBFT: the state of the proposal is not the one of its header", "number", block.NumberU64(), "err", err)
		return err
	}
	return nil
}

// Joining is true when the validator of the address can be one from the block after number on: there is an open vote to add
// it at the head below number.
func (sb *Backend) Joining(number uint64, address common.Address) bool {
	if !sb.voting.Configured() || number == 0 || sb.blockchain == nil {
		return false
	}
	return sb.voting.Joining(sb.blockchain, sb.blockchain.GetHeaderByNumber(number-1), address)
}
