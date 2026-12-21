// Copyright 2015 The go-ethereum Authors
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

package miner

import (
	"go-smilo/src/blockchain/smilobft/private"
	"go-smilo/src/blockchain/smilobft/consensus/misc"
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/big"
	"sync"
	"sync/atomic"
	"time"

	"go-smilo/src/blockchain/smilobft/cmn"

	mapset "github.com/deckarep/golang-set"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/event"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rlp"
	lru "github.com/hashicorp/golang-lru"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/trie"
	"github.com/holiman/uint256"
	"go-smilo/src/blockchain/smilobft/consensus/misc/eip4844"
	"go-smilo/src/blockchain/smilobft/core/txpool"
)

const (
	resultQueueSize  = 10
	miningLogAtDepth = 5

	// txChanSize is the size of channel listening to NewTxsEvent.
	// The number is referenced from the size of tx pool.
	txChanSize = 4096

	// chainHeadChanSize is the size of channel listening to ChainHeadEvent.
	chainHeadChanSize = 10

	// chainSideChanSize is the size of channel listening to ChainSideEvent.
	chainSideChanSize = 10
)

// Agent can register themself with the worker
type Agent interface {
	Work() chan<- *Work
	SetReturnCh(chan<- *Result)
	Stop()
	Start()
	GetHashRate() int64
}

// maxBlockTxBytes is the most the transactions of a block which the miner builds may take together. A BFT engine sends a
// proposed block in one message, which may be 10 MiB (eth.MaxMessageSize): no validator takes a larger one, and every leader
// after it would build the same from the same transactions. The value is go-ethereum's (MaxBlockSize of EIP-7934 less the
// margin for the header and the rest). It is a rule of building only: a larger block of another node is as valid as before.
const maxBlockTxBytes = 8<<20 - 1_000_000

// maxBlockReceiptBytes is the most the receipts of a block which the miner builds may take together. A node which syncs asks
// for the receipts of a block in one answer, which may be 10 MiB as any message: a block with more can not be synced past.
// With the gas limit of a Smilo chain the logs of one block could take over 20 MiB. A rule of building only.
const maxBlockReceiptBytes = 8<<20 - 1_000_000

var errReceiptsFull = errors.New("no room in the block for the receipt of the transaction")

// neverFitKept is the number of transactions which are remembered as too large for any block (their receipts).
const neverFitKept = 16384

// Work is the workers current environment and holds
// all of the current state information
type Work struct {
	config      *Config
	chainConfig *params.ChainConfig
	signer      types.Signer

	state     *state.StateDB // apply state changes here
	ancestors mapset.Set     // ancestor set (used for checking uncle parent validity)
	family    mapset.Set     // family set (used for checking uncle invalidity)
	uncles    mapset.Set     // uncle set
	tcount    int            // tx count in cycle
	gasPool   *core.GasPool  // available gas used to pack transactions

	Block           *types.Block           // the new block
	contractsConfig *types.ContractsConfig // the contracts config of the new block (Tendermint chains)

	header        *types.Header
	minGasPrice   *big.Int // the lowest gas price of the Autonity contract (zero if the chain has no such rule)
	txs           []*types.Transaction
	receipts      []*types.Receipt
	vaultReceipts []*types.Receipt

	sidecars []*types.BlobTxSidecar // the blobs of the blob transactions of the block (EIP-4844)
	blobs    int                    // the number of blobs of the block

	txBytes      common.StorageSize // the encoded size of the transactions of the block, without sidecars
	receiptBytes uint64             // the encoded size of the receipts of the block
	discardedGas uint64             // the gas of the executions of this block which were thrown away for their receipts
	neverFit     *lru.Cache         // hashes of transactions whose receipt no block takes (of the worker, may be nil)

	vaultDown bool // the vault could not be asked: the block takes no private transaction

	createdAt time.Time

	// Leave this publicState named state, add privateState which most code paths can just ignore
	privateState *state.StateDB
}

type Result struct {
	Work  *Work
	Block *types.Block
}

// worker is the main object which takes care of applying messages to the new state
type worker struct {
	config      *Config
	chainConfig *params.ChainConfig
	engine      consensus.Engine

	// Feeds
	pendingLogsFeed event.Feed

	mu sync.Mutex

	gasFloor uint64
	gasCeil  uint64

	// update loop
	mux          *cmn.TypeMux
	txsCh        chan core.NewTxsEvent
	txsSub       event.Subscription
	chainHeadCh  chan core.ChainHeadEvent
	chainHeadSub event.Subscription
	chainSideCh  chan core.ChainSideEvent
	chainSideSub event.Subscription
	wg           sync.WaitGroup

	agents map[Agent]struct{}
	recv   chan *Result

	exitCh    chan struct{} // closed to end the result loop
	updateDone chan struct{} // closed when the update loop has returned (nil if it was never started)
	closeOnce sync.Once

	resubmitIntervalCh chan time.Duration

	eth     Backend
	chain   *core.BlockChain
	proc    core.Validator
	chainDb ethdb.Database

	coinbase common.Address
	extra    []byte

	neverFit *lru.Cache // transactions whose receipt no block takes, see Work

	currentMu sync.Mutex
	current   *Work

	snapshotMu       sync.RWMutex
	snapshotBlock    *types.Block
	snapshotReceipts types.Receipts
	snapshotState    *state.StateDB

	uncleMu        sync.Mutex
	possibleUncles map[common.Hash]*types.Block

	unconfirmed *unconfirmedBlocks // set of locally mined blocks pending canonicalness confirmations

	// atomic status counters
	mining int32
	atWork int32

	minBlocksEmptyMining *big.Int // Min Blocks to mine before Stop Mining Empty Blocks

	tipMu sync.RWMutex
	tip   *uint256.Int // Minimum tip needed for a non-local transaction to be included (nil: no minimum)
}

