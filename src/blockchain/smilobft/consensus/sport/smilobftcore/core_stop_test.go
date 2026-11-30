package smilobftcore

import (
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/sport"
)

// heldBackend can hold the engine inside the handling of an event, so that it
// is stopped while it is busy.
type heldBackend struct {
	*testSystemBackend
	hold    int32
	held    chan struct{}
	release chan struct{}
}

func (b *heldBackend) LastBlockProposal() (sport.BlockProposal, common.Address) {
	if atomic.CompareAndSwapInt32(&b.hold, 1, 0) {
		close(b.held)
		<-b.release
	}
	return b.testSystemBackend.LastBlockProposal()
}

// Broadcast drops the message, nobody delivers any here.
func (b *heldBackend) Broadcast(sport.FullnodeSet, []byte) error {
	return nil
}

func newHeldEngine() (*core, *heldBackend) {
	b := &heldBackend{
		testSystemBackend: NewTestSystemWithBackend(4).backends[0],
		held:              make(chan struct{}),
		release:           make(chan struct{}),
	}
	// round changes after 100ms, and never later than 1s
	return New(b, &sport.Config{RequestTimeout: 100, MaxTimeout: 1}).(*core), b
}

// The handler starts a new round change timer while it works. Stop used to stop
// the timer first and wait for the handler second, which left that one running.
func TestStopLeavesNoRoundChangeTimer(t *testing.T) {
	c, b := newHeldEngine()
	require.NoError(t, c.Start())

	// the engine is busy with a round change timeout
	atomic.StoreInt32(&b.hold, 1)
	select {
	case <-b.held:
	case <-time.After(5 * time.Second):
		t.Fatal("no round change timeout")
	}

	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		assert.NoError(t, c.Stop())
	}()
	select {
	case <-stopped:
		t.Fatal("Stop did not wait for the handler")
	case <-time.After(500 * time.Millisecond):
	}
	close(b.release)
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("the engine did not stop")
	}

	timeouts := b.EventMux().Subscribe(timeoutEvent{})
	defer timeouts.Unsubscribe()
	select {
	case <-timeouts.Chan():
		t.Fatal("a stopped engine raised a round change timeout")
	case <-time.After(2 * time.Second):
	}
}

// Stop has to wait for the handler also when it has not run yet. It used to
// return before, and after the next Start two handlers ran on one engine.
func TestStopRightAfterStart(t *testing.T) {
	// with one thread the handler has not run when Stop is called
	defer runtime.GOMAXPROCS(runtime.GOMAXPROCS(1))

	c, _ := newHeldEngine()
	require.NoError(t, c.Start())
	require.NoError(t, c.Stop())
	require.Nil(t, c.current, "Stop returned before the handler had ended")
}
