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

package fasthotstuff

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
	"go-smilo/src/blockchain/smilobft/consensus/jcert"
	"go-smilo/src/blockchain/smilobft/consensus/jevid"
	"go-smilo/src/blockchain/smilobft/consensus/jvals"
	"go-smilo/src/blockchain/smilobft/consensus/misc"
	"go-smilo/src/blockchain/smilobft/consensus/misc/eip1559"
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
	// fasthotstuffMsg is the message code of the engine (as the other engines have it).
	fasthotstuffMsg = 0x11
	// rejoinFile in the directory of the safety file lets a validator which lost it start (at its own risk).
	safetyFile = "fasthotstuff-safety"
	rejoinFile = "fasthotstuff-rejoin"
	// peerQueue is the number of messages which wait to be sent to one validator.
	peerQueue = 256
)

var (
	errUnknownBlock     = errors.New("unknown block")
	errInvalidExtra     = errors.New("invalid fasthotstuff extra data")
	errInvalidMixDigest = errors.New("invalid mix digest")
	errInvalidDiff      = errors.New("invalid difficulty")
	errInvalidNonce     = errors.New("invalid nonce")
	errInvalidUncles    = errors.New("non empty uncle hash")
	errInvalidTimestamp = errors.New("invalid timestamp")
	errInvalidRound     = errors.New("invalid round")
	errInvalidLeader    = errors.New("the block is not by the leader of its round")
	errNotStarted       = errors.New("the fasthotstuff engine is not running")
	errNoPeer           = errors.New("the validator is not a peer")

	// ErrLostSafety is returned when the chain has blocks and the safety data of the validator is gone: it could vote
	// twice in a round it already voted in.
	ErrLostSafety = errors.New("fasthotstuff: the chain has blocks, but the safety data of the validator (what it voted) is missing. " +
		"If the operator accepts the risk of voting twice (an old copy of \"fasthotstuff-safety\" has the same risk), create the empty file \"fasthotstuff-rejoin\" next to it and start again")

	defaultDifficulty = big.NewInt(1)
	nilUncleHash      = types.CalcUncleHash(nil)
	emptyNonce        = types.BlockNonce{}
)

// Backend is the FastHotStuff engine of a node: consensus.Engine for the blockchain, the Backend of the core.
type Backend struct {
	config  *params.FastHotStuffConfig
	period  uint64
	timeout time.Duration
	key     *ecdsa.PrivateKey
	address common.Address
	index   int // the place of this node in the validators, -1 if it is not one
	// evidence is what the core found of validators which signed two things where one is allowed or sealed a block whose proof does not
	// hold, nil without a database
	evidence *jevid.Store
	db       ethdb.Database
	dir      string // the directory of the safety file, "" keeps the data in memory
	logger   log.Logger

	mu      sync.RWMutex
	core    *Core
	started bool
	host    Host // the host of the core, kept for a node which becomes a validator later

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

	// the chain id and the BLS key of the node, which a chain with "bls-keys" needs (WithBLS)
	chainID *big.Int
	blsKey  blst.SecretKey
	// certs makes and checks the BLS certificates of the chain (nil: the chain has signatures); it is made from the genesis hash
	// when it is first needed and kept
	cmu     sync.Mutex
	certs   *jcert.Certifier
	certsOf common.Hash
	// sets is the validator voting of the chain (consensus/jvals), nil when the validators are the ones of the genesis for good
	sets *jvals.Sets
	wins *winCache
	// repCfg is the leader reputation of the genesis (nil: the rotation), rep its reader of the chain, made on first use; fixedID names
	// the list of a chain of fixed validators in the cache of the weights
	repCfg  *jvals.Reputation
	rep     *jvals.RepReader
	repOnce sync.Once
	fixedID common.Hash
}