func newWorker(config *Config, chainConfig *params.ChainConfig, engine consensus.Engine, coinbase common.Address, eth Backend, mux *cmn.TypeMux, minBlocksEmptyMining *big.Int) *worker {
	worker := &worker{
		config:               config,
		chainConfig:          chainConfig,
		engine:               engine,
		eth:                  eth,
		mux:                  mux,
		txsCh:                make(chan core.NewTxsEvent, txChanSize),
		chainHeadCh:          make(chan core.ChainHeadEvent, chainHeadChanSize),
		chainSideCh:          make(chan core.ChainSideEvent, chainSideChanSize),
		chainDb:              eth.ChainDb(),
		recv:                 make(chan *Result, resultQueueSize),
		exitCh:               make(chan struct{}),
		chain:                eth.BlockChain(),
		proc:                 eth.BlockChain().Validator(),
		possibleUncles:       make(map[common.Hash]*types.Block),
		coinbase:             coinbase,
		agents:               make(map[Agent]struct{}),
		unconfirmed:          newUnconfirmedBlocks(eth.BlockChain(), miningLogAtDepth),
		minBlocksEmptyMining: minBlocksEmptyMining,
		resubmitIntervalCh:   make(chan time.Duration),
	}
	worker.neverFit, _ = lru.New(neverFitKept)
	if config != nil && config.GasPrice != nil {
		tip, overflow := uint256.FromBig(config.GasPrice)
		if overflow {
			tip = new(uint256.Int).SetAllOne()
		}
		worker.tip = tip
	}

	if _, ok := engine.(consensus.BFT); ok || !chainConfig.IsSmilo || chainConfig.Clique != nil {
		log.Debug("$$$ Will start BFT miner.worker")
		// Subscribe TxPreEvent for tx pool
		worker.txsSub = eth.TxPool().SubscribeTransactions(worker.txsCh, true)
		// Subscribe events for blockchain
		worker.chainHeadSub = eth.BlockChain().SubscribeChainHeadEvent(worker.chainHeadCh)
		worker.chainSideSub = eth.BlockChain().SubscribeChainSideEvent(worker.chainSideCh)
		worker.updateDone = make(chan struct{})
		go worker.update()

		go worker.wait()
		worker.commitNewWork(time.Now().Unix())
	} else {
		//panic("$$$ Could not commitNewWork non BFT Consensus Engine")
		log.Warn("$$$ Could not commitNewWork non BFT Consensus Engine")
	}
	return worker
}

func (self *worker) setEtherbase(addr common.Address) {
	self.mu.Lock()
	defer self.mu.Unlock()
	self.coinbase = addr
}

func (self *worker) setGasCeil(ceil uint64) {
	self.mu.Lock()
	defer self.mu.Unlock()
	self.config.GasCeil = ceil
}

// setRecommitInterval updates the interval for miner sealing work recommitting.
func (self *worker) setRecommitInterval(interval time.Duration) {
	self.resubmitIntervalCh <- interval
}

// setGasTip sets the minimum miner tip needed to include a non-local transaction.
func (self *worker) setGasTip(tip *big.Int) {
	self.tipMu.Lock()
	defer self.tipMu.Unlock()
	self.tip = uint256.MustFromBig(tip)
}

// pendingFilter gives what the miner asks the transaction pool for, for a block of the given header: the
// transactions which pay the minimum tip, the base fee and (blob transactions) the blob fee of that block.
func (self *worker) pendingFilter(header *types.Header) txpool.PendingFilter {
	self.tipMu.RLock()
	filter := txpool.PendingFilter{MinTip: self.tip}
	self.tipMu.RUnlock()
	if header.BaseFee != nil {
		filter.BaseFee = uint256.MustFromBig(header.BaseFee)
	}
	if header.ExcessBlobGas != nil {
		filter.BlobFee = uint256.MustFromBig(eip4844.CalcBlobFee(self.chainConfig, header))
	}
	return filter
}

func (self *worker) setExtra(extra []byte) {
	self.mu.Lock()
	defer self.mu.Unlock()
	self.extra = extra
}

