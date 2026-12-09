// Copyright 2018 The go-ethereum Authors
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
	"go-smilo/src/blockchain/smilobft/trie"
	"math/big"
	"testing"
	"time"

	"go-smilo/src/blockchain/smilobft/cmn"

	"go-smilo/src/blockchain/smilobft/core/rawdb"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/event"

	"go-smilo/src/blockchain/smilobft/accounts"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/clique"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/txpool/legacypool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
)

var (
	// Test chain configurations
	testTxPoolConfig  legacypool.Config
	ethashChainConfig *params.ChainConfig
	cliqueChainConfig *params.ChainConfig

	// Test accounts
	testBankKey, _  = crypto.GenerateKey()
	testBankAddress = crypto.PubkeyToAddress(testBankKey.PublicKey)
	testBankFunds   = big.NewInt(1000000000000000000)

	testUserKey, _  = crypto.GenerateKey()
	testUserAddress = crypto.PubkeyToAddress(testUserKey.PublicKey)

	// Test transactions
	pendingTxs []*txpool.Transaction
	newTxs     []*txpool.Transaction

	minBlocksEmptyMining *big.Int

	testConfig = &Config{
		Recommit: time.Second,
		GasFloor: params.GenesisGasLimit,
		GasCeil:  params.GenesisGasLimit,
	}
)

func init() {
	testTxPoolConfig = legacypool.DefaultConfig
	testTxPoolConfig.Journal = ""
	ethashChainConfig = new(params.ChainConfig)
	*ethashChainConfig = *params.TestChainConfig
	cliqueChainConfig = new(params.ChainConfig)
	*cliqueChainConfig = *params.TestChainConfig
	cliqueChainConfig.Clique = &params.CliqueConfig{
		Period: 10,
		Epoch:  30000,
	}

	signer := types.LatestSigner(params.TestChainConfig)
	// go-ethereum's test has an access list transaction here: Berlin is off in go-smilo
	tx1 := types.MustSignNewTx(testBankKey, signer, &types.LegacyTx{
		Nonce: 0,
		To:    &testUserAddress,
		Value: big.NewInt(1000),
		Gas:   params.TxGas,
	})
	pendingTxs = append(pendingTxs, &txpool.Transaction{Tx: tx1})

	tx2 := types.MustSignNewTx(testBankKey, signer, &types.LegacyTx{
		Nonce: 1,
		To:    &testUserAddress,
		Value: big.NewInt(1000),
		Gas:   params.TxGas,
	})
	newTxs = append(newTxs, &txpool.Transaction{Tx: tx2})

	minBlocksEmptyMining = big.NewInt(20000000)
}

// testWorkerBackend implements worker.Backend interfaces and wraps all information needed during the testing.
type testWorkerBackend struct {
	db             ethdb.Database
	txPool         *txpool.TxPool
	chain          *core.BlockChain
	testTxFeed     event.Feed
	uncleBlock     *types.Block
	accountManager *accounts.Manager
}

func newTestWorkerBackend(t *testing.T, chainConfig *params.ChainConfig, engine consensus.Engine, n int) *testWorkerBackend {
	var (
		db    = rawdb.NewMemoryDatabase()
		gspec = core.Genesis{
			Config: chainConfig,
			Alloc:  core.GenesisAlloc{testBankAddress: {Balance: testBankFunds}},
		}
	)

	switch engine.(type) {
	case *clique.Clique:
		gspec.ExtraData = make([]byte, 32+common.AddressLength+65)
		copy(gspec.ExtraData[32:], testBankAddress[:])
	case *ethash.Ethash:
	default:
		t.Fatalf("unexpected consensus engine type: %T", engine)
	}
	genesis := gspec.MustCommit(db, trie.NewDatabase(db, trie.HashDefaults))

	chain, _ := core.NewBlockChain(db, nil, gspec.Config, engine, vm.Config{}, nil, nil, nil, nil)
	legacyPool := legacypool.New(testTxPoolConfig, chain)
	pool, _ := txpool.New(new(big.Int).SetUint64(testTxPoolConfig.PriceLimit), chain, []txpool.SubPool{legacyPool})

	// Generate a small n-block chain and an uncle block for it
	if n > 0 {
		blocks, _ := core.GenerateChain(chainConfig, genesis, engine, db, n, func(i int, gen *core.BlockGen) {
			gen.SetCoinbase(testBankAddress)
		})
		if _, err := chain.InsertChain(blocks); err != nil {
			t.Fatalf("failed to insert origin chain: %v", err)
		}
	}
	parent := genesis
	if n > 0 {
		parent = chain.GetBlockByHash(chain.CurrentBlock().ParentHash)
	}
	blocks, _ := core.GenerateChain(chainConfig, parent, engine, db, 1, func(i int, gen *core.BlockGen) {
		gen.SetCoinbase(testUserAddress)
	})

	return &testWorkerBackend{
		db:         db,
		chain:      chain,
		txPool:     pool,
		uncleBlock: blocks[0],
	}
}

