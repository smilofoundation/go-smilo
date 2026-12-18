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
	"bytes"
	"cmp"
	"crypto/ecdsa"
	"errors"
	"math/big"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	lru "github.com/hashicorp/golang-lru"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus"
	hsCore "go-smilo/src/blockchain/smilobft/consensus/hotstuff/core"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul/validator"
	"go-smilo/src/blockchain/smilobft/consensus/reproposal"
	"go-smilo/src/blockchain/smilobft/consensus/safetyfile"
	"go-smilo/src/blockchain/smilobft/consensus/valvote"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/trie"
)

const (
	// fetcherID is the ID indicates the block is from the HotStuff engine
	fetcherID = "hotstuff"
)

// DefaultMaxTimeout is the longest wait of a round, in seconds.
const DefaultMaxTimeout = 60

// New creates the HotStuff engine: the Ethereum side of the core. The settings are the ones of the chain config, with the
// defaults of the engine where the genesis has none. statePath is the file of the safety data of the validator ("" keeps it
// in memory: tests). New refuses a validator which has blocks and lost that file (see checkSafety).
func New(chainConfig *params.HotStuffConfig, privateKey *ecdsa.PrivateKey, db ethdb.Database, vmConfig *vm.Config, statePath string, options ...Option) (*Backend, error) {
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
		config:           config,
		hotstuffEventMux: new(cmn.TypeMux),
		privateKey:       privateKey,
		address:          crypto.PubkeyToAddress(privateKey.PublicKey),
		logger:           log.New(),
		db:               db,
		commitCh:         make(chan *types.Block, 1),
		recentMessages:   recentMessages,
		knownMessages:    knownMessages,
		vmConfig:         vmConfig,
		statePath:        statePath,
	}
	for _, option := range options {
		option(backend)
	}
	var err error
	if backend.voting, err = backend.newVoting(chainConfig); err != nil {
		return nil, err
	}
	if statePath != "" {
		if err := backend.checkSafety(); err != nil {
			return nil, err
		}
	}
	backend.core = hsCore.New(backend, backend.config)
	return backend, nil
}

// owner is whose safety data the file of this node holds: the chain of the database and the key of the validator.
func (sb *Backend) owner() safetyfile.Owner {
	owner := safetyfile.Owner{Validator: sb.address}
	if sb.db != nil {
		owner.Genesis = rawdb.ReadCanonicalHash(sb.db, 0)
	}
	return owner
}

// readState is the data of the safety file, and false when there is none of this validator: no file, or the file of
// another chain or another key (the data directory was used for them).
func (sb *Backend) readState() ([]byte, bool, error) {
	content, err := safetyfile.Read(sb.statePath)
	if err != nil || content == nil {
		return nil, false, err
	}
	data, ours := safetyfile.Unwrap(sb.owner(), content)
	return data, ours, nil
}

// rejoinFile, next to the safety file, lets a validator which lost that file (or whose chain went back below it) start
// with an empty one, at the risk of the operator. It works once: the engine removes it.
const rejoinFile = "hotstuff-rejoin"

// ErrLostSafety is returned when the chain has blocks and the safety data of a validator is gone: it could vote twice.
var ErrLostSafety = errors.New("hotstuff: the chain has blocks, but the safety data of this validator (what it voted, its lock) is missing. " +
	"If the operator accepts the risk of voting twice (an old copy of \"hotstuff-safety\" has the same risk), create the empty file \"hotstuff-rejoin\" next to it and start again")

// checkSafety runs before the engine starts. A validator which has blocks in its database and no safety file of its own
// has lost it. Any other node without one gets an empty one now, so that a later loss shows: that is the validator which
// starts for the first time and syncs before it votes, and the node which is not a validator. A data directory which was
// removed as a whole can not be told from a new one.
func (sb *Backend) checkSafety() error {
	data, present, err := sb.readState()
	if err != nil {
		return err
	}
	head, validators, err := sb.head()
	if err != nil {
		return err
	}
	rejoin := filepath.Join(filepath.Dir(sb.statePath), rejoinFile)
	if ok, err := safetyfile.Exists(rejoin); err != nil {
		return err
	} else if ok {
		// a file which is there and not ahead of the chain is what the validator needs: it is not thrown away
		if height, good := hsCore.RecordHeight(data); present && good && height <= head+1 {
			sb.logger.Warn("HotStuff: the file hotstuff-rejoin has no effect, the safety data is there")
		} else {
			sb.logger.Warn("HotStuff: the file hotstuff-rejoin is there: this validator starts with empty safety data, and can vote again for what it voted before")
			if err := sb.writeFirstState(); err != nil {
				return err
			}
		}
		return safetyfile.Remove(rejoin)
	}
	if present {
		return sb.mark() // what is in it is for the core to judge
	}
	if head > 0 {
		if slices.Contains(validators, sb.address) {
			return ErrLostSafety
		}
		if lost, err := sb.lost(); err != nil || lost {
			return cmp.Or(err, ErrLostSafety)
		}
	}
	return sb.writeFirstState()
}

