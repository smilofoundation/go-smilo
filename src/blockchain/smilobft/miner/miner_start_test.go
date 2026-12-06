package miner

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/types"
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
