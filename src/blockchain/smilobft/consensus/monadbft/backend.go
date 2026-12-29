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

package monadbft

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
	"go-smilo/src/blockchain/smilobft/consensus/hotstuff/blscert"
	"go-smilo/src/blockchain/smilobft/consensus/jevid"
	"go-smilo/src/blockchain/smilobft/consensus/jvals"
	"go-smilo/src/blockchain/smilobft/consensus/misc"
	"go-smilo/src/blockchain/smilobft/consensus/misc/eip1559"
	"go-smilo/src/blockchain/smilobft/consensus/monadcert"
	"go-smilo/src/blockchain/smilobft/consensus/safetyfile"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
	"go-smilo/src/blockchain/smilobft/trie"
)

const (
	// DefaultBlockPeriod is the least number of seconds between two blocks.
	DefaultBlockPeriod = 1
	// DefaultRoundTimeout is the time a round may take on top of the block period, in milliseconds.
	DefaultRoundTimeout = 2000
	// monadMsg is the message code of the engine (as the other engines have it).
	monadMsg = 0x11
	// rejoinFile in the directory of the safety file lets a validator which lost it start (at its own risk).
	safetyFile = "monadbft-safety"
	rejoinFile = "monadbft-rejoin"
	// peerQueue is the number of messages which wait to be sent to one validator.
	peerQueue = 256
)

var (
	errUnknownBlock     = errors.New("unknown block")
	errInvalidExtra     = errors.New("invalid monadbft extra data")
	errInvalidMixDigest = errors.New("invalid mix digest")
	errInvalidDiff      = errors.New("invalid difficulty")
	errInvalidNonce     = errors.New("invalid nonce")
	errInvalidUncles    = errors.New("non empty uncle hash")
	errInvalidTimestamp = errors.New("invalid timestamp")
	errInvalidView      = errors.New("invalid view")
	errInvalidLeader    = errors.New("the block is not by the leader of its round")
	errNotStarted       = errors.New("the monadbft engine is not running")
	errNoPeer           = errors.New("the validator is not a peer")

	// ErrLostSafety is returned when the chain has blocks and the safety data of the validator is gone: it could vote
	// twice in a round it already voted in.
	ErrLostSafety = errors.New("monadbft: the chain has blocks, but the safety data of the validator (what it voted) is missing. " +
		"If the operator accepts the risk of voting twice (an old copy of \"monadbft-safety\" has the same risk), create the empty file \"monadbft-rejoin\" next to it and start again")

	defaultDifficulty = big.NewInt(1)
	nilUncleHash      = types.CalcUncleHash(nil)
	emptyNonce        = types.BlockNonce{}
)

// Backend is the MonadBFT engine of a node: consensus.Engine for the blockchain, the Backend of the core.
type Backend struct {
	// noFastRecovery is set by the tests which show what the backup QC and the QC of tip votes are for (fastrecovery.go): nothing sets it in a node
	noFastRecovery bool
	config         *params.MonadBFTConfig
	period         uint64
	timeout        time.Duration
	key            *ecdsa.PrivateKey
	address        common.Address
	index          int // the place of this node in the validators, -1 if it is not one
	db             ethdb.Database
	dir            string // the directory of the safety file, "" keeps the data in memory
	logger         log.Logger
	// evidence is what the core found of validators which signed two things where one is allowed or signed a proposal which does not
	// hold (evidence.go); nil without a database.
	evidence *jevid.Store
	// chainID and blsKey are the chain id and the BLS key of the node, which a chain with "bls-keys" needs (WithBLS).
	chainID *big.Int
	blsKey  blst.SecretKey
	// the certifier of the chain, made once for the genesis (cmu guards it)
	cmu     sync.Mutex
	certs   *monadcert.Certifier
	certsOf common.Hash
	counter *monadcert.Certifier // the first window certifier: the windows of the node count their pairings in its counter
	// sets and wins are the validators which change by votes (dynamic.go): nil sets is a chain whose validators are the ones of the genesis
	sets *jvals.Sets
	// repCfg is the leader reputation of the genesis (nil: the rotation), rep its reader of the chain, made on first use; fixedID names
	// the list of a chain of fixed validators in the cache of the weights
	repCfg  *jvals.Reputation
	rep     *jvals.RepReader
	repOnce sync.Once
	fixedID common.Hash
	wins    *winCache
	host    Host // the host the core runs on, kept for a node which becomes a validator (tryJoin)

	mu          sync.RWMutex
	core        *Core
	started     bool
	chain       *core.BlockChain
	broadcaster consensus.Broadcaster
	// bmu guards peerFinder, the same broadcaster for the core, which asks for the peers with its lock held while Start holds mu
	bmu        sync.RWMutex
	peerFinder consensus.Broadcaster
	// qmu guards done and queues. The core sends while Start holds mu (it asks for the block of its high QC when the chain is behind
	// what the validator signed), so enqueue cannot take mu.
	qmu      sync.Mutex
	queues   map[common.Address]chan []byte
	done     chan struct{}
	wg       sync.WaitGroup
	memState []byte
	stateMu  sync.Mutex
}