// lost is true when the node had a safety file and there is no file at all. It does not ask whether the node is a validator
// of its head: one which a vote adds or has dropped can be a validator at the height it is going to vote in. So it is only
// asked on a chain whose validators vote. A file of another key or chain is not a lost one.
func (sb *Backend) lost() (bool, error) {
	if !sb.voting.Configured() {
		return false, nil
	}
	there, err := safetyfile.Exists(sb.statePath)
	if err != nil || there {
		return false, err
	}
	return sb.marked()
}

// safetyMarker is, with the address of the validator, the key of the database which says that this validator has had a
// safety file. A database which is copied to the node of another key says nothing about that one.
const safetyMarker = "hotstuff-safety-written-"

func (sb *Backend) markerKey() []byte { return append([]byte(safetyMarker), sb.address.Bytes()...) }

// writeFirstState writes the empty record, and then the marker: a crash between the two leaves a file and no marker.
func (sb *Backend) writeFirstState() error {
	if err := sb.SaveState(hsCore.EmptyRecord()); err != nil {
		return err
	}
	return sb.mark()
}

func (sb *Backend) mark() error {
	if sb.db == nil {
		return nil
	}
	return sb.db.Put(sb.markerKey(), []byte{1})
}

// marked is true when this node has had a safety file.
func (sb *Backend) marked() (bool, error) {
	if sb.db == nil {
		return false, nil
	}
	return sb.db.Has(sb.markerKey())
}

// head is the number of the head of the database and the validators its header names: zero for a database without a chain.
func (sb *Backend) head() (uint64, []common.Address, error) {
	if sb.db == nil {
		return 0, nil, nil
	}
	hash := rawdb.ReadHeadBlockHash(sb.db)
	if hash == (common.Hash{}) {
		return 0, nil, nil
	}
	number, ok := rawdb.ReadHeaderNumber(sb.db, hash)
	if ok && number == 0 {
		return 0, nil, nil
	}
	var header *types.Header
	if ok {
		header = rawdb.ReadHeader(sb.db, hash, number)
	}
	if header == nil {
		return 0, nil, errors.New("hotstuff: the header of the head of the chain can not be read")
	}
	validators, err := validatorsOf(header)
	return number, validators, err
}

// ----------------------------------------------------------------------------

// Backend is the HotStuff engine of a node: it implements consensus.Engine for the blockchain and the Backend of the core.
type Backend struct {
	config           *istanbul.Config
	hotstuffEventMux *cmn.TypeMux
	privateKey       *ecdsa.PrivateKey
	address          common.Address
	core             hsCore.Engine
	logger           log.Logger
	db               ethdb.Database
	blockchain       *core.BlockChain
	currentBlock     func() *types.Block
	hasBadBlock      func(hash common.Hash) bool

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

	chainID *big.Int       // with BLS certificates: the chain
	blsKey  blst.SecretKey // and the BLS key of the node

	unkeyedChecked atomic.Bool // warnUnkeyed has run
	evidenceMu     sync.Mutex  // the stored evidence is read, changed and written

	statePath string // the file of the safety data of the core, "" keeps it in memory (tests)
	stateMu   sync.Mutex
	state     []byte
}

// Address implements hsCore.Backend.Address
func (sb *Backend) Address() common.Address {
	return sb.address
}

// Validators implements hsCore.Backend.Validators: the set which validates the block with the given number.
func (sb *Backend) Validators(number uint64) istanbul.ValidatorSet {
	validators, err := sb.retrieveSavedValidators(number, sb.blockchain)
	if err != nil {
		return validator.NewSet(nil, sb.config.GetProposerPolicy())
	}
	return validator.NewSet(validators, sb.config.GetProposerPolicy())
}

