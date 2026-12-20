package chainedhotstuff

import (
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/stretchr/testify/require"
)

// Start holds the lock of the backend while the core starts, and a core whose high QC is a block the chain does not have asks the
// validators for it there: the send must not need that lock. Before, the node never finished its start (found by a validator which
// came back after its private transaction manager had been down: its safety data was ahead of its chain).
func TestASendDoesNotNeedTheLockOfStart(t *testing.T) {
	b := &Backend{logger: log.New()}
	b.done, b.queues = make(chan struct{}), map[common.Address]chan []byte{}

	b.mu.Lock()
	sent := make(chan error, 1)
	go func() { sent <- b.enqueue(common.Address{1}, []byte{1}) }()
	select {
	case err := <-sent:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		b.mu.Unlock()
		t.Fatal("the send waits for the lock which Start holds")
	}
	b.mu.Unlock()

	// Stop ends the loop of the queue
	require.NoError(t, b.Stop())
}