func (self *worker) pending() (*types.Block, *state.StateDB, *state.StateDB) {
	if atomic.LoadInt32(&self.mining) == 0 {
		// return a snapshot to avoid contention on currentMu mutex
		self.snapshotMu.RLock()
		defer self.snapshotMu.RUnlock()
		return self.snapshotBlock, self.snapshotState.Copy(), self.current.privateState.Copy()
	}

	self.currentMu.Lock()
	defer self.currentMu.Unlock()
	return self.current.Block, self.current.state.Copy(), self.current.privateState.Copy()
}

// pendingBlockAndReceipts returns pending block and corresponding receipts.
func (self *worker) pendingBlockAndReceipts() (*types.Block, types.Receipts) {
	// return a snapshot to avoid contention on currentMu mutex
	self.snapshotMu.RLock()
	defer self.snapshotMu.RUnlock()
	return self.snapshotBlock, self.snapshotReceipts
}

func (self *worker) pendingBlock() *types.Block {
	if atomic.LoadInt32(&self.mining) == 0 {
		// return a snapshot to avoid contention on currentMu mutex
		self.snapshotMu.RLock()
		defer self.snapshotMu.RUnlock()
		return self.snapshotBlock
	}

	self.currentMu.Lock()
	defer self.currentMu.Unlock()
	return self.current.Block
}

func (self *worker) start() {
	self.mu.Lock()
	defer self.mu.Unlock()

	atomic.StoreInt32(&self.mining, 1)
	if bftConsensus, ok := self.engine.(consensus.BFT); ok {
		log.Info("BFT consensus will start ...", " self.engine.ProtocolOld().Name", self.engine.ProtocolOld().Name)
		err := bftConsensus.Start(context.Background(), self.chain, self.chain.CurrentFullBlock, self.chain.HasBadBlock)
		if err != nil {
			panic(fmt.Errorf("could not start SmiloBFT consensus on miner.worker, err: %+v", err))
		}
	} else {
		//panic("$$$ Could not start() non BFT Consensus Engine")
		log.Warn("$$$ Could not start() non BFT Consensus Engine")
	}

	// spin up agents
	for agent := range self.agents {
		agent.Start()
	}
}

func (self *worker) stop() {
	self.wg.Wait()

	self.mu.Lock()
	defer self.mu.Unlock()
	if atomic.LoadInt32(&self.mining) == 1 {
		for agent := range self.agents {
			agent.Stop()
		}
	}

	if sport, ok := self.engine.(consensus.BFT); ok {
		err := sport.Stop()
		if err != nil {
			log.Error("$$$ Error stopping Consensus Engine", "error", err)
		}

		err = sport.Close()
		if err != nil {
			log.Error("$$$ Error stopping Consensus Engine", "error", err)
		}
	} else {
		//panic("$$$ Could not stop non BFT Consensus Engine")
		log.Warn("Could not stop non BFT Consensus Engine")
	}
	atomic.StoreInt32(&self.mining, 0)
	atomic.StoreInt32(&self.atWork, 0)
}

func (self *worker) register(agent Agent) {
	self.mu.Lock()
	defer self.mu.Unlock()
	self.agents[agent] = struct{}{}
	agent.SetReturnCh(self.recv)
}

func (self *worker) unregister(agent Agent) {
	self.mu.Lock()
	defer self.mu.Unlock()
	delete(self.agents, agent)
	agent.Stop()
}

func (self *worker) update() {
	defer close(self.updateDone)
	defer self.txsSub.Unsubscribe()
	defer self.chainHeadSub.Unsubscribe()
	defer self.chainSideSub.Unsubscribe()

	for {
		// A closed worker builds no more work: a late event must not start a block on a chain which is stopping.
		select {
		case <-self.exitCh:
			return
		default:
		}
		// A real event arrived, process interesting content
		select {
		case <-self.exitCh:
			return
		// Handle ChainHeadEvent
		case <-self.chainHeadCh:
			if h, ok := self.engine.(consensus.Handler); ok {
				h.NewChainHead()
			}
			self.commitNewWork(time.Now().Unix())

			// Handle ChainSideEvent
		case ev := <-self.chainSideCh:
			self.uncleMu.Lock()
			self.possibleUncles[ev.Block.Hash()] = ev.Block
			self.uncleMu.Unlock()

			// Handle NewTxsEvent
		case ev := <-self.txsCh:
			// Apply transactions to the pending state if we're not mining.
			//
			// Note all transactions received may not be continuous with transactions
			// already included in the current mining block. These transactions will
			// be automatically eliminated.
			if atomic.LoadInt32(&self.mining) == 0 {
				self.currentMu.Lock()
				txs := make(map[common.Address][]*types.Transaction, len(ev.Txs))
				for _, tx := range ev.Txs {
					acc, _ := types.Sender(self.current.signer, tx)
					txs[acc] = append(txs[acc], tx)
				}
				txset := types.NewTransactionsByPriceAndNonce(self.current.signer, txs, self.current.header.BaseFee)
				self.current.commitTransactions(&self.pendingLogsFeed, txset, self.chain, self.feeRecipient(self.current.header))
				self.updateSnapshot()
				self.currentMu.Unlock()
			} else if self.current.header != nil && self.current.Block != nil {
				// If we're mining, but nothing is being processed, wake on new transactions
				log.Trace("If we're mining, but nothing is being processed, wake on new transactions ? ", "MinBlocksMining", self.minBlocksEmptyMining, "IsSport", self.chainConfig.Sport != nil, "BlockNum Cmp MinBlocksMining", self.current.Block.Number().Cmp(self.minBlocksEmptyMining))
				// Clique with a period of zero (--dev) refuses empty blocks, so
				// only a new transaction gets one sealed.
				clique := self.chainConfig.Clique
				if (clique != nil && clique.Period == 0) ||
					(self.chainConfig.Sport != nil && self.current.Block.Number().Cmp(self.minBlocksEmptyMining) >= 0) {
					self.commitNewWork(time.Now().Unix())
				}
			} else {
				self.commitNewWork(time.Now().Unix())
			}

			// System stopped
		case <-self.txsSub.Err():
			return
		case <-self.chainHeadSub.Err():
			return
		case <-self.chainSideSub.Err():
			return
		}
	}
}

