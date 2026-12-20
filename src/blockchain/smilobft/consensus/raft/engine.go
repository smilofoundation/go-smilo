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

package raft

import (
	"context"
	"crypto/ecdsa"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/misc"
	"go-smilo/src/blockchain/smilobft/consensus/misc/eip1559"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
	"go-smilo/src/blockchain/smilobft/trie"
)

// Warning is what every place which tells about the engine (the log at the start, the RPC) says about it.
const Warning = "Raft is NOT Byzantine fault tolerant: one leader decides the order of the blocks, and a member which lies or is hacked can write any history. Use it only when every member belongs to one operator who trusts all of them."

const (
	// DefaultBlockPeriod is the least number of seconds between two blocks.
	DefaultBlockPeriod = 1
	// DefaultTickMs is the length of a tick of the library, in milliseconds.
	DefaultTickMs = 200
	// DefaultElectionTicks is the number of ticks without a leader before a member stands for election.
	DefaultElectionTicks = 10

	// reproposeAfter is how long the leader waits for its block to be applied before it proposes it again: a
	// proposal can be lost when the term changes.
	reproposeAfter = 10 * time.Second
	// maxBlockSize is the largest block which fits an eth p2p message (10 MiB) with the overhead of the messages.
	maxBlockSize = 8 << 20
	// rejoinFile is the file in the Raft directory by which the operator allows a node which has blocks and no log.
	rejoinFile = "rejoin"
	// raftMsg is the message code of the engine (as the other engines have it).
	raftMsg = 0x11
)

// The waits of the apply loop: for the head to come up to a block, and between two tries of an insert (variables for the tests).
var (
	pendingWait = 200 * time.Millisecond
	retryWait   = time.Second
)

var (
	errUnauthorized     = errors.New("unauthorized: not a member of the cluster")
	errInvalidExtra     = errors.New("invalid extra data: not a vanity and a signature")
	errInvalidMixDigest = errors.New("invalid mix digest")
	errInvalidDiff      = errors.New("invalid difficulty")
	errInvalidNonce     = errors.New("invalid nonce")
	errInvalidUncles    = errors.New("non empty uncle hash")
	errInvalidTimestamp = errors.New("invalid timestamp")
	errUnknownBlock     = errors.New("unknown block")
	errInvalidCoinbase  = errors.New("the coinbase is not the signer")
	errNotStarted       = errors.New("the raft engine is not running")
	errBlockTooBig      = errors.New("the block is too big for one message of the network")
	errNoPeer           = errors.New("the member is not a peer")

	// ErrLostLog is returned when the chain has blocks and the log of the node is gone: the node would forget what it promised.
	ErrLostLog = errors.New("raft: the chain has blocks, but the log of the node is missing. A node which lost its log can make the cluster lose blocks. " +
		"Restore the directory \"raft\" of the data directory from a backup; if the operator accepts the risk, create the empty file \"rejoin\" in it and start again")

	defaultDifficulty = big.NewInt(1)
	nilUncleHash      = types.CalcUncleHash(nil)
	emptyNonce        = types.BlockNonce{}
)

// Backend is the Raft engine of a node. It implements consensus.Engine, consensus.BFT (the name is the one the miner
// asks for: it starts the engine of a node which mines), consensus.Handler and consensus.MessageChannel.
type Backend struct {
	config  *params.RaftConfig
	period  uint64
	key     *ecdsa.PrivateKey
	address common.Address
	id      uint64 // the id of this node in the cluster, 0 for a node which is not a member
	db      ethdb.Database
	dir     string // the directory of the log, "" keeps it in memory
	logger  log.Logger

	mu          sync.RWMutex
	nd          *node
	started     bool
	broadcaster consensus.Broadcaster
	head        func() *types.Block
	insert      func(*types.Block) error
	hasBad      func(common.Hash) bool
	startErr    error // why the node did not start, nil when it did
}