func (b *testWorkerBackend) ChainDb() ethdb.Database           { return b.db }
func (b *testWorkerBackend) BlockChain() *core.BlockChain      { return b.chain }
func (b *testWorkerBackend) TxPool() *txpool.TxPool              { return b.txPool }
func (b *testWorkerBackend) AccountManager() *accounts.Manager { return b.accountManager }

func newTestWorker(t *testing.T, chainConfig *params.ChainConfig, engine consensus.Engine, blocks int) (*worker, *testWorkerBackend) {
	backend := newTestWorkerBackend(t, chainConfig, engine, blocks)
	backend.txPool.Add(pendingTxs, true, false)
	w := newWorker(testConfig, chainConfig, engine, common.Address{}, backend, new(cmn.TypeMux), minBlocksEmptyMining)
	w.setEtherbase(testBankAddress)
	return w, backend
}

func TestPendingStateAndBlockEthash(t *testing.T) {
	testPendingStateAndBlock(t, ethashChainConfig, ethash.NewFaker())
}
func TestPendingStateAndBlockClique(t *testing.T) {
	testPendingStateAndBlock(t, cliqueChainConfig, clique.New(cliqueChainConfig.Clique, rawdb.NewMemoryDatabase()))
}

func testPendingStateAndBlock(t *testing.T, chainConfig *params.ChainConfig, engine consensus.Engine) {
	defer engine.Close()

	w, b := newTestWorker(t, chainConfig, engine, 0)
	//defer w.close()

	// Ensure snapshot has been updated.
	time.Sleep(100 * time.Millisecond)
	block, state, _ := w.pending()
	if block.NumberU64() != 1 {
		t.Errorf("block number mismatch: have %d, want %d", block.NumberU64(), 1)
	}
	if balance := state.GetBalance(testUserAddress); balance.Cmp(big.NewInt(1000)) != 0 {
		t.Errorf("account balance mismatch: have %d, want %d", balance, 1000)
	}
	b.txPool.Add(newTxs, true, false)

	// Ensure the new tx events has been processed
	time.Sleep(100 * time.Millisecond)
	block, state, _ = w.pending()
	if balance := state.GetBalance(testUserAddress); balance.Cmp(big.NewInt(2000)) != 0 {
		t.Errorf("account balance mismatch: have %d, want %d", balance, 2000)
	}
}

//func TestEmptyWorkEthash(t *testing.T) {
//	testEmptyWork(t, ethashChainConfig, ethash.NewFaker())
//}
//func TestEmptyWorkClique(t *testing.T) {
//	testEmptyWork(t, cliqueChainConfig, clique.New(cliqueChainConfig.Clique, ethdb.NewMemDatabase()))
//}

//func testEmptyWork(t *testing.T, chainConfig *params.ChainConfig, engine consensus.Engine) {
//	//defer engine.Close()
//
//	w, _ := newTestWorker(t, chainConfig, engine, 0)
//	//defer w.close()
//
//	var (
//		taskCh    = make(chan struct{}, 2)
//		taskIndex int
//	)
//
//	checkEqual := func(t *testing.T, task *task, index int) {
//		receiptLen, balance := 0, big.NewInt(0)
//		if index == 1 {
//			receiptLen, balance = 1, big.NewInt(1000)
//		}
//		if len(task.receipts) != receiptLen {
//			t.Errorf("receipt number mismatch: have %d, want %d", len(task.receipts), receiptLen)
//		}
//		if task.state.GetBalance(testUserAddress).Cmp(balance) != 0 {
//			t.Errorf("account balance mismatch: have %d, want %d", task.state.GetBalance(testUserAddress), balance)
//		}
//	}
//
//	w.newTaskHook = func(task *task) {
//		if task.block.NumberU64() == 1 {
//			checkEqual(t, task, taskIndex)
//			taskIndex += 1
//			taskCh <- struct{}{}
//		}
//	}
//	w.fullTaskHook = func() {
//		time.Sleep(100 * time.Millisecond)
//	}
//
//	// Ensure worker has finished initialization
//	for {
//		b := w.pendingBlock()
//		if b != nil && b.NumberU64() == 1 {
//			break
//		}
//	}
//
//	w.start()
//	for i := 0; i < 2; i += 1 {
//		select {
//		case <-taskCh:
//		case <-time.NewTimer(time.Second).C:
//			t.Error("new task timeout")
//		}
//	}
//}

