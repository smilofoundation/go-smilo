package miner

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/eth/downloader"
	"go-smilo/src/blockchain/smilobft/params"
)

// startCountingEngine is a BFT engine (to the worker) which counts how often it is started.
type startCountingEngine struct {
	consensus.Engine
	starts int32
}

func (e *startCountingEngine) Start(context.Context, consensus.ChainReader, func() *types.Block, func(common.Hash) bool) error {
	atomic.AddInt32(&e.starts, 1)
	return nil
}

func (e *startCountingEngine) Stop() error { return nil }

// Seal never seals: these tests are about starting the engine, not about mining blocks (the worker's
// own goroutines would race with the test over the state they build).
func (e *startCountingEngine) Seal(_ consensus.ChainReader, _ *types.Block, stop <-chan struct{}) (*types.Block, error) {
	<-stop
	return nil, errors.New("sealing stopped")
}

func newCountingMiner(t *testing.T) (*Miner, *startCountingEngine) {
	t.Helper()
	backend := newTestWorkerBackend(t, ethashChainConfig, ethash.NewFaker(), 0)
	engine := &startCountingEngine{Engine: ethash.NewFaker()}
	m := New(backend, testConfig, ethashChainConfig, new(cmn.TypeMux), engine, nil, minBlocksEmptyMining)
	t.Cleanup(m.Close)
	return m, engine
}

// A validator is started by the node (--mine) and by the head event loop within a few milliseconds
// of each other: the engine must be started once, or the node panics ("started engine"). This was seen
// in the Docker specs (TDM-01-02).
func TestConcurrentStartsStartTheEngineOnce(t *testing.T) {
	m, engine := newCountingMiner(t)

	const callers = 16
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			m.Start(testBankAddress)
		}()
	}
	close(start)
	wg.Wait()

	if got := atomic.LoadInt32(&engine.starts); got != 1 {
		t.Fatalf("the engine was started %d times by %d concurrent starts, want 1", got, callers)
	}
	if !m.Mining() {
		t.Fatal("the miner is not mining")
	}
}

// Stopping and starting again still starts the engine again.
func TestStartAfterStopStartsTheEngineAgain(t *testing.T) {
	m, engine := newCountingMiner(t)

	m.Start(testBankAddress)
	m.Start(testBankAddress) // already mining: no second start
	m.Stop()
	if m.Mining() {
		t.Fatal("the miner is mining after Stop")
	}
	m.Start(testBankAddress)

	if got := atomic.LoadInt32(&engine.starts); got != 2 {
		t.Fatalf("the engine was started %d times, want 2 (one per Start after a Stop)", got)
	}
}

// newTendermintMiner is a miner of a Tendermint chain (it waits for the chain sync before it starts the engine).
func newTendermintMiner(t *testing.T) (*Miner, *startCountingEngine, *cmn.TypeMux) {
	t.Helper()
	backend := newTestWorkerBackend(t, ethashChainConfig, ethash.NewFaker(), 0)
	engine := &startCountingEngine{Engine: ethash.NewFaker()}
	chainConfig := *ethashChainConfig
	chainConfig.Tendermint = &params.TendermintConfig{}
	mux := new(cmn.TypeMux)
	m := New(backend, testConfig, &chainConfig, mux, engine, nil, minBlocksEmptyMining)
	t.Cleanup(m.Close)
	return m, engine, mux
}

// postUntil posts an event until the condition holds: the miner subscribes to the downloader events in its own
// goroutine, an event posted before that is lost.
func postUntil(t *testing.T, mux *cmn.TypeMux, event interface{}, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("the condition did not hold after the event")
		}
		mux.Post(event)
		time.Sleep(10 * time.Millisecond)
	}
}

// A validator of a Tendermint chain does not start the consensus engine before the node is in sync with its peers
// (Autonity 0.13.0): a validator which restarted would vote on a chain it has not caught up with. A failed sync does
// not start it either; the end of a sync, or the news that there is nothing to sync, does.
func TestTendermintMinerWaitsForTheChainSync(t *testing.T) {
	m, engine, mux := newTendermintMiner(t)
	started := func() bool { return atomic.LoadInt32(&engine.starts) == 1 }

	m.Start(testBankAddress)
	if atomic.LoadInt32(&engine.starts) != 0 || m.Mining() {
		t.Fatal("the engine started before the chain sync")
	}

	// a sync which starts and fails does not let it start
	for i := 0; i < 20; i++ {
		mux.Post(downloader.StartEvent{})
		mux.Post(downloader.FailedEvent{Err: errors.New("no peers")})
		time.Sleep(5 * time.Millisecond)
	}
	if atomic.LoadInt32(&engine.starts) != 0 || m.Mining() {
		t.Fatal("the engine started after a failed sync")
	}

	postUntil(t, mux, downloader.SyncedEvent{}, started)
	if !m.Mining() {
		t.Fatal("the miner does not mine after the sync")
	}
}

// A node which is told to mine (--mine, miner_start) and a network of one node, which has nobody to sync with,
// start at once.
func TestTendermintMinerForceStart(t *testing.T) {
	m, engine, _ := newTendermintMiner(t)

	m.ForceStart(testBankAddress)
	if atomic.LoadInt32(&engine.starts) != 1 || !m.Mining() {
		t.Fatalf("the engine was started %d times, mining: %v", atomic.LoadInt32(&engine.starts), m.Mining())
	}
}

// The other engines do not wait: their miner starts at once (and stops while the node syncs, as before).
func TestMinerOfOtherChainsStartsAtOnce(t *testing.T) {
	m, engine := newCountingMiner(t)

	m.Start(testBankAddress)
	if atomic.LoadInt32(&engine.starts) != 1 || !m.Mining() {
		t.Fatalf("the engine was started %d times, mining: %v", atomic.LoadInt32(&engine.starts), m.Mining())
	}
}

// The first sync event of a node can be posted the moment the miner exists: the node has its peers and nothing to
// sync, and the eth handler posts downloader.SyncedEvent once. The miner has to be listening by then, or the validator
// never starts its consensus engine (until a later sync, 35 seconds on: the live tests had one validator of three
// starting late, and their hooks failed).
func TestTendermintMinerSeesTheSyncEventPostedAtOnce(t *testing.T) {
	// with one P the goroutine of a new miner does not run before the test goroutine blocks: the worst case of a
	// busy machine, every time
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))

	const miners = 30
	lost := 0
	for i := 0; i < miners; i++ {
		m, engine, mux := newTendermintMiner(t)
		mux.Post(downloader.SyncedEvent{})
		m.Start(testBankAddress)

		deadline := time.Now().Add(2 * time.Second)
		for atomic.LoadInt32(&engine.starts) != 1 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if atomic.LoadInt32(&engine.starts) != 1 {
			lost++
		}
	}
	if lost > 0 {
		t.Fatalf("%d of %d miners never started their engine after a sync event posted right after New", lost, miners)
	}
}