// New creates the engine. dir is the data directory of the safety file ("" keeps it in memory: tests). It refuses a
// validator which has blocks and lost its safety data.
func New(config *params.MonadBFTConfig, key *ecdsa.PrivateKey, db ethdb.Database, dir string, options ...Option) (*Backend, error) {
	if err := config.Check(); err != nil {
		return nil, err
	}
	b := &Backend{
		config: config, period: config.BlockPeriod, key: key, address: crypto.PubkeyToAddress(key.PublicKey), index: -1, db: db, dir: dir,
		logger: log.New("engine", "monadbft"), timeout: time.Duration(config.RoundTimeout) * time.Millisecond,
	}
	if b.period == 0 {
		b.period = DefaultBlockPeriod
	}
	if b.timeout == 0 {
		b.timeout = DefaultRoundTimeout * time.Millisecond
	}
	for _, o := range options {
		o(b)
	}
	if db != nil {
		b.evidence = jevid.NewStore(db, []byte("monadbft-evidence"), b.logger)
	}
	if len(config.BLSKeys) > 0 {
		if b.chainID == nil {
			return nil, errors.New("monadbft: a chain with bls-keys needs the chain id and the BLS key of the node")
		}
		// the keys and their proofs are checked before anything starts: a node which would refuse every certificate of its own
		// chain says so at once and does not run
		for _, v := range config.Validators {
			k := config.BLSKeys[v]
			if _, err := blscert.CheckKey(b.chainID, v, k.Key, k.Proof); err != nil {
				return nil, fmt.Errorf("monadbft: bls-keys, %s: %w", v.Hex(), err)
			}
		}
	}
	b.sets = newSets(config, b.chainID)
	if b.repCfg = jvals.ReputationOf(config.LeaderReputation); b.repCfg != nil {
		b.fixedID = windowID([]jvals.List{{Addrs: config.Validators}})
	}
	b.wins = newWinCache()
	for i, v := range config.Validators {
		if v == b.address {
			b.index = i
		}
	}
	if b.index >= 0 && dir != "" && db != nil {
		if err := checkSafety(db, dir, b.address); err != nil {
			return nil, err
		}
	}
	return b, nil
}

// Option is a setting of the engine which is not in the chain config of the engine.
type Option func(*Backend)

// WithBLS gives the chain id and the BLS key of the node, which a chain with "bls-keys" needs.
func WithBLS(chainID *big.Int, key blst.SecretKey) Option {
	return func(b *Backend) { b.chainID, b.blsKey = chainID, key }
}

// certifier makes and checks the certificates of the chain with this genesis (consensus/monadcert): the keys of the genesis are checked
// once, with their proofs, and the result is kept. It is nil for a chain without "bls-keys": the form with signatures.
func (b *Backend) certifier(genesis common.Hash) (*monadcert.Certifier, error) {
	if len(b.config.BLSKeys) == 0 {
		return nil, nil
	}
	b.cmu.Lock()
	defer b.cmu.Unlock()
	if b.certs != nil && b.certsOf == genesis {
		return b.certs, nil
	}
	c, err := monadcert.New(b.config.Validators, genesis, b.chainID, b.config.BLSKeys, b.address, b.blsKey)
	if err != nil {
		return nil, fmt.Errorf("monadbft: %w", err)
	}
	b.certs, b.certsOf = c, genesis
	return c, nil
}

