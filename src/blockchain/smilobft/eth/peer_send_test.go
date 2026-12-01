package eth

import (
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// A peer which can't be written to is removed. The goroutine which sends to it
// ends, and queueing more transactions for it would block the caller.
func TestPeerRemovedWhenSendingFails(t *testing.T) {
	tx := types.NewTransaction(0, common.Address{}, big.NewInt(0), 21000, big.NewInt(0), nil)
	block := types.NewBlockWithHeader(&types.Header{Number: big.NewInt(1)})

	for name, send := range map[string]func(*peer){
		"transactions":  func(p *peer) { p.AsyncSendTransactions([]common.Hash{tx.Hash()}) },
		"announcements": func(p *peer) { p.AsyncSendPooledTransactionHashes([]common.Hash{tx.Hash()}) },
		"blocks":        func(p *peer) { p.AsyncSendNewBlockHash(block) },
	} {
		app, net := p2p.MsgPipe()
		app.Close() // every write fails

		p := newPeer(eth65, p2p.NewPeer(enode.ID{1}, "peer", nil), net, func(common.Hash) *types.Transaction { return tx })
		removed := make(chan string, 1)
		peers := newPeerSet()
		require.NoError(t, peers.Register(p, func(id string) { removed <- id }), name)

		send(p)
		select {
		case id := <-removed:
			assert.Equal(t, p.id, id, name)
		case <-time.After(5 * time.Second):
			t.Errorf("%s: the peer was not removed", name)
		}
		p.close()
	}
}