//func TestStreamUncleBlock(t *testing.T) {
//	ethash := ethash.NewFaker()
//	defer ethash.Close()
//
//	w, b := newTestWorker(t, ethashChainConfig, ethash, 1)
//	defer w.close()
//
//	var taskCh = make(chan struct{})
//
//	taskIndex := 0
//	w.newTaskHook = func(task *task) {
//		if task.block.NumberU64() == 2 {
//			if taskIndex == 2 {
//				have := task.block.Header().UncleHash
//				want := types.CalcUncleHash([]*types.Header{b.uncleBlock.Header()})
//				if have != want {
//					t.Errorf("uncle hash mismatch: have %s, want %s", have.Hex(), want.Hex())
//				}
//			}
//			taskCh <- struct{}{}
//			taskIndex += 1
//		}
//	}
//	w.skipSealHook = func(task *task) bool {
//		return true
//	}
//	w.fullTaskHook = func() {
//		time.Sleep(100 * time.Millisecond)
//	}
//
//	// Ensure worker has finished initialization
//	for {
//		b := w.pendingBlock()
//		if b != nil && b.NumberU64() == 2 {
//			break
//		}
//	}
//	w.start()
//
//	// Ignore the first two works
//	for i := 0; i < 2; i += 1 {
//		select {
//		case <-taskCh:
//		case <-time.NewTimer(time.Second).C:
//			t.Error("new task timeout")
//		}
//	}
//	b.PostChainEvents([]interface{}{core.ChainSideEvent{Block: b.uncleBlock}})
//
//	select {
//	case <-taskCh:
//	case <-time.NewTimer(time.Second).C:
//		t.Error("new task timeout")
//	}
//}

//func TestRegenerateMiningBlockEthash(t *testing.T) {
//	testRegenerateMiningBlock(t, ethashChainConfig, ethash.NewFaker())
//}
//
//func TestRegenerateMiningBlockClique(t *testing.T) {
//	testRegenerateMiningBlock(t, cliqueChainConfig, clique.New(cliqueChainConfig.Clique, ethdb.NewMemDatabase()))
//}