// monadChain is what the certificates of the chain with this genesis are checked against.
func (b *Backend) monadChain(genesis common.Hash) (types.MonadChain, error) {
	mc := types.MonadChain{Validators: b.config.Validators, Genesis: genesis}
	certs, err := b.certifier(genesis)
	if err != nil {
		return mc, err
	}
	if certs != nil { // not a typed nil in the interface: the chain without BLS keys has the zero value
		mc.Certs = certs
	}
	return mc, nil
}

// ownerOf is whose safety data the file of this node holds: the chain of the database and the key of the validator. A
// file of another chain or key is not the safety data of this validator.
func ownerOf(db ethdb.Database, address common.Address) safetyfile.Owner {
	owner := safetyfile.Owner{Validator: address}
	if db != nil {
		owner.Genesis = rawdb.ReadCanonicalHash(db, 0)
	}
	return owner
}

func checkSafety(db ethdb.Database, dir string, address common.Address) error {
	hash := rawdb.ReadHeadBlockHash(db)
	if hash == (common.Hash{}) {
		return nil
	}
	if number, ok := rawdb.ReadHeaderNumber(db, hash); !ok || number == 0 {
		return nil
	}
	if content, err := os.ReadFile(filepath.Join(dir, safetyFile)); err == nil && len(content) > 0 {
		if _, ours := safetyfile.Unwrap(ownerOf(db, address), content); ours {
			return nil
		}
	}
	if _, err := os.Stat(filepath.Join(dir, rejoinFile)); err == nil {
		return nil
	}
	return ErrLostSafety
}

// Address is the address of the key of the node.
func (b *Backend) Address() common.Address { return b.address }

// ---------------------------------------------------------------------------------------------------------------------
// consensus.Engine

// Author is the proposer of the block: the coinbase.
func (b *Backend) Author(header *types.Header) (common.Address, error) { return header.Coinbase, nil }