// New creates the engine. dir is the directory of the log, "raft" of the data directory (empty keeps the log in memory: for a node
// without a data directory, and the tests). It refuses a node which has blocks and lost its log.
func New(config *params.RaftConfig, key *ecdsa.PrivateKey, db ethdb.Database, dir string) (*Backend, error) {
	if err := config.Check(); err != nil {
		return nil, err
	}
	b := &Backend{
		config:  config,
		period:  config.BlockPeriod,
		key:     key,
		address: crypto.PubkeyToAddress(key.PublicKey),
		db:      db,
		dir:     dir,
		logger:  log.New("engine", "raft"),
	}
	if b.period == 0 {
		b.period = DefaultBlockPeriod
	}
	for i, m := range config.Members {
		if m == b.address {
			b.id = uint64(i + 1)
		}
	}
	if b.id != 0 && dir != "" && db != nil {
		if err := checkLog(db, dir); err != nil {
			return nil, err
		}
	}
	return b, nil
}

// checkLog refuses a node which has blocks and no log (see ErrLostLog).
func checkLog(db ethdb.Database, dir string) error {
	hash := rawdb.ReadHeadBlockHash(db)
	if hash == (common.Hash{}) {
		return nil
	}
	if number, ok := rawdb.ReadHeaderNumber(db, hash); !ok || number == 0 {
		return nil
	}
	if st, err := os.Stat(filepath.Join(dir, walFileName)); err == nil && st.Size() > 0 {
		return nil
	}
	if _, err := os.Stat(filepath.Join(dir, rejoinFile)); err == nil {
		return nil
	}
	return ErrLostLog
}

// Address is the address of the key of the node.
func (b *Backend) Address() common.Address { return b.address }

// member is the address of the member with the id.
func (b *Backend) member(id uint64) (common.Address, bool) {
	if id == 0 || id > uint64(len(b.config.Members)) {
		return common.Address{}, false
	}
	return b.config.Members[id-1], true
}

func (b *Backend) isMember(a common.Address) bool {
	for _, m := range b.config.Members {
		if m == a {
			return true
		}
	}
	return false
}

// Author retrieves the address of the member which signed the block: the coinbase, which VerifyHeader makes the signer.
func (b *Backend) Author(header *types.Header) (common.Address, error) {
	return header.Coinbase, nil
}

// VerifyHeader checks the rules of a header. There is no check of the clock: the blocks are the ones of the log, and
// every node must say the same about them whenever it applies them.
func (b *Backend) VerifyHeader(headerChain consensus.ChainHeaderReader, header *types.Header, seal bool) error {
	return b.verifyHeader(consensus.ToChainReader(headerChain), header, nil)
}

func (b *Backend) verifyHeader(chain consensus.ChainReader, header *types.Header, parents []*types.Header) error {
	if header.Number == nil {
		return errUnknownBlock
	}
	if err := consensus.VerifyNumber(chain, header); err != nil {
		return err
	}
	if err := misc.VerifyWithdrawalsHash(chain.Config(), header); err != nil {
		return err
	}
	if len(header.Extra) != types.RaftExtraVanity+types.RaftExtraSeal {
		return errInvalidExtra
	}
	if header.Nonce != emptyNonce {
		return errInvalidNonce
	}
	if header.MixDigest != types.RaftDigest {
		return errInvalidMixDigest
	}
	if header.UncleHash != nilUncleHash {
		return errInvalidUncles
	}
	if header.Difficulty == nil || header.Difficulty.Cmp(defaultDifficulty) != 0 {
		return errInvalidDiff
	}
	number := header.Number.Uint64()
	if number == 0 {
		return nil
	}
	var parent *types.Header
	if len(parents) > 0 {
		parent = parents[len(parents)-1]
	} else {
		parent = chain.GetHeader(header.ParentHash, number-1)
	}
	if parent == nil || parent.Number.Uint64() != number-1 || parent.Hash() != header.ParentHash {
		return consensus.ErrUnknownAncestor
	}
	if parent.Time+b.period > header.Time {
		return errInvalidTimestamp
	}
	if err := misc.VerifyBFTCancunHeader(chain.Config(), parent, header); err != nil {
		return err
	}
	// gas limit, gas used and base fee
	if err := eip1559.VerifyBFTGasHeader(chain.Config(), parent, header); err != nil {
		return err
	}
	return b.verifySigner(header)
}

// verifySigner checks that a member signed the header, and that the coinbase is that member.
func (b *Backend) verifySigner(header *types.Header) error {
	signer, err := types.RaftSigner(header)
	if err != nil {
		return err
	}
	if !b.isMember(signer) {
		return errUnauthorized
	}
	if header.Coinbase != signer {
		return errInvalidCoinbase
	}
	return nil
}