// Broadcast implements hsCore.Backend.Broadcast: to the other validators and to this one.
func (sb *Backend) Broadcast(valSet istanbul.ValidatorSet, payload []byte) error {
	_ = sb.Gossip(valSet, payload)
	go func() {
		_ = sb.hotstuffEventMux.Post(istanbul.MessageEvent{Payload: payload})
	}()
	return nil
}

// Gossip implements hsCore.Backend.Gossip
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
			log.Warn("HotStuff: Gossip found no peers")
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

			if err := p.Send(hotstuffMsg, payload); err != nil {
				log.Error("HotStuff: Gossip failed", "payload hash", hash.Hex(), "peer", p.String(), "err", err)
			}
		}
	}
	return nil
}

// Commit implements hsCore.Backend.Commit: the block gets the committed seals and the round of the seals.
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
		sb.logger.Warn("HotStuff: no enqueuer for the committed block", "hash", block.Hash())
	}
	return nil
}

// EventMux implements hsCore.Backend.EventMux
func (sb *Backend) EventMux() *cmn.TypeMux {
	return sb.hotstuffEventMux
}

// Verify implements hsCore.Backend.Verify: the proposal is the next block of the chain with a valid header. The
// state is not executed here: a block whose state root is wrong is refused when it is inserted, after the commit.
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

// Sign implements hsCore.Backend.Sign
func (sb *Backend) Sign(data []byte) ([]byte, error) {
	return crypto.Sign(crypto.Keccak256(data), sb.privateKey)
}

// CheckSignature implements hsCore.Backend.CheckSignature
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

// LastProposal implements hsCore.Backend.LastProposal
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
		sb.logger.Warn("HotStuff: the proposal does not execute", "number", block.NumberU64(), "err", err)
		return err
	}
	if err := sb.blockchain.Validator().ValidateState(block, parent, state, receipts, usedGas); err != nil {
		sb.logger.Warn("HotStuff: the state of the proposal is not the one of its header", "number", block.NumberU64(), "err", err)
		return err
	}
	return nil
}

// Send implements hsCore.Backend.Send: to one validator, which is this one when the leader is the validator itself.
func (sb *Backend) Send(to common.Address, payload []byte) error {
	hash := types.RLPHash(payload)
	sb.knownMessages.Add(hash, true)
	if to == sb.address {
		go func() { _ = sb.hotstuffEventMux.Post(istanbul.MessageEvent{Payload: payload}) }()
		return nil
	}
	if sb.broadcaster == nil {
		return errNoPeers
	}
	ps := sb.broadcaster.FindPeers([]common.Address{to})
	p, ok := ps[to]
	if !ok {
		// the votes are for the leader only: the validators have to be peers (a full mesh)
		return errNoPeers
	}
	return p.Send(hotstuffMsg, payload)
}

var errNoPeers = errors.New("the validator is not connected to the leader: the validators of a HotStuff chain are peers of each other (static or trusted)")

// SaveState implements hsCore.Backend.SaveState: the safety data is on disk when it returns (written to a file next to
// the node, flushed and renamed over the old one), and a vote is sent after it.
func (sb *Backend) SaveState(data []byte) error {
	sb.stateMu.Lock()
	defer sb.stateMu.Unlock()
	sb.state = bytes.Clone(data)
	if sb.statePath == "" {
		return nil
	}
	return safetyfile.Write(sb.statePath, safetyfile.Wrap(sb.owner(), data))
}

// LoadState implements hsCore.Backend.LoadState: what was saved last, nil when nothing was.
func (sb *Backend) LoadState() ([]byte, error) {
	sb.stateMu.Lock()
	defer sb.stateMu.Unlock()
	if sb.state != nil {
		return bytes.Clone(sb.state), nil
	}
	if sb.statePath == "" {
		return nil, nil
	}
	data, _, err := sb.readState()
	return data, err
}

// Joining is true when the validator of the address can be one from the block after number on: there is an open vote to add
// it at the head below number.
func (sb *Backend) Joining(number uint64, address common.Address) bool {
	if !sb.voting.Configured() || number == 0 || sb.blockchain == nil {
		return false
	}
	return sb.voting.Joining(sb.blockchain, sb.blockchain.GetHeaderByNumber(number-1), address)
}
