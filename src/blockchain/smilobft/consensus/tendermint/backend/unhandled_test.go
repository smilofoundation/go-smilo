package backend

import (
	"context"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/core/message"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A drain which has been told to stop must leave the messages queued: it used to
// take one out, find that it should stop, and drop it.
func TestStoppedDrainKeepsUnhandledMessages(t *testing.T) {
	_, backend := newBlockChain(1)
	require.NoError(t, backend.Close())

	for i := byte(0); i < 3; i++ {
		handled, err := backend.HandleMsg(common.Address{i}, makeMsg(message.PrevoteNetworkMsg, []byte{i}), nil)
		require.True(t, handled)
		require.NoError(t, err)
	}

	stopped, cancel := context.WithCancel(context.Background())
	cancel()
	backend.HandleUnhandledMsgs(stopped)

	queued := 0
	for backend.pendingMessages.Dequeue() != nil {
		queued++
	}
	assert.Equal(t, 3, queued)
}