// close ends the result loop and the update loop, the worker can't be used afterwards. It waits for the block which
// the update loop may be building, so that nothing of the worker runs on the chain after the chain is stopped (the
// block builder reads the state, and a state which is flushed and closed gives zeros: issue 184).
func (self *worker) close() {
	self.closeOnce.Do(func() {
		close(self.exitCh)
		if self.updateDone == nil {
			return
		}
		select {
		case <-self.updateDone:
		case <-time.After(30 * time.Second):
			log.Warn("The block builder of the miner is still running after 30 seconds, closing without it")
		}
	})
}

func (self *worker) wait() {
	for {
		select {
		case <-self.exitCh:
			return
		case result := <-self.recv:
			atomic.AddInt32(&self.atWork, -1)

			if result == nil {
				continue
			}
			block := result.Block
			work := result.Work

			var logs []*types.Log

			// Update the block hash in all logs since it is now available and not when the
			// receipt/log of individual transactions were created.
			for _, r := range append(work.receipts, work.vaultReceipts...) {
				for _, l := range r.Logs {
					l.BlockHash = block.Hash()
				}
				logs = append(logs, r.Logs...)
			}
			for _, log := range append(work.state.Logs(), work.privateState.Logs()...) {
				log.BlockHash = block.Hash()
			}

			// write private transactions
			privateStateRoot, _ := work.privateState.Commit(block.NumberU64(), self.chainConfig.IsEIP158(block.Number()))
			core.WritePrivateStateRoot(self.chainDb, block.Root(), privateStateRoot)
			allReceipts := mergeReceipts(work.receipts, work.vaultReceipts)

			// The private state has to be passed through so that its trie is flushed to disk.
			// WriteBlockAndSetHead also emits the chain, head, side and log events.
			_, err := self.chain.WriteBlockAndSetHead(block, allReceipts, logs, work.state, work.privateState, true, work.contractsConfig)
			if err != nil {
				log.Error("Failed writWriteBlockAndStating block to chain", "err", err)
				continue
			}
			// Broadcast the block and announce chain insertion event
			self.mux.Post(core.NewMinedBlockEvent{Block: block})

			// Insert the block into the set of pending ones to wait for confirmations
			self.unconfirmed.Insert(block.NumberU64(), block.Hash())
		}
	}
}

// Given a slice of public receipts and an overlapping (smaller) slice of
// private receipts, return a new slice where the default for each location is
// the public receipt but we take the private receipt in each place we have
// one.
func mergeReceipts(pub, priv types.Receipts) types.Receipts {
	m := make(map[common.Hash]*types.Receipt)
	for _, receipt := range pub {
		m[receipt.TxHash] = receipt
	}
	for _, receipt := range priv {
		m[receipt.TxHash] = receipt
	}

	ret := make(types.Receipts, 0, len(pub))
	for _, pubReceipt := range pub {
		ret = append(ret, m[pubReceipt.TxHash])
	}

	return ret
}

// push sends a new work task to currently live miner agents.
func (self *worker) push(work *Work) {
	if atomic.LoadInt32(&self.mining) != 1 {
		return
	}
	for agent := range self.agents {
		atomic.AddInt32(&self.atWork, 1)
		if ch := agent.Work(); ch != nil {
			ch <- work
		}
	}
}

// makeCurrent creates a new environment for the current cycle.
func (self *worker) makeCurrent(parent *types.Block, header *types.Header) error {
	work, err := self.makeWork(parent, header)
	if err != nil {
		return err
	}
	self.current = work
	return nil
}