//func testRegenerateMiningBlock(t *testing.T, chainConfig *params.ChainConfig, engine consensus.Engine) {
//	defer engine.Close()
//
//	w, b := newTestWorker(t, chainConfig, engine, 0)
//	defer w.close()
//
//	var taskCh = make(chan struct{})
//
//	taskIndex := 0
//	w.newTaskHook = func(task *task) {
//		if task.block.NumberU64() == 1 {
//			if taskIndex == 2 {
//				receiptLen, balance := 2, big.NewInt(2000)
//				if len(task.receipts) != receiptLen {
//					t.Errorf("receipt number mismatch: have %d, want %d", len(task.receipts), receiptLen)
//				}
//				if task.state.GetBalance(testUserAddress).Cmp(balance) != 0 {
//					t.Errorf("account balance mismatch: have %d, want %d", task.state.GetBalance(testUserAddress), balance)
//				}
//			}
//			taskCh <- struct{}{}
//			taskIndex += 1
//		}
//	}
//	w.skipSealHook = func(task *task) bool {
//		return true
//	}
//	w.fullTaskHook = func() {
//		time.Sleep(100 * time.Millisecond)
//	}
//	// Ensure worker has finished initialization
//	for {
//		b := w.pendingBlock()
//		if b != nil && b.NumberU64() == 1 {
//			break
//		}
//	}
//
//	w.start()
//	// Ignore the first two works
//	for i := 0; i < 2; i += 1 {
//		select {
//		case <-taskCh:
//		case <-time.NewTimer(time.Second).C:
//			t.Error("new task timeout")
//		}
//	}
//	b.txPool.Add(newTxs, true, false)
//	time.Sleep(time.Second)
//
//	select {
//	case <-taskCh:
//	case <-time.NewTimer(time.Second).C:
//		t.Error("new task timeout")
//	}
//}
//
//func TestAdjustIntervalEthash(t *testing.T) {
//	testAdjustInterval(t, ethashChainConfig, ethash.NewFaker())
//}
//
//func TestAdjustIntervalClique(t *testing.T) {
//	testAdjustInterval(t, cliqueChainConfig, clique.New(cliqueChainConfig.Clique, ethdb.NewMemDatabase()))
//}
//
//func testAdjustInterval(t *testing.T, chainConfig *params.ChainConfig, engine consensus.Engine) {
//	defer engine.Close()
//
//	w, _ := newTestWorker(t, chainConfig, engine, 0)
//	defer w.close()
//
//	w.skipSealHook = func(task *task) bool {
//		return true
//	}
//	w.fullTaskHook = func() {
//		time.Sleep(100 * time.Millisecond)
//	}
//	var (
//		progress = make(chan struct{}, 10)
//		result   = make([]float64, 0, 10)
//		index    = 0
//		start    = false
//	)
//	w.resubmitHook = func(minInterval time.Duration, recommitInterval time.Duration) {
//		// Short circuit if interval checking hasn't started.
//		if !start {
//			return
//		}
//		var wantMinInterval, wantRecommitInterval time.Duration
//
//		switch index {
//		case 0:
//			wantMinInterval, wantRecommitInterval = 3*time.Second, 3*time.Second
//		case 1:
//			origin := float64(3 * time.Second.Nanoseconds())
//			estimate := origin*(1-intervalAdjustRatio) + intervalAdjustRatio*(origin/0.8+intervalAdjustBias)
//			wantMinInterval, wantRecommitInterval = 3*time.Second, time.Duration(estimate)*time.Nanosecond
//		case 2:
//			estimate := result[index-1]
//			min := float64(3 * time.Second.Nanoseconds())
//			estimate = estimate*(1-intervalAdjustRatio) + intervalAdjustRatio*(min-intervalAdjustBias)
//			wantMinInterval, wantRecommitInterval = 3*time.Second, time.Duration(estimate)*time.Nanosecond
//		case 3:
//			wantMinInterval, wantRecommitInterval = time.Second, time.Second
//		}
//
//		// Check interval
//		if minInterval != wantMinInterval {
//			t.Errorf("resubmit min interval mismatch: have %v, want %v ", minInterval, wantMinInterval)
//		}
//		if recommitInterval != wantRecommitInterval {
//			t.Errorf("resubmit interval mismatch: have %v, want %v", recommitInterval, wantRecommitInterval)
//		}
//		result = append(result, float64(recommitInterval.Nanoseconds()))
//		index += 1
//		progress <- struct{}{}
//	}
//	// Ensure worker has finished initialization
//	for {
//		b := w.pendingBlock()
//		if b != nil && b.NumberU64() == 1 {
//			break
//		}
//	}
//
//	w.start()
//
//	time.Sleep(time.Second)
//
//	start = true
//	w.setRecommitInterval(3 * time.Second)
//	select {
//	case <-progress:
//	case <-time.NewTimer(time.Second).C:
//		t.Error("interval reset timeout")
//	}
//
//	w.resubmitAdjustCh <- &intervalAdjust{inc: true, ratio: 0.8}
//	select {
//	case <-progress:
//	case <-time.NewTimer(time.Second).C:
//		t.Error("interval reset timeout")
//	}
//
//	w.resubmitAdjustCh <- &intervalAdjust{inc: false}
//	select {
//	case <-progress:
//	case <-time.NewTimer(time.Second).C:
//		t.Error("interval reset timeout")
//	}
//
//	w.setRecommitInterval(500 * time.Millisecond)
//	select {
//	case <-progress:
//	case <-time.NewTimer(time.Second).C:
//		t.Error("interval reset timeout")
//	}
//}