// VerifyHeaders verifies a batch of headers.
func (b *Backend) VerifyHeaders(headerChain consensus.ChainHeaderReader, headers []*types.Header, seals []bool) (chan<- struct{}, <-chan error) {
	chain := consensus.ToChainReader(headerChain)
	abort := make(chan struct{})
	results := make(chan error, len(headers))
	go func() {
		for i, header := range headers {
			err := b.verifyHeader(chain, header, headers[:i])
			select {
			case <-abort:
				return
			case results <- err:
			}
		}
	}()
	return abort, results
}

// VerifyUncles: a block has no uncles.
func (b *Backend) VerifyUncles(chain consensus.ChainReader, block *types.Block) error {
	if len(block.Uncles()) > 0 {
		return errInvalidUncles
	}
	return nil
}

// VerifySeal checks the signature of the header.
func (b *Backend) VerifySeal(headerChain consensus.ChainHeaderReader, header *types.Header) error {
	if header.Number == nil || header.Number.Uint64() == 0 {
		return errUnknownBlock
	}
	return b.verifySigner(header)
}

// Prepare initialises the consensus fields of a header.
func (b *Backend) Prepare(headerChain consensus.ChainHeaderReader, header *types.Header) error {
	chain := consensus.ToChainReader(headerChain)
	header.Coinbase = b.address
	header.Nonce = emptyNonce
	header.MixDigest = types.RaftDigest
	header.Difficulty = defaultDifficulty
	header.Extra = make([]byte, types.RaftExtraVanity+types.RaftExtraSeal)

	number := header.Number.Uint64()
	parent := chain.GetHeader(header.ParentHash, number-1)
	if parent == nil {
		return consensus.ErrUnknownAncestor
	}
	header.Time = parent.Time + b.period
	if now := uint64(time.Now().Unix()); header.Time < now {
		header.Time = now
	}
	return nil
}

// Finalize assembles the block: no rewards, no uncles, no withdrawals.
func (b *Backend) Finalize(chain consensus.ChainReader, header *types.Header, state *state.StateDB, txs []*types.Transaction,
	uncles []*types.Header, receipts []*types.Receipt, withdrawals []*types.Withdrawal) (*types.Block, error) {
	if len(withdrawals) > 0 {
		return nil, errors.New("withdrawals are not supported by the engine")
	}
	header.Root = state.IntermediateRoot(chain.Config().IsEIP158(header.Number))
	header.UncleHash = nilUncleHash
	return types.NewBlock(header, &types.Body{Transactions: txs, Withdrawals: withdrawals}, receipts, trie.NewStackTrie(nil)), nil
}

// SealHash is the hash the signature of a block is over.
func (b *Backend) SealHash(header *types.Header) common.Hash {
	h, err := types.RaftSealHash(header)
	if err != nil {
		return common.Hash{}
	}
	return h
}

// CalcDifficulty: every block has difficulty 1.
func (b *Backend) CalcDifficulty(headerChain consensus.ChainHeaderReader, time uint64, parent *types.Header) *big.Int {
	return defaultDifficulty
}

// Seal is the part of the leader. Every member which mines waits here, because the miner builds again only when the
// head of the chain moves. The member which leads signs the block and proposes it to the log; whoever's block the log
// commits first at this height is applied (by applyBlock, the only code which writes blocks) and the head moves: then Seal
// is over. It never returns a block, so the miner never writes one: the log decides.
func (b *Backend) Seal(chain consensus.ChainReader, block *types.Block, stop <-chan struct{}) (*types.Block, error) {
	b.mu.RLock()
	nd, head := b.nd, b.head
	b.mu.RUnlock()
	if nd == nil || head == nil {
		return nil, errNotStarted
	}
	if err := nd.err(); err != nil {
		return nil, err
	}
	header := block.Header()
	number := header.Number.Uint64()
	if chain.GetHeader(header.ParentHash, number-1) == nil {
		return nil, consensus.ErrUnknownAncestor
	}
	// the time of the block (the period)
	if delay := time.Until(time.Unix(int64(header.Time), 0)); delay > 0 {
		select {
		case <-time.After(delay):
		case <-stop:
			return nil, nil
		}
	}

	var (
		data         []byte
		proposedTerm uint64
		lastProposal time.Time
	)
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		if head().NumberU64() >= number {
			return nil, nil // the log has a block at this height
		}
		if term := nd.term.Load(); nd.isLeader() && (term != proposedTerm || time.Since(lastProposal) > reproposeAfter) {
			if data == nil {
				var err error
				if data, err = b.signedBlock(block); err != nil {
					return nil, err
				}
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			err := nd.propose(ctx, data)
			cancel()
			if err == nil {
				proposedTerm, lastProposal = term, time.Now()
			} else {
				b.logger.Debug("Proposal not taken", "number", number, "err", err)
			}
		}
		select {
		case <-stop:
			return nil, nil
		case <-tick.C:
		}
	}
}