// makeWork creates a new environment on top of the parent, without making it the current one.
func (self *worker) makeWork(parent *types.Block, header *types.Header) (*Work, error) {
	publicState, privateState, err := self.chain.StateAt(parent.Root())
	if err != nil {
		return nil, err
	}
	work := &Work{
		config:       self.config,
		chainConfig:  self.chainConfig,
		signer:       types.MakeSigner(self.chainConfig, header.Number, header.Time),
		state:        publicState,
		ancestors:    mapset.NewSet(),
		family:       mapset.NewSet(),
		uncles:       mapset.NewSet(),
		header:       header,
		createdAt:    time.Now(),
		privateState: privateState,
		neverFit:     self.neverFit,
	}
	// when 08 is processed ancestors contain 07 (quick block)
	for _, ancestor := range self.chain.GetBlocksFromHash(parent.Hash(), 7) {
		for _, uncle := range ancestor.Uncles() {
			work.family.Add(uncle.Hash())
		}
		work.family.Add(ancestor.Hash())
		work.ancestors.Add(ancestor.Hash())
	}
	// the lowest gas price of the Autonity contract, which an import holds every transaction of the block to
	work.minGasPrice = self.chain.ContractMinGasPrice(header, work.state)
	// EIP-4788: the beacon root of the parent goes to the beacon roots contract, before any transaction
	processBeaconRoot(self.chain, self.chainConfig, header, work.state)
	// EIP-2935: the hash of the parent goes to the history storage contract, before any transaction (Prague)
	processParentBlockHash(self.chain, self.chainConfig, header, work.state)
	// Keep track of transactions which return errors so they can be removed
	work.tcount = 0
	return work, nil
}

func (self *worker) commitNewWork(timestamp int64) {
	self.mu.Lock()
	defer self.mu.Unlock()
	self.uncleMu.Lock()
	defer self.uncleMu.Unlock()
	self.currentMu.Lock()
	defer self.currentMu.Unlock()

	tstart := time.Now()
	parent := self.chain.CurrentFullBlock()

	tstamp := tstart.Unix()
	if new(big.Int).SetUint64(parent.Time()).Cmp(new(big.Int).SetInt64(tstamp)) >= 0 {
		tstamp = int64(parent.Time()) + 1
	}
	// this will ensure we're not going off too far in the future
	if now := time.Now().Unix(); tstamp > now+1 {
		wait := time.Duration(tstamp-now) * time.Second
		log.Info("Mining too far in the future", "wait", common.PrettyDuration(wait))
		time.Sleep(wait)
	}

	num := parent.Number()
	header := &types.Header{
		ParentHash: parent.Hash(),
		Number:     num.Add(num, common.Big1),
		GasLimit:   core.CalcGasLimitMin(self.chainConfig.MinGasLimit(), parent.GasUsed(), parent.GasLimit(), self.config.GasFloor, self.config.GasCeil),
		Extra:      self.extra,
		Time:       uint64(tstamp), // not the timestamp which the caller has: it can be the parent's second (an engine which does not set the time in Prepare, as ethash, needs the time after its parent)
	}
	// Only set the coinbase if we are mining (avoid spurious block rewards)
	if atomic.LoadInt32(&self.mining) == 1 {
		header.Coinbase = self.coinbase
	}
	self.setBaseFee(header, parent)
	if err := self.engine.Prepare(self.chain, header); err != nil {
		log.Error("Failed to prepare header for mining", "err", err)
		return
	}
	// The blob gas and the beacon root of the Cancun fork. The BFT engines have no beacon chain: the root is the zero hash.
	// The engine may change header.Time, so the fork is checked after the preparation.
	setCancunFields(self.chainConfig, header, parent.Header(), nil)
	// If we are care about TheDAO hard-fork check whether to override the extra-data or not
	if daoBlock := self.chainConfig.DAOForkBlock; daoBlock != nil {
		// Check whether the block is among the fork extra-override range
		limit := new(big.Int).Add(daoBlock, params.DAOForkExtraRange)
		if header.Number.Cmp(daoBlock) >= 0 && header.Number.Cmp(limit) < 0 {
			// Depending whether we support or oppose the fork, override differently
			if self.chainConfig.DAOForkSupport {
				header.Extra = common.CopyBytes(params.DAOForkBlockExtra)
			} else if bytes.Equal(header.Extra, params.DAOForkBlockExtra) {
				header.Extra = []byte{} // If miner opposes, don't let it use the reserved extra-data
			}
		}
	}
	// Could potentially happen if starting to mine in an odd state.
	err := self.makeCurrent(parent, header)
	if err != nil {
		log.Error("Failed to create mining context", "err", err)
		return
	}
	// Create the current work task and check any fork transitions needed
	work := self.current
	if self.chainConfig.DAOForkSupport && self.chainConfig.DAOForkBlock != nil && self.chainConfig.DAOForkBlock.Cmp(header.Number) == 0 {
		misc.ApplyDAOHardFork(work.state, header.Number)
	}

	pending := resolvePending(self.eth.TxPool().Pending(self.pendingFilter(header)))

	//_, queued := self.eth.TxPool().Stats()
	//if len(pending)+queued == 0 {
	//	log.Warn("*************************  worker.commitNewWork, No pending transactions, delay generating empty block .... sleep 5s",
	//		"pending", len(pending), "queued", queued)
	//	//time.Sleep(5 * time.Second)
	//	//return
	//}

	txs := types.NewTransactionsByPriceAndNonce(self.current.signer, pending, header.BaseFee)

	work.commitTransactions(&self.pendingLogsFeed, txs, self.chain, self.feeRecipient(header))

	// The requests of the block (Prague): the system calls come after the transactions, the header commits to them
	if _, err := setRequests(self.chain, self.chainConfig, header, work.state, work.receipts); err != nil {
		log.Error("Failed to collect the requests for sealing", "err", err)
		return
	}

	// compute uncles for the new block.
	var (
		uncles    []*types.Header
		badUncles []common.Hash
	)
	for hash, uncle := range self.possibleUncles {
		if len(uncles) == 2 {
			break
		}
		if err := self.commitUncle(work, uncle.Header()); err != nil {
			log.Trace("Bad uncle found and will be removed", "hash", hash)
			log.Trace(fmt.Sprint(uncle))

			badUncles = append(badUncles, hash)
		} else {
			log.Debug("Committing new uncle to block", "hash", hash)
			uncles = append(uncles, uncle.Header())
		}
	}
	for _, hash := range badUncles {
		delete(self.possibleUncles, hash)
	}
	// An Istanbul or SportDAO chain redistributes the fees of the block out of the Autonity contract, as an import does:
	// without it the state root of the block is not the one which the other validators compute.
	if err := self.chain.RedistributeFees(header, work.txs, work.receipts, work.state); err != nil {
		log.Error("Failed to redistribute the fees of the block for sealing", "number", header.Number, "err", err)
		return
	}
	log.Debug("****************** worker.commitNewWork, Create the new block to seal with the consensus engine", "txs", len(work.txs))
	// The block of a Shanghai chain has an empty list of withdrawals: no engine of go-smilo pays any
	var withdrawals []*types.Withdrawal
	if self.chainConfig.IsShanghai(header.Number, header.Time) {
		withdrawals = []*types.Withdrawal{}
	}
	if epochEngine, ok := self.engine.(consensus.EpochEngine); ok && self.chainConfig.IsEpochChain() {
		// the receipt of the finalization of the protocol contracts is the last one of the block (Autonity 1.1.1)
		work.Block, work.contractsConfig, err = epochEngine.FinalizeAndAssemble(self.chain, header, work.state, work.txs, uncles, &work.receipts, withdrawals)
	} else {
		work.Block, err = self.engine.Finalize(self.chain, header, work.state, work.txs, uncles, work.receipts, withdrawals)
	}

	if err != nil {
		log.Error("Failed to finalize block for sealing", "err", err)
		return
	}
	// Check for db errors. If anything happened during the mining or IntermediateRoot, such as a
	// weird flush or a trie node missing, do not seal a block built on it.
	if dbErr := work.state.Error(); dbErr != nil {
		log.Error("State read failed while building the block for sealing", "err", dbErr)
		return
	}
	// We only care about logging if we're actually mining.
	if atomic.LoadInt32(&self.mining) == 1 {
		log.Info("Commit new mining work", "number", work.Block.Number(), "txs", work.tcount, "uncles", len(uncles), "elapsed", common.PrettyDuration(time.Since(tstart)))
		self.unconfirmed.Shift(work.Block.NumberU64() - 1)
	}

	self.push(work)
	self.updateSnapshot()
}

