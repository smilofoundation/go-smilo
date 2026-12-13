package backend

import (
	"bytes"
	"context"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/p2p"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A drain which has been told to stop must leave the messages queued: it used to
// take one out, find that it should stop, and drop it.
func TestStoppedDrainKeepsUnhandledMessages(t *testing.T) {
	chain, backend := newBlockChain(1)
	require.NoError(t, backend.Close())
	member := chain.Genesis().Header().Epoch.Committee.Members[0]

	for i := byte(0); i < 3; i++ {
		// valid prevotes of a height far ahead: kept, not relayed
		vote := message.NewPrevote(0, 1_000_000+uint64(i), common.Hash{}, backend.Sign, &member, 1)
		handled, err := backend.HandleMsg(common.Address{i}, p2p.Msg{Code: message.PrevoteNetworkMsg, Size: uint32(len(vote.Payload())), Payload: bytes.NewReader(vote.Payload())}, nil) // #nosec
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