// signedBlock signs the block with the key of the node and encodes it.
func (b *Backend) signedBlock(block *types.Block) ([]byte, error) {
	header := block.Header()
	hash, err := types.RaftSealHash(header)
	if err != nil {
		return nil, err
	}
	sig, err := crypto.Sign(hash.Bytes(), b.key)
	if err != nil {
		return nil, err
	}
	copy(header.Extra[types.RaftExtraVanity:], sig)
	signed := block.WithSeal(header)
	data, err := rlp.EncodeToBytes(signed)
	if err != nil {
		return nil, err
	}
	if len(data) > maxBlockSize {
		return nil, errBlockTooBig
	}
	return data, nil
}

// apply is the state machine: it implements stateMachine. Blocks are applied in the order of the log, here only. The
// rules, which every node follows to the same result:
//   - a block which is not above the head is skipped (a replay after a restart, a block proposed twice, a block of a
//     deposed leader at a height which the log has filled);
//   - a block on the head is inserted;
//   - a block above head+1 waits for the head to come up to it (the node is behind: the eth sync fills the gap);
//   - a block at head+1 on another parent is dropped, as is a block which does not pass the rules.
func (b *Backend) apply(index uint64, data []byte, stop <-chan struct{}) error {
	var block types.Block
	if err := rlp.DecodeBytes(data, &block); err != nil {
		b.logger.Error("Raft: an entry which is not a block, dropped", "index", index, "err", err)
		return nil
	}
	for {
		b.mu.RLock()
		head, insert := b.head, b.insert
		b.mu.RUnlock()
		if head == nil || insert == nil {
			return errNotStarted
		}
		cur := head()
		n := block.NumberU64()
		switch {
		case n <= cur.NumberU64():
			b.logger.Debug("Raft: block skipped, the chain is past it", "index", index, "number", n, "head", cur.NumberU64())
			return nil
		case n == cur.NumberU64()+1 && block.ParentHash() == cur.Hash():
			return b.insertBlock(&block, index, insert, stop)
		case n == cur.NumberU64()+1:
			b.logger.Info("Raft: block dropped, it is not on the head", "index", index, "number", n, "hash", block.Hash())
			return nil
		}
		select {
		case <-stop:
			return errNodeStopped
		case <-time.After(pendingWait):
		}
	}
}

// insertBlock writes the block. An error which is not about the block (the clock of the machine, the database, a
// shutdown) is tried again: the block is dropped only when the rules said no, three times.
func (b *Backend) insertBlock(block *types.Block, index uint64, insert func(*types.Block) error, stop <-chan struct{}) error {
	for attempt := 1; ; attempt++ {
		err := insert(block)
		if err == nil || errors.Is(err, core.ErrKnownBlock) {
			b.logger.Debug("Raft: block applied", "index", index, "number", block.NumberU64(), "hash", block.Hash())
			return nil
		}
		select {
		case <-stop:
			return errNodeStopped
		default:
		}
		if !transient(err) && attempt >= 3 {
			b.logger.Error("Raft: block dropped, it does not pass the rules", "index", index, "number", block.NumberU64(), "hash", block.Hash(), "err", err)
			return nil
		}
		b.logger.Warn("Raft: block not inserted, trying again", "index", index, "number", block.NumberU64(), "attempt", attempt, "err", err)
		select {
		case <-stop:
			return errNodeStopped
		case <-time.After(retryWait):
		}
	}
}

// errInsertionInterrupted is the text of the error of the chain when it is stopped in the middle of an insert (not exported by core).
const errInsertionInterrupted = "insertion is interrupted"