func (self *worker) commitUncle(work *Work, uncle *types.Header) error {
	hash := uncle.Hash()
	if work.uncles.Contains(hash) {
		return fmt.Errorf("uncle not unique")
	}
	if !work.ancestors.Contains(uncle.ParentHash) {
		return fmt.Errorf("uncle's parent unknown (%x)", uncle.ParentHash[0:4])
	}
	if work.family.Contains(hash) {
		return fmt.Errorf("uncle already in family (%x)", hash)
	}
	work.uncles.Add(uncle.Hash())
	return nil
}

func (self *worker) updateSnapshot() {
	self.snapshotMu.Lock()
	defer self.snapshotMu.Unlock()

	self.snapshotBlock = types.NewBlock(
		self.current.header,
		&types.Body{Transactions: self.current.txs},
		self.current.receipts,
		trie.NewStackTrie(nil),
	)
	self.snapshotReceipts = copyReceipts(self.current.receipts)
	self.snapshotState = self.current.state.Copy()
}

// copyReceipts makes a deep copy of the given receipts.
func copyReceipts(receipts []*types.Receipt) []*types.Receipt {
	result := make([]*types.Receipt, len(receipts))
	for i, l := range receipts {
		cpy := *l
		result[i] = &cpy
	}
	return result
}

func (env *Work) commitTransactions(pendingLogs *event.Feed, txs *types.TransactionsByPriceAndNonce, bc *core.BlockChain, coinbase common.Address) {
	if env.gasPool == nil {
		env.gasPool = new(core.GasPool).AddGas(env.header.GasLimit)
	}

	var coalescedLogs []*types.Log

	for {
		// If we don't have enough gas for any further transactions then we're done
		if env.gasPool.Gas() < params.TxGas {
			log.Trace("Not enough gas for further transactions", "have", env.gasPool, "want", params.TxGas)
			break
		}
		// Retrieve the next transaction and abort if all done
		tx := txs.Peek()
		if tx == nil {
			break
		}
		// the block is full by its size: what waits goes into the next one
		if env.txBytes+tx.WithoutBlobTxSidecar().Size() > maxBlockTxBytes {
			log.Trace("Not enough room in the block for further transactions", "have", env.txBytes)
			break
		}
		// Error may be ignored here. The error has already been checked
		// during transaction acceptance is the transaction pool.
		//
		// We use the eip155 signer regardless of the current hf.
		from, _ := types.Sender(env.signer, tx)
		// Check whether the tx is replay protected. If we're not in the EIP155 hf
		// phase, start ignoring the sender until we do.
		if tx.Protected() && !env.chainConfig.IsEIP155(env.header.Number) && !tx.IsPrivate() {
			log.Trace("Ignoring replay protected transaction", "hash", tx.Hash(), "eip155", env.chainConfig.EIP155Block)

			txs.Pop()
			continue
		}
		if env.minGasPrice != nil && tx.GasPrice().Cmp(env.minGasPrice) < 0 {
			// a block with it is refused by every node which imports it; the next ones of the account wait for it
			log.Trace("Transaction below the minimum gas price of the contract", "hash", tx.Hash(), "price", tx.GasPrice(), "minimum", env.minGasPrice)
			txs.Pop()
			continue
		}
		// A vault which does not answer costs seconds each time it is asked.
		if env.vaultDown && tx.IsPrivate() {
			txs.Pop()
			continue
		}
		// Start executing the transaction
		env.state.SetTxContext(tx.Hash(), env.tcount)
		env.privateState.SetTxContext(tx.Hash(), env.tcount)

		err, logs := env.commitTransaction(tx, bc, coinbase, env.gasPool)
		// The errors of the state transition are wrapped with the address and the
		// numbers (go-ethereum #21869), so they are matched with errors.Is.
		switch {
		case errors.Is(err, core.ErrNonceTooLow):
			// New head notification data race between the transaction pool and miner, shift
			log.Trace("Skipping transaction with low nonce", "hash", tx.Hash(), "sender", from, "nonce", tx.Nonce())
			txs.Shift()

		case err == nil:
			// Everything ok, collect the logs and shift in the next transaction from the same account
			coalescedLogs = append(coalescedLogs, logs...)
			env.tcount++
			txs.Shift()

		case errors.Is(err, errReceiptsFull):
			log.Debug("Not enough room in the block for the receipt", "hash", tx.Hash(), "have", env.receiptBytes)
			txs.Pop()

		case private.Unreachable(err):
			log.Warn("Private transactions are left out: the vault cannot be reached", "hash", tx.Hash(), "err", err)
			env.vaultDown = true
			txs.Pop()

		default:
			// Transaction is regarded as invalid, drop all consecutive transactions from
			// the same sender because of the `nonce-too-high` clause (go-ethereum 1.11.6, #27038).
			log.Debug("Transaction failed, account skipped", "hash", tx.Hash(), "err", err)
			txs.Pop()
		}
	}

	if len(coalescedLogs) > 0 {
		// make a copy, the state caches the logs and these logs get "upgraded" from pending to mined
		// logs by filling in the block hash when the block was mined by the local miner. This can
		// cause a race condition if a log was "upgraded" before they are processed.
		cpy := make([]*types.Log, len(coalescedLogs))
		for i, l := range coalescedLogs {
			cpy[i] = new(types.Log)
			*cpy[i] = *l
		}
		// not under the miner's locks, a subscriber can be slow
		go pendingLogs.Send(cpy)
	}
}

