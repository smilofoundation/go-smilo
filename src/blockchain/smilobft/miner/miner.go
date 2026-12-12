// Copyright 2014 The go-ethereum Authors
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

// Package miner implements Ethereum block creation and mining.
package miner

import (
	"fmt"
	"math/big"
	"sync"
	"sync/atomic"
	"time"

	"go-smilo/src/blockchain/smilobft/cmn"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/event"
	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/accounts"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/eth/downloader"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
)

// Backend wraps all methods required for mining.
type Backend interface {
	AccountManager() *accounts.Manager
	BlockChain() *core.BlockChain
	TxPool() *txpool.TxPool
	ChainDb() ethdb.Database
}

// Config is the configuration parameters of mining.
type Config struct {
	Etherbase common.Address `toml:",omitempty"` // Public address for block mining rewards (default = first account)
	Notify    []string       `toml:",omitempty"` // HTTP URL list to be notified of new work packages (nothing sends them: the proof of work is gone).
	ExtraData hexutil.Bytes  `toml:",omitempty"` // Block extra data set by the miner
	GasFloor  uint64         // Target gas floor for mined blocks.
	GasCeil   uint64         // Target gas ceiling for mined blocks.
	GasPrice  *big.Int       // Minimum gas price for mining a transaction
	Recommit  time.Duration  // The time interval for miner to re-create mining work.
	Noverify  bool           // Disable remote mining solution verification (nothing uses it: the proof of work is gone).

	MaxBlobsPerBlock int // Maximum number of blobs per block (0 for unset uses the protocol maximum)
}

// Miner creates blocks and searches for proof-of-work values.
type Miner struct {
	mux *cmn.TypeMux

	worker *worker

	coinbaseMu sync.RWMutex // guards coinbase: Start can be called by several goroutines at once
	coinbase   common.Address
	mining     int32
	eth        Backend
	engine     consensus.Engine

	canStart    int32 // can start indicates whether we can start the mining operation
	shouldStart int32 // should start indicates whether we should start after sync

	// waitForSync is set for a Tendermint chain: the consensus engine of a validator starts only when the node
	// is in sync with its peers (or when ForceStart is called), so that a validator which restarts does not vote
	// on a chain it has not caught up with.
	waitForSync bool
}

func New(eth Backend, config *Config, chainConfig *params.ChainConfig, mux *cmn.TypeMux, engine consensus.Engine, isLocalBlock func(block *types.Block) bool, minBlocksEmptyMining *big.Int) *Miner {
	miner := &Miner{
		eth:      eth,
		mux:      mux,
		engine:   engine,
		worker:   newWorker(config, chainConfig, engine, common.Address{}, eth, mux, minBlocksEmptyMining),
		canStart: 1,
		// a Tendermint validator starts consensus once it is in sync with its peers (Autonity 0.13.0), see update
		waitForSync: chainConfig != nil && chainConfig.Tendermint != nil,
	}
	if miner.waitForSync {
		miner.canStart = 0
	}
	log.Info("$$$$$$$ Going to register and update new miner instance")
	miner.Register(NewCpuAgent(eth.BlockChain(), engine))
	// subscribe before the goroutine runs: the first sync event of a node (the eth handler posts the SyncedEvent once)
	// can come the moment the miner exists, and an event posted to a mux nobody listens to yet is lost for good
	go miner.update(mux.Subscribe(downloader.StartEvent{}, downloader.DoneEvent{}, downloader.SyncedEvent{}, downloader.FailedEvent{}))

	return miner
}

// maxSyncFailures is the number of sequential failures of the first chain sync after which a node warns that it
// may be under attack (upstream stops the node then: go-smilo only says so, the node does not start consensus).
const maxSyncFailures = 100

// update keeps track of the downloader events. Please be aware that this is a one shot type of update loop.
// It's entered once and as soon as `Done` (or `Synced`, for a Tendermint chain) or `Failed` has been broadcasted the
// events are unregistered and the loop is exited. This to prevent a major security vuln where external parties can
// DOS you with blocks and halt your mining operation for as long as the DOS continues.
//
// The consensus engine of a Tendermint validator is started when it is reasonably sure to be at the head of the
// chain: the first chain sync with its peers ended (Done), or it found that it has nothing to sync (Synced). It does
// not start with the first chain sync failing (Failed): the node tries again.
func (self *Miner) update(events *cmn.TypeMuxSubscription) {
	syncFailures := 0
out:
	for ev := range events.Chan() {
		switch ev.Data.(type) {
		case downloader.StartEvent:
			if self.waitForSync {
				log.Info("Chain syncing started, waiting for completion to start the consensus engine")
				continue
			}
			atomic.StoreInt32(&self.canStart, 0)
			if self.Mining() {
				self.Stop()
				atomic.StoreInt32(&self.shouldStart, 1)
				log.Info("Mining aborted due to sync")
			}
		case downloader.FailedEvent:
			if self.waitForSync {
				syncFailures++
				log.Info("Chain syncing failed", "failures", syncFailures)
				if syncFailures == maxSyncFailures {
					log.Warn("Multiple sequential chain sync failures: the node is probably under attack by peers which prevent it from syncing, try restarting it with a trusted set of peers")
				}
				continue
			}
			self.syncDone()
			events.Unsubscribe()
			break out
		case downloader.DoneEvent, downloader.SyncedEvent:
			log.Info("Chain syncing completed, the consensus engine can start")
			self.syncDone()
			// unsubscribe. we're only interested in this event once
			events.Unsubscribe()
			// stop immediately and ignore all further pending events
			break out
		}
	}
}