// transient tells the errors of the machine from the ones of the block.
func transient(err error) bool {
	return err != nil && err.Error() == errInsertionInterrupted ||
		errors.Is(err, consensus.ErrFutureBlock) || errors.Is(err, consensus.ErrUnknownAncestor) ||
		errors.Is(err, consensus.ErrPrunedAncestor) || errors.Is(err, core.ErrNoGenesis) || errors.Is(err, os.ErrClosed)
}

// APIs returns the RPC API of the engine.
func (b *Backend) APIs(headerChain consensus.ChainHeaderReader) []rpc.API {
	return []rpc.API{{Namespace: "raft", Version: "1.0", Service: &API{b: b}, Public: true}}
}

// ProtocolOld implements consensus.BFT: the name and the message codes of the eth protocol the engine runs over.
func (b *Backend) ProtocolOld() consensus.Protocol { return consensus.RaftProtocol }

// Start implements consensus.BFT: the node of the cluster is started on the log of its directory.
func (b *Backend) Start(_ context.Context, chain consensus.ChainReader, currentBlock func() *types.Block, hasBadBlock func(hash common.Hash) bool) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.started {
		return errors.New("the raft engine is already started")
	}
	bc, ok := chain.(*core.BlockChain)
	if !ok {
		return errors.New("raft: the chain is not a blockchain")
	}
	insert := func(block *types.Block) error {
		_, err := bc.InsertChain(types.Blocks{block})
		return err
	}
	return b.startWith(currentBlock, insert, hasBadBlock)
}

// startWith starts the engine on a chain given by its head and the way a block is inserted into it. Call with the lock.
func (b *Backend) startWith(currentBlock func() *types.Block, insert func(*types.Block) error, hasBadBlock func(common.Hash) bool) error {
	b.head, b.insert, b.hasBad = currentBlock, insert, hasBadBlock
	b.logger.Warn(Warning)
	if b.id == 0 {
		b.logger.Warn("This node is not a member of the Raft cluster of the genesis: it follows the chain, and does not take part")
		b.started = true
		return nil
	}
	b.started = true
	if err := b.startNode(); err != nil {
		// not an error of Start: the miner panics on one. The node is a member which does not take part, and says so.
		b.startErr = err
		b.logger.Error("Raft: the node cannot start, this member does not take part", "err", err)
	}
	return nil
}

// startNode opens the log and starts the node. Call with the lock.
func (b *Backend) startNode() error {
	dir := b.dir
	cfg := clusterConfig{
		id:             b.id,
		members:        b.config.Members,
		tick:           time.Duration(orDefault(b.config.TickMs, DefaultTickMs)) * time.Millisecond,
		electionTicks:  int(orDefault(b.config.ElectionTicks, DefaultElectionTicks)),
		heartbeatTicks: 1,
	}
	nd, err := startNode(cfg, dir, b, engineSender{b}, b.logger)
	if err != nil {
		return err
	}
	if dir != "" {
		_ = os.Remove(filepath.Join(dir, rejoinFile)) // the log is there now
	}
	b.nd = nd
	b.startErr = nil
	return nil
}

func orDefault(v, d uint64) uint64 {
	if v == 0 {
		return d
	}
	return v
}

// Stop implements consensus.BFT. The miner stops the engine when the node starts to sync: the node and its log are
// closed, and messages are dropped until Start opens them again from the log.
func (b *Backend) Stop() error {
	b.mu.Lock()
	nd := b.nd
	b.nd = nil
	b.started = false
	b.startErr = nil
	b.mu.Unlock()
	if nd != nil {
		nd.close()
	}
	return nil
}

// Close implements consensus.Engine.
func (b *Backend) Close() error { return b.Stop() }

// engineSender sends the messages of the node to the peers of the eth protocol.
type engineSender struct{ b *Backend }

func (s engineSender) send(to uint64, payload []byte) error {
	addr, ok := s.b.member(to)
	if !ok {
		return fmt.Errorf("no member %d", to)
	}
	s.b.mu.RLock()
	bc := s.b.broadcaster
	s.b.mu.RUnlock()
	if bc == nil {
		return errNoPeer
	}
	p, ok := bc.FindPeers([]common.Address{addr})[addr]
	if !ok {
		return errNoPeer
	}
	return p.Send(raftMsg, payload)
}