// New creates the engine. dir is the data directory of the safety file ("" keeps it in memory: tests). It refuses a
// validator which has blocks and lost its safety data.
func New(config *params.FastHotStuffConfig, key *ecdsa.PrivateKey, db ethdb.Database, dir string, options ...Option) (*Backend, error) {
	if err := config.Check(); err != nil {
		return nil, err
	}
	b := &Backend{
		config: config, period: config.BlockPeriod, key: key, address: crypto.PubkeyToAddress(key.PublicKey), index: -1, db: db, dir: dir,
		logger: log.New("engine", "fasthotstuff"), timeout: time.Duration(config.RoundTimeout) * time.Millisecond,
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
		b.evidence = jevid.NewStore(db, []byte("fasthotstuff-evidence"), b.logger)
	}
	if len(config.BLSKeys) > 0 {
		if b.chainID == nil {
			return nil, errors.New("fasthotstuff: a chain with bls-keys needs the chain id and the BLS key of the node")
		}
		// the keys and their proofs are checked before anything starts: a node which would refuse every certificate of its own
		// chain says so at once and does not run
		for _, v := range config.Validators {
			k := config.BLSKeys[v]
			if _, err := blscert.CheckKey(b.chainID, v, k.Key, k.Proof); err != nil {
				return nil, fmt.Errorf("fasthotstuff: bls-keys, %s: %w", v.Hex(), err)
			}
		}
	}
	b.wins = newWinCache()
	b.sets = newSets(config, b.chainID)
	if b.repCfg = jvals.ReputationOf(config.LeaderReputation); b.repCfg != nil {
		b.fixedID = windowID([]jvals.List{{Addrs: config.Validators}})
	}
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

// certifier makes and checks the certificates of the chain with this genesis (consensus/jcert), with the hashes of this engine: in
// the BLS form the keys of the genesis are checked once, with their proofs, and the result is kept. A chain without "bls-keys" has
// the form with signatures.
func (b *Backend) certifier(genesis common.Hash) (*jcert.Certifier, error) {
	b.cmu.Lock()
	defer b.cmu.Unlock()
	if b.certs != nil && b.certsOf == genesis {
		return b.certs, nil
	}
	c, err := jcert.New(b.config.Validators, genesis, "fasthotstuff", b.chainID, b.config.BLSKeys, b.address, b.blsKey)
	if err != nil {
		return nil, fmt.Errorf("fasthotstuff: %w", err)
	}
	c.UseHashes(jcert.FastHotStuffHashes)
	b.certs, b.certsOf = c, genesis
	return c, nil
}

// verifyQC checks a QC of a round above 0 in the form of the chain, against the validators of the certifier.
func verifyQC(certs *jcert.Certifier, qc *types.FastHotStuffQC) error {
	if qc == nil {
		return types.ErrInvalidFastHotStuffQC
	}
	if err := certs.VerifyQC(qc.AsJolteon()); err != nil {
		return fmt.Errorf("%w: %v", types.ErrInvalidFastHotStuffQC, err)
	}
	return nil
}

// verifyTCOnly is verifyTC without the check of the QC which the TC holds: with validators which change, the QC is checked against
// the window of its own block.
func verifyTCOnly(certs *jcert.Certifier, tc *types.FastHotStuffTC) error {
	if tc == nil {
		return types.ErrInvalidFastHotStuffTC
	}
	if err := certs.VerifyTCOnly(tc.AsJolteon()); err != nil {
		return fmt.Errorf("%w: %v", types.ErrInvalidFastHotStuffTC, err)
	}
	return nil
}

// verifyTC checks a TC, and the QC which it holds, in the form of the chain, against the validators of the certifier.
func verifyTC(certs *jcert.Certifier, tc *types.FastHotStuffTC) error {
	if tc == nil {
		return types.ErrInvalidFastHotStuffTC
	}
	if err := certs.VerifyTC(tc.AsJolteon()); err != nil {
		return fmt.Errorf("%w: %v", types.ErrInvalidFastHotStuffTC, err)
	}
	return nil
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

func (b *Backend) isValidator(a common.Address) bool {
	for _, v := range b.config.Validators {
		if v == a {
			return true
		}
	}
	return false
}

// Address is the address of the key of the node.
func (b *Backend) Address() common.Address { return b.address }

// ---------------------------------------------------------------------------------------------------------------------
// consensus.Engine

// Author is the proposer of the block: the coinbase.
func (b *Backend) Author(header *types.Header) (common.Address, error) { return header.Coinbase, nil }

// parentRound is the round of the block with the header: 0 for the genesis.
func parentRound(h *types.Header) (uint64, error) {
	if h.Number.Sign() == 0 {
		return 0, nil
	}
	e, err := types.ExtractFastHotStuffExtra(h)
	if err != nil {
		return 0, err
	}
	return e.Round, nil
}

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
	if header.MixDigest != types.FastHotStuffDigest {
		return errInvalidMixDigest
	}
	if header.UncleHash != nilUncleHash {
		return errInvalidUncles
	}
	number := header.Number.Uint64()
	if number == 0 {
		return nil
	}
	// the seal hash is made from the decoded fields: a second encoding of one extra would be a second header (a second hash) for one
	// signature, and the votes for the block would split
	extra, err := types.CanonicalFastHotStuffExtra(header)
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
	pr, err := parentRound(parent)
	if err != nil {
		return err
	}
	if extra.Round <= pr {
		return errInvalidRound
	}
	// the QC of the parent
	genesisHeader := chain.GetHeaderByNumber(0)
	if genesisHeader == nil {
		return errUnknownBlock
	}
	certs, err := b.certifier(genesisHeader.Hash())
	if err != nil {
		return err
	}
	qc, vals := extra.QC, b.config.Validators
	if qc.Hash != header.ParentHash || qc.Round != pr {
		return fmt.Errorf("%w: the QC is not the parent's", types.ErrInvalidFastHotStuffQC)
	}
	if number == 1 {
		if !qc.IsGenesis(parent.Hash()) {
			return fmt.Errorf("%w: the first block needs the genesis QC", types.ErrInvalidFastHotStuffQC)
		}
	} else if b.sets == nil {
		if err := verifyQC(certs, qc); err != nil {
			return err
		}
	}
	// the round: the one after the QC, or the one after the TC, with a QC as high as the ones the TC has seen
	if extra.TC == nil {
		if extra.Round != qc.Round+1 {
			return fmt.Errorf("%w: round %d after the QC of round %d, and no TC", errInvalidRound, extra.Round, qc.Round)
		}
	} else {
		if b.sets == nil {
			if err := verifyTC(certs, extra.TC); err != nil {
				return err
			}
		}
		if extra.Round != extra.TC.Round+1 || qc.Round < extra.TC.MaxHighQCRound() {
			return fmt.Errorf("%w: round %d with the TC of round %d and the QC of round %d", errInvalidRound, extra.Round, extra.TC.Round, qc.Round)
		}
	}
	if header.Difficulty == nil || header.Difficulty.Cmp(defaultDifficulty) != 0 {
		return errInvalidDiff
	}
	leader := header.Coinbase
	if b.sets == nil {
		if b.repCfg != nil {
			var ok bool
			if leader, ok = b.repLeader(chain, parent, b.fixedID, vals, extra.Round, parents); !ok {
				return consensus.ErrUnknownAncestor // a header of the window is not there: no verdict, the header is taken again
			}
		} else {
			leader = vals[extra.Round%uint64(len(vals))]
		}
		if header.Coinbase != leader {
			return errInvalidLeader
		}
	} else if err := b.verifyVotes(chain, header, parent, parents, genesisHeader.Hash(), extra, pr); err != nil {
		return err
	}
	signer, err := types.FastHotStuffSigner(header)
	if err != nil {
		return err
	}
	if signer != leader {
		return errInvalidLeader
	}
	return nil
}

var errEarlierHeader = errors.New("an earlier header of the batch does not pass")

// VerifyHeaders verifies a batch of headers.
func (b *Backend) VerifyHeaders(headerChain consensus.ChainHeaderReader, headers []*types.Header, seals []bool) (chan<- struct{}, <-chan error) {
	chain := consensus.ToChainReader(headerChain)
	abort := make(chan struct{})
	results := make(chan error, len(headers))
	go func() {
		var failed error
		for i, header := range headers {
			// the headers after one which does not pass are not checked: they would be checked on the state which that header says
			err := failed
			if err == nil {
				err = b.verifyHeader(chain, header, headers[:i])
				if err != nil {
					failed = fmt.Errorf("%w: %w", errEarlierHeader, err)
				}
			}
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
	signer, err := types.FastHotStuffSigner(header)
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
	header.MixDigest = types.FastHotStuffDigest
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
	h, err := types.FastHotStuffSealHash(header)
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

// Seal waits on every validator (the miner builds again only when the head moves). The leader of a round whose
// head is the block of the highest QC makes the proposal of the block it has: the round, the QC, the TC and the seal go
// into the header, and the core takes it as the others do. It never returns a block: the blocks are put in the chain by the core.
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
		changed := c.RoundChanged()
		if snap.Leader == b.address && snap.Round > last && !snap.Proposed && snap.QCHigh.Hash == block.ParentHash() &&
			(snap.TC == nil || snap.QCHigh.Round >= snap.TC.MaxHighQCRound()) {
			if delay := time.Until(time.Unix(int64(block.Time()), 0)); delay > 0 {
				select {
				case <-time.After(delay):
				case <-stop:
					return nil, nil
				}
				continue // the round may have changed while waiting
			}
			signed, err := b.proposal(block, snap)
			if err != nil {
				b.logger.Error("A proposal could not be made", "err", err)
			} else if err := c.Propose(signed); err != nil {
				b.logger.Debug("Proposal not taken", "err", err)
			}
			last = snap.Round
		}
		select {
		case <-stop:
			return nil, nil
		case <-changed:
		case <-tick.C:
		}
	}
}

// proposal puts the round, the QC, the TC and the seal into the header of the block.
func (b *Backend) proposal(block *types.Block, snap Snapshot) (*types.Block, error) {
	header := block.Header()
	extra := &types.FastHotStuffExtra{Round: snap.Round, QC: snap.QCHigh, TC: snap.TC}
	extra.Vote, extra.Key, extra.Proof, extra.Checkpoint = b.votesOf(block.ParentHash(), snap.Round)
	if err := types.SetFastHotStuffExtra(header, extra); err != nil {
		return nil, err
	}
	hash, err := types.FastHotStuffSealHash(header)
	if err != nil {
		return nil, err
	}
	sig, err := crypto.Sign(hash.Bytes(), b.key)
	if err != nil {
		return nil, err
	}
	extra, _ = types.ExtractFastHotStuffExtra(header)
	extra.Seal = sig
	if err := types.SetFastHotStuffExtra(header, extra); err != nil {
		return nil, err
	}
	return block.WithSeal(header), nil
}

// APIs returns the RPC API of the engine.
func (b *Backend) APIs(headerChain consensus.ChainHeaderReader) []rpc.API {
	return []rpc.API{{Namespace: "fasthotstuff", Version: "1.0", Service: &API{b: b}, Public: true}}
}

// ProtocolOld implements consensus.BFT: the name and the message codes of the eth protocol the engine runs over.
func (b *Backend) ProtocolOld() consensus.Protocol { return consensus.FastHotStuffProtocol }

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
		return errors.New("fasthotstuff: the chain is not a blockchain")
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.started {
		return errors.New("the fasthotstuff engine is already started")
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

// begin starts the core when this node is a validator of the chain at the head. A node which is not one follows the chain, and
// begins when a list which has it is the head's (tryJoin). Call with the lock.
func (b *Backend) begin(head *types.Block, host Host) error {
	if !b.memberAt(head) {
		b.logger.Warn("This node is not a validator of the FastHotStuff network: it follows the chain, and does not take part")
		return nil
	}
	b.qmu.Lock()
	b.done = make(chan struct{})
	b.queues = map[common.Address]chan []byte{}
	b.qmu.Unlock()
	var certs *jcert.Certifier
	var err error
	if b.sets != nil {
		certs = dynWindows{b}.Head().Certs
	} else {
		certs, err = b.certifier(host.Genesis())
	}
	if err != nil {
		// not an error of Start (the miner panics on one): the validator does not take part, and says so
		b.logger.Error("FastHotStuff: the certificates cannot be set up, this validator does not take part", "err", err)
		b.qmu.Lock()
		close(b.done)
		b.done = nil
		b.qmu.Unlock()
		return nil
	}
	if certs.BLS() && !certs.CanSign() {
		b.logger.Error("FastHotStuff: the BLS key of this node is not the one registered for its address: it signs nothing and does not take part", "address", b.address)
	}
	c := NewCore(host, Config{BlockPeriod: time.Duration(b.period) * time.Second, RoundTimeout: b.timeout, Relay: b.config.Relay, Certs: certs, Evidence: b.evidence})
	if err := c.Start(head); err != nil {
		// not an error of Start: the miner panics on one. The validator does not take part, and says so.
		b.logger.Error("FastHotStuff: the core cannot start, this validator does not take part", "err", err)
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
	_, err := c.b.chain.SetCanonical(blk)
	return err
}

func (c *chainBackend) FinalizedNumber() uint64 {
	if fin := c.b.chain.CurrentFinalBlock(); fin != nil {
		return fin.Number.Uint64()
	}
	return 0
}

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
				if err := p.Send(fasthotstuffMsg, payload); err != nil {
					b.logger.Trace("Message not sent", "to", to, "err", err)
				}
			}
		}
	}
}

var _ = rlp.EncodeToBytes