// syncDone allows the miner to start and starts it when a start was asked.
func (self *Miner) syncDone() {
	shouldStart := atomic.LoadInt32(&self.shouldStart) == 1

	atomic.StoreInt32(&self.canStart, 1)
	atomic.StoreInt32(&self.shouldStart, 0)
	if shouldStart {
		self.coinbaseMu.RLock()
		coinbase := self.coinbase
		self.coinbaseMu.RUnlock()
		self.Start(coinbase)
	}
}

// ForceStart starts the miner without waiting for the chain sync to end, which is what it does for a
// Tendermint chain otherwise. It is for the node which is asked to mine (--mine, miner_start) and for networks of
// one node, which have no peer to sync with.
func (self *Miner) ForceStart(coinbase common.Address) {
	atomic.StoreInt32(&self.canStart, 1)
	self.Start(coinbase)
}

func (self *Miner) Start(coinbase common.Address) {
	atomic.StoreInt32(&self.shouldStart, 1)
	self.SetEtherbase(coinbase)

	if atomic.LoadInt32(&self.canStart) == 0 {
		log.Info("Network syncing, will start miner afterwards")
		return
	}
	// Start is called from the node's start, from the head event loop of a validator and when the
	// downloader is done, and two of them can run at once. The BFT engine panics when it is started
	// twice (the worker cannot go on without it), so only the call which turns mining on goes on.
	if !atomic.CompareAndSwapInt32(&self.mining, 0, 1) {
		return
	}

	log.Info("Starting mining operation")
	self.worker.start()
	self.worker.commitNewWork(time.Now().Unix())
}

func (self *Miner) Stop() {
	self.worker.stop()
	atomic.StoreInt32(&self.mining, 0)
	atomic.StoreInt32(&self.shouldStart, 0)
}

// Close stops mining for good and ends the miner's background loop.
func (self *Miner) Close() {
	self.Stop()
	self.worker.close()
}

func (self *Miner) Register(agent Agent) {
	if self.Mining() {
		agent.Start()
	}
	self.worker.register(agent)
}

func (self *Miner) Unregister(agent Agent) {
	self.worker.unregister(agent)
}

func (self *Miner) Mining() bool {
	return atomic.LoadInt32(&self.mining) > 0
}

func (self *Miner) HashRate() (tot int64) {
	if pow, ok := self.engine.(consensus.PoW); ok {
		tot += int64(pow.Hashrate())
	}
	// do we care this might race? is it worth we're rewriting some
	// aspects of the worker/locking up agents so we can get an accurate
	// hashrate?
	for agent := range self.worker.agents {
		if _, ok := agent.(*CpuAgent); !ok {
			tot += agent.GetHashRate()
		}
	}
	return
}

func (self *Miner) SetExtra(extra []byte) error {
	if uint64(len(extra)) > params.MaximumExtraDataSize {
		return fmt.Errorf("extra exceeds max length. %d > %v", len(extra), params.MaximumExtraDataSize)
	}
	self.worker.setExtra(extra)
	return nil
}

// BuildPayload builds the payload which a consensus layer asked for through the Engine API.
func (self *Miner) BuildPayload(args *BuildPayloadArgs) (*Payload, error) {
	return self.worker.buildPayload(args)
}

// SetRecommitInterval sets the interval for sealing work resubmitting.
func (self *Miner) SetRecommitInterval(interval time.Duration) {
	self.worker.setRecommitInterval(interval)
}

// Pending returns the currently pending block and associated state.
func (self *Miner) Pending() (*types.Block, *state.StateDB, *state.StateDB) {
	return self.worker.pending()
}

// PendingBlock returns the currently pending block. The returned block can be
// nil in case the pending block is not initialized.
//
// Note, to access both the pending block and the pending state
// simultaneously, please use Pending(), as the pending state can
// change between multiple method calls
func (self *Miner) PendingBlock() *types.Block {
	return self.worker.pendingBlock()
}

// PendingBlockAndReceipts returns the currently pending block and corresponding receipts.
func (self *Miner) PendingBlockAndReceipts() (*types.Block, types.Receipts) {
	return self.worker.pendingBlockAndReceipts()
}

// SetGasCeil sets the gaslimit to strive for when mining blocks post 1559.
// For pre-1559 blocks, it sets the ceiling.
func (self *Miner) SetGasCeil(ceil uint64) {
	self.worker.setGasCeil(ceil)
}

// SetGasTip sets the minimum miner tip needed to include a non-local transaction.
func (self *Miner) SetGasTip(tip *big.Int) {
	self.worker.setGasTip(tip)
}

func (self *Miner) SetEtherbase(addr common.Address) {
	self.coinbaseMu.Lock()
	self.coinbase = addr
	self.coinbaseMu.Unlock()
	self.worker.setEtherbase(addr)
}

// SubscribePendingLogs starts delivering logs from pending transactions
// to the given channel.
func (miner *Miner) SubscribePendingLogs(ch chan<- []*types.Log) event.Subscription {
	return miner.worker.pendingLogsFeed.Subscribe(ch)
}