// feeRecipient is the account the transactions of the block are executed with as the coinbase. On a ZBFT chain it is the coinbase of the
// header, which the engine sets (the payout of the staker of the key which signs): the nodes which verify the block execute it with that
// one, and a block made with the etherbase of the miner has another state root when the two differ. On the other chains it is the
// coinbase of the miner, as it was.
func (self *worker) feeRecipient(header *types.Header) common.Address {
	if self.chainConfig != nil && self.chainConfig.ZBFT != nil && header != nil {
		return header.Coinbase
	}
	return self.coinbase
}

func (env *Work) commitTransaction(tx *types.Transaction, bc *core.BlockChain, coinbase common.Address, gp *core.GasPool) (error, []*types.Log) {
	var sidecar *types.BlobTxSidecar
	if tx.Type() == types.BlobTxType {
		sidecar = tx.BlobTxSidecar()
		if sidecar == nil {
			return errors.New("blob transaction without blobs in miner"), nil
		}
		// Checking against the blob gas limit: it is checked at block validation time and not during the execution,
		// so core.ApplyTransaction does not return an error if the transaction has too many blobs.
		maxBlobs := params.MaxBlobGasPerBlock / params.BlobTxBlobGasPerBlob
		if env.config != nil && env.config.MaxBlobsPerBlock != 0 && env.config.MaxBlobsPerBlock < maxBlobs {
			maxBlobs = env.config.MaxBlobsPerBlock
		}
		if env.blobs+len(sidecar.Blobs) > maxBlobs {
			return errors.New("max data blobs reached"), nil
		}
	}
	var (
		snap      = env.state.Snapshot()
		vaultSnap = env.privateState.Snapshot()
		gasLeft   = gp.Gas()
		ran       uint64 // the gas of an execution which the check refused
		needs     uint64 // what its receipt takes
	)
	// An execution which is thrown away is paid by nobody, so there is a bound: a transaction which did not fit an empty
	// block is not executed again, and a build throws away no more than the gas of a block before it stops trying the
	// ones which may not fit (a byte of a log costs params.LogDataGas gas; the kilobyte is for the rest of a receipt).
	if tx.Gas()/params.LogDataGas+1024 > maxBlockReceiptBytes-env.receiptBytes &&
		(env.discardedGas >= env.header.GasLimit || env.neverFit != nil && env.neverFit.Contains(tx.Hash())) {
		return errReceiptsFull, nil
	}
	// The receipt is measured before the transaction is finalised, while it can still be undone. The gas of the block is
	// counted with what is not refunded yet, so the estimate is not below the receipt.
	check := func(usedGas uint64, public, private []*types.Log) error {
		size, err := logsSize(env.header.GasUsed+usedGas, public, private)
		if err != nil {
			return err
		}
		if env.receiptBytes+size > maxBlockReceiptBytes {
			ran, needs = usedGas, size
			return errReceiptsFull
		}
		return nil
	}

	receipt, vaultReceipt, err := core.ApplyTransactionChecked(env.chainConfig, bc, &coinbase, gp, env.state, env.privateState, env.header, tx, &env.header.GasUsed, vm.Config{}, check)
	if err != nil {
		env.state.RevertToSnapshot(snap)
		env.privateState.RevertToSnapshot(vaultSnap)
		// the gas of a transaction which is not included is given back to the block (go-ethereum 1.11.3, #26...)
		gp.SetGas(gasLeft)
		if errors.Is(err, errReceiptsFull) {
			if tx.IsPrivate() {
				ran = tx.Gas() // a private transaction keeps its whole gas limit in the block (#294), whatever it ran
			}
			env.discardedGas += ran
			if needs > maxBlockReceiptBytes && env.neverFit != nil {
				env.neverFit.Add(tx.Hash(), nil)
				log.Warn("A transaction can not be mined: its receipt is larger than what a block may have", "hash", tx.Hash(), "size", needs, "limit", maxBlockReceiptBytes)
			}
		}
		return err, nil
	}
	size, err := receiptSize(receipt, vaultReceipt)
	if err != nil {
		return err, nil
	}
	env.receiptBytes += size
	if sidecar != nil {
		// the block has the blob transaction without its blobs
		env.txs = append(env.txs, tx.WithoutBlobTxSidecar())
		env.sidecars = append(env.sidecars, sidecar)
		env.blobs += len(sidecar.Blobs)
		*env.header.BlobGasUsed += receipt.BlobGasUsed
	} else {
		env.txs = append(env.txs, tx)
	}
	env.receipts = append(env.receipts, receipt)
	env.txBytes += env.txs[len(env.txs)-1].Size()

	logs := receipt.Logs
	if vaultReceipt != nil {
		logs = append(receipt.Logs, vaultReceipt.Logs...)
		env.vaultReceipts = append(env.vaultReceipts, vaultReceipt)
	}
	return nil, logs
}