// VerifyHeader checks the rules of the header. There is no check of the clock: whether a block is valid must not
// depend on when it is looked at.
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
	if header.Nonce != emptyNonce {
		return errInvalidNonce
	}
	if header.MixDigest != types.MonadDigest {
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
	extra, err := types.CanonicalMonadExtra(header)
	if err == nil && b.sets == nil && extra.HasVoteFields() {
		err = errInvalidExtra // a chain without validator votes has none of their fields
	}
	if err != nil || extra.QC == nil {
		return errInvalidExtra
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
	// the QC: of the parent, valid, of a view which is not below the one the parent was made in (it can be above: the proposal of
	// the parent again, or a QC made of tip votes); the block was made in a view after it (the paper's `p.view > block.qc.view`)
	genesis := chain.GetHeaderByNumber(0)
	if genesis == nil {
		return errUnknownBlock
	}
	mc, err := b.monadChain(genesis.Hash())
	if err != nil {
		return err
	}
	if b.sets != nil {
		// the QC of the header is judged by the window of its parent, which may be a header of this batch
		mc.Windows = chainWindows{resolver{b: b, chain: chain, genesis: genesis.Hash(), batch: parents, tip: header.ParentHash}}
	}
	var parentView uint64
	if number > 1 {
		pe, err := types.ExtractMonadExtra(parent)
		if err != nil {
			return err
		}
		parentView = pe.BlockView
	}
	if extra.QC.View < parentView || extra.BlockView <= extra.QC.View {
		return fmt.Errorf("%w: block view %d, QC view %d, parent view %d", errInvalidView, extra.BlockView, extra.QC.View, parentView)
	}
	if number == 1 && !extra.QC.IsGenesis(parent.Hash()) {
		return fmt.Errorf("%w: the first block needs the genesis QC", types.ErrInvalidMonadQC)
	}
	// the seal first (a recovery of a key, no more): a header which is not signed by its own coinbase costs nothing of the fold of the votes
	// below, which reads the headers back to the last checkpoint
	signer, err := types.MonadSigner(header)
	if err != nil {
		return err
	}
	if header.Coinbase != signer {
		return errInvalidLeader
	}
	leader := mc.Leader(extra.BlockView)
	if b.repCfg != nil && b.sets == nil {
		// a leader reputation: the leader is read from the ancestors of the parent (a header which is missing is no verdict)
		var ok bool
		if leader, ok = b.repLeader(chain, parent, b.fixedID, b.config.Validators, extra.BlockView, parents); !ok {
			return consensus.ErrUnknownAncestor
		}
	}
	if b.sets != nil {
		if err := b.verifyVotes(chain, header, parent, parents, genesis.Hash(), extra); err != nil {
			return err
		}
		if b.repCfg != nil {
			// verifyVotes judged the coinbase against the leader of the view (the list after the parent with the QC view, and the reputation)
			leader = signer
		} else if leader, err = mc.LeaderAfter(extra.BlockView, header.ParentHash, extra.QC.View); err != nil {
			return mapUnknown(err)
		}
	}
	if signer != leader {
		return errInvalidLeader
	}
	// the QC last: with BLS keys it costs a pairing, the checks above cost none
	return mapUnknown(mc.VerifyHeaderQC(header))
}

// mapUnknown turns a certificate whose block this node does not have into an unknown ancestor: it says nothing of the header, which is
// taken again when the block is there.
func mapUnknown(err error) error {
	if errors.Is(err, types.ErrMonadBlockUnknown) {
		return consensus.ErrUnknownAncestor
	}
	return err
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

// VerifySeal checks the seal of the proposer (the rest is in the header rules).
func (b *Backend) VerifySeal(headerChain consensus.ChainHeaderReader, header *types.Header) error {
	if header.Number == nil || header.Number.Sign() == 0 {
		return errUnknownBlock
	}
	signer, err := types.MonadSigner(header)
	if err != nil {
		return err
	}
	if signer != header.Coinbase {
		return errInvalidLeader
	}
	return nil
}

// Prepare initialises the fields of a header which the state of the block depends on: they are final here, the round,
// the QC, the TC and the seal are put in the extra data by Seal (they are not in the state).
func (b *Backend) Prepare(headerChain consensus.ChainHeaderReader, header *types.Header) error {
	number := header.Number.Uint64()
	parent := headerChain.GetHeader(header.ParentHash, number-1)
	if parent == nil {
		return consensus.ErrUnknownAncestor
	}
	header.Coinbase = b.address
	header.Nonce = emptyNonce
	header.MixDigest = types.MonadDigest
	header.Difficulty = defaultDifficulty
	header.Extra = make([]byte, types.BFTExtraVanity)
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

// SealHash is the hash the seal of a block is over.
func (b *Backend) SealHash(header *types.Header) common.Hash {
	h, err := types.MonadSealHash(header)
	if err != nil {
		return common.Hash{}
	}
	return h
}

// CalcDifficulty: every block has difficulty 1, as for the other engines (the sync of the node assumes it). The head is not
// chosen by the total difficulty: the engine owns it, and puts it back on the block of the highest QC.
func (b *Backend) CalcDifficulty(headerChain consensus.ChainHeaderReader, time uint64, parent *types.Header) *big.Int {
	return defaultDifficulty
}

// Seal waits on every validator (the miner builds again only when the head moves). The leader of a view which needs a block (the core
// says on which QC it must be) makes the proposal of the block it has: the view, the QC and the seal go into the header, and the
// core takes it as the others do. It never returns a block: the blocks are put in the chain by the core.
func (b *Backend) Seal(chain consensus.ChainReader, block *types.Block, stop <-chan struct{}) (*types.Block, error) {
	b.mu.RLock()
	c := b.core
	b.mu.RUnlock()
	if c == nil {
		return nil, errNotStarted
	}
	var last uint64
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		snap := c.Snapshot()
		changed := c.Changed()
		if n := snap.Need; n != nil && snap.Leader == b.address && n.View > last && n.QC.BlockHash == block.ParentHash() {
			if delay := time.Until(time.Unix(int64(block.Time()), 0)); delay > 0 {
				select {
				case <-time.After(delay):
				case <-stop:
					return nil, nil
				}
				continue // the view may have changed while waiting
			}
			signed, err := b.proposal(block, n)
			if err != nil {
				b.logger.Error("A proposal could not be made", "err", err)
			} else if err := c.Propose(signed); err != nil {
				b.logger.Debug("Proposal not taken", "err", err)
			}
			last = n.View
		}
		select {
		case <-stop:
			return nil, nil
		case <-changed:
		case <-tick.C:
		}
	}
}

// proposal puts the view, the QC and the seal into the header of the block (the TC and the NEC travel with the proposal).
func (b *Backend) proposal(block *types.Block, n *Need) (*types.Block, error) {
	header := block.Header()
	vote, key, proof, cp := b.votesOf(header.ParentHash, n.QC.View)
	if err := types.SetMonadExtra(header, &types.MonadExtra{BlockView: n.View, QC: n.QC, Vote: vote, Key: key, Proof: proof, Checkpoint: cp}); err != nil {
		return nil, err
	}
	hash, err := types.MonadSealHash(header)
	if err != nil {
		return nil, err
	}
	sig, err := crypto.Sign(hash.Bytes(), b.key)
	if err != nil {
		return nil, err
	}
	extra, _ := types.CanonicalMonadExtra(header)
	extra.Seal = sig
	if err := types.SetMonadExtra(header, extra); err != nil {
		return nil, err
	}
	return block.WithSeal(header), nil
}

// APIs returns the RPC API of the engine.
func (b *Backend) APIs(headerChain consensus.ChainHeaderReader) []rpc.API {
	return []rpc.API{{Namespace: "monadbft", Version: "1.0", Service: &API{b: b}, Public: true}}
}

// ProtocolOld implements consensus.BFT: the name and the message codes of the eth protocol the engine runs over.
func (b *Backend) ProtocolOld() consensus.Protocol { return consensus.MonadBFTProtocol }

// SyncSlack implements consensus.SyncSlack: a peer which is ahead by up to three blocks is in step (the head is the block of
// the highest QC, which a validator learns of a little before or after another, and the 2-chain rule leaves two blocks
// uncommitted).
func (b *Backend) SyncSlack() uint64 { return 3 }

// CertifiedByChild implements consensus.CertifiedByChild: a node which is not a validator of the network takes a block as its head
// when the header of a child certifies it, not before (#302).
func (b *Backend) CertifiedByChild() bool {
	if b.sets == nil {
		return b.index < 0
	}
	b.mu.RLock()
	bc := b.chain
	b.mu.RUnlock()
	if bc == nil {
		return true
	}
	head := bc.CurrentBlock()
	return head == nil || !b.memberOf(head.Hash())
}

// Close implements consensus.Engine.
func (b *Backend) Close() error { return b.Stop() }

// ---------------------------------------------------------------------------------------------------------------------
// consensus.BFT

// Start implements consensus.BFT: the core is started on the safety data of the validator.
func (b *Backend) Start(_ context.Context, chain consensus.ChainReader, currentBlock func() *types.Block, hasBadBlock func(hash common.Hash) bool) error {
	bc, ok := chain.(*core.BlockChain)
	if !ok {
		return errors.New("monadbft: the chain is not a blockchain")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.started {
		return errors.New("the monadbft engine is already started")
	}
	b.chain = bc
	var host Host = &chainBackend{b}
	if b.sets != nil {
		host = &dynChain{chainBackend{b}, dynWindows{b}}
	}
	return b.startWith(currentBlock(), host)
}

// startWith starts the core with the head of the chain and the host it runs on. Call with the lock.
func (b *Backend) startWith(head *types.Block, host Host) error {
	b.started = true
	b.host = host
	return b.begin(head, host)
}

// begin starts the core when this node is a validator of the chain at the head. A node which is not one follows the chain, and begins
// when a list which has it is the head's (tryJoin). Call with the lock.
func (b *Backend) begin(head *types.Block, host Host) error {
	if !b.memberAt(head) {
		b.logger.Warn("This node is not a validator of the MonadBFT network: it follows the chain, and does not take part")
		return nil
	}
	b.qmu.Lock()
	b.done = make(chan struct{})
	b.queues = map[common.Address]chan []byte{}
	b.qmu.Unlock()
	cfg := Config{BlockPeriod: time.Duration(b.period) * time.Second, RoundTimeout: b.timeout, Relay: b.config.Relay, Evidence: b.evidence}
	if len(b.config.BLSKeys) > 0 {
		var certs *monadcert.Certifier
		var err error
		if b.sets != nil {
			// the window of the head, for the key of a validator which was voted in
			certs = host.(Windows).Head().Certs
		} else {
			certs, err = b.certifier(host.Genesis())
		}
		if err == nil && !certs.CanSign() {
			err = errNoBLSKey
		}
		if err != nil {
			// the key of the node is not the one registered for the validator: it could not sign a vote which counts. It does not take
			// part, and says so.
			b.logger.Error("MonadBFT: this validator does not take part", "err", err)
			b.qmu.Lock()
			close(b.done)
			b.done = nil
			b.qmu.Unlock()
			return nil
		}
		cfg.Certs = certs
	}
	c := NewCore(host, cfg)
	c.noFastRecovery = b.noFastRecovery
	if err := c.Start(head); err != nil {
		// not an error of Start: the miner panics on one. The validator does not take part, and says so.
		b.logger.Error("MonadBFT: the core cannot start, this validator does not take part", "err", err)
		b.qmu.Lock()
		close(b.done)
		b.done = nil
		b.qmu.Unlock()
		return nil
	}
	b.core = c
	return nil
}

// Stop implements consensus.BFT: messages are dropped until Start again.
func (b *Backend) Stop() error {
	b.mu.Lock()
	c := b.core
	b.core, b.started = nil, false
	b.mu.Unlock()
	b.qmu.Lock()
	done := b.done
	b.done = nil
	b.qmu.Unlock()
	if c != nil {
		c.Stop()
	}
	if done != nil {
		close(done)
		b.wg.Wait()
	}
	if b.evidence != nil {
		b.evidence.Close()
	}
	return nil
}

// ---------------------------------------------------------------------------------------------------------------------
// the Host of the core

type chainBackend struct{ b *Backend }

func (c *chainBackend) Address() common.Address      { return c.b.address }
func (c *chainBackend) Validators() []common.Address { return c.b.targets() }
func (c *chainBackend) Genesis() common.Hash         { return c.b.chain.Genesis().Hash() }
func (c *chainBackend) Sign(hash common.Hash) ([]byte, error) {
	return crypto.Sign(hash.Bytes(), c.b.key)
}
func (c *chainBackend) GetBlock(hash common.Hash) *types.Block { return c.b.chain.GetBlockByHash(hash) }

// StoreBlock executes the block and keeps it, without making it the head. A block which is there with its state is not done again.
func (c *chainBackend) StoreBlock(blk *types.Block) error {
	if c.b.chain.HasBlockAndState(blk.Hash(), blk.NumberU64()) {
		return nil
	}
	err := c.b.chain.InsertBlockWithoutSetHead(blk)
	if errors.Is(err, core.ErrKnownBlock) {
		return nil
	}
	return err
}

// SetHead makes the block the head, unless it is.
func (c *chainBackend) SetHead(blk *types.Block) error {
	if c.b.chain.CurrentBlock().Hash() == blk.Hash() {
		return nil
	}
	if fin := c.b.chain.CurrentFinalBlock(); fin != nil && !c.b.descends(blk, fin) {
		return errors.New("the block does not descend from the finalized block")
	}
	_, err := c.b.chain.SetCanonical(blk)
	return err
}

func (c *chainBackend) FinalizedNumber() uint64 {
	if fin := c.b.chain.CurrentFinalBlock(); fin != nil {
		return fin.Number.Uint64()
	}
	return 0
}

func (c *chainBackend) Safe(blk *types.Block) { c.b.chain.SetSafe(blk.Header()) }

func (c *chainBackend) Finalize(blk *types.Block) { c.b.chain.SetFinalized(blk.Header()) }

func (c *chainBackend) Save(data []byte) error {
	if c.b.dir == "" {
		c.b.stateMu.Lock()
		c.b.memState = append([]byte{}, data...)
		c.b.stateMu.Unlock()
		return nil
	}
	if err := safetyfile.Write(filepath.Join(c.b.dir, safetyFile), safetyfile.Wrap(ownerOf(c.b.db, c.b.address), data)); err != nil {
		return err
	}
	// the file which let this validator start without safety data works once: the data is there again
	if err := os.Remove(filepath.Join(c.b.dir, rejoinFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func (c *chainBackend) Load() ([]byte, error) {
	if c.b.dir == "" {
		c.b.stateMu.Lock()
		defer c.b.stateMu.Unlock()
		return c.b.memState, nil
	}
	content, err := safetyfile.Read(filepath.Join(c.b.dir, safetyFile))
	if err != nil || content == nil {
		return nil, err
	}
	data, ours := safetyfile.Unwrap(ownerOf(c.b.db, c.b.address), content)
	if !ours {
		return nil, nil // of another chain or key: New let the validator start, so it has signed nothing here
	}
	return data, nil
}

// Send and Broadcast put the payload in the queue of the validator: the wire can block, and the core must not.
func (c *chainBackend) Send(to common.Address, payload []byte) error {
	return c.b.enqueue(to, payload)
}

func (c *chainBackend) Broadcast(payload []byte) error {
	for _, v := range c.b.targets() {
		if v != c.b.address {
			_ = c.b.enqueue(v, payload)
		}
	}
	return nil
}

// IsPeer implements Host: the validator is a peer of this node (it runs the capability of the engine).
func (c *chainBackend) IsPeer(to common.Address) bool {
	return len(c.b.findPeers([]common.Address{to})) > 0
}

// Forward implements Host: the payload goes to the validators which are peers, except the ones named.
func (c *chainBackend) Forward(payload []byte, except ...common.Address) error {
	skip := map[common.Address]bool{c.b.address: true}
	for _, a := range except {
		skip[a] = true
	}
	var targets []common.Address
	for _, v := range c.b.targets() {
		if !skip[v] {
			targets = append(targets, v)
		}
	}
	for to := range c.b.findPeers(targets) {
		_ = c.b.enqueue(to, payload)
	}
	return nil
}

// findPeers are the peers among the validators, without the lock of Start.
func (b *Backend) findPeers(targets []common.Address) map[common.Address]consensus.Peer {
	b.bmu.RLock()
	bc := b.peerFinder
	b.bmu.RUnlock()
	if bc == nil || len(targets) == 0 {
		return nil
	}
	return bc.FindPeers(targets)
}

func (b *Backend) enqueue(to common.Address, payload []byte) error {
	b.qmu.Lock()
	if b.done == nil {
		b.qmu.Unlock()
		return errNotStarted
	}
	q, ok := b.queues[to]
	if !ok {
		q = make(chan []byte, peerQueue)
		b.queues[to] = q
		b.wg.Add(1)
		go b.sendLoop(to, q, b.done)
	}
	b.qmu.Unlock()
	select {
	case q <- payload:
		return nil
	default:
		return errors.New("the queue of the validator is full")
	}
}

func (b *Backend) sendLoop(to common.Address, q chan []byte, done chan struct{}) {
	defer b.wg.Done()
	for {
		select {
		case <-done:
			return
		case payload := <-q:
			b.mu.RLock()
			bc := b.broadcaster
			b.mu.RUnlock()
			if bc == nil {
				continue
			}
			if p, ok := bc.FindPeers([]common.Address{to})[to]; ok {
				if err := p.Send(monadMsg, payload); err != nil {
					b.logger.Trace("Message not sent", "to", to, "err", err)
				}
			}
		}
	}
}

var _ = rlp.EncodeToBytes

// descends tells whether the block is the finalized block or has it as an ancestor.
func (b *Backend) descends(blk *types.Block, fin *types.Header) bool {
	n := fin.Number.Uint64()
	cur := blk.Header()
	for cur.Number.Uint64() > n {
		cur = b.chain.GetHeader(cur.ParentHash, cur.Number.Uint64()-1)
		if cur == nil {
			return false
		}
	}
	return cur.Number.Uint64() == n && cur.Hash() == fin.Hash()
}