// logsSize is at least what the receipt of a transaction with these logs takes: the logs of the private receipt when they
// are the larger, the longest form of a receipt, and room for the state root which receipts had before Byzantium.
func logsSize(cumulativeGas uint64, public, private []*types.Log) (uint64, error) {
	var largest uint64
	for _, logs := range [][]*types.Log{public, private} {
		size, _, err := rlp.EncodeToReader(&types.Receipt{Type: types.DynamicFeeTxType, Status: types.ReceiptStatusSuccessful, CumulativeGasUsed: cumulativeGas, Logs: logs})
		if err != nil {
			return 0, err
		}
		largest = max(largest, uint64(size))
	}
	return largest + 40, nil
}

// receiptSize is what the receipt of a transaction takes in the receipts of its block. A node which is a party to a private
// transaction keeps the private receipt in place of the public one.
func receiptSize(public, private *types.Receipt) (uint64, error) {
	var largest uint64
	for _, r := range []*types.Receipt{public, private} {
		if r == nil {
			continue
		}
		size, _, err := rlp.EncodeToReader(r)
		if err != nil {
			return 0, err
		}
		largest = max(largest, uint64(size))
	}
	return largest, nil
}

// postSideBlock fires a side chain event, only use it for testing.
func (w *worker) postSideBlock(event core.ChainSideEvent) {
	select {
	case w.chainSideCh <- event:
	case <-w.exitCh:
	}
}
