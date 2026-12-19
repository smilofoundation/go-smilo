package eth

import (
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/eth/downloader"
	"go-smilo/src/blockchain/smilobft/eth/protocols/eth"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// sealedTestHandler is a node of a chain whose validators vote, with its own `blocks` blocks after the common genesis.
func sealedTestHandler(t *testing.T, blocks int, coinbase common.Address) *testHandler {
	t.Helper()
	config := *params.TestChainConfig
	config.HotStuff = &params.HotStuffConfig{ValidatorVoteBlock: big.NewInt(1)}
	db := rawdb.NewMemoryDatabase()
	genesis := (&core.Genesis{Config: &config}).MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := core.NewBlockChain(db, nil, &config, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	bs, _ := core.GenerateChain(&config, genesis, ethash.NewFaker(), db, blocks, func(i int, b *core.BlockGen) { b.SetCoinbase(coinbase) })
	if _, err := chain.InsertChain(types.Blocks(bs)); err != nil {
		t.Fatal(err)
	}
	txpool := newTestTxPool()
	handler, err := newHandler(&handlerConfig{Database: db, Chain: chain, TxPool: txpool, Network: 1, Sync: downloader.FullSync, BloomCache: 1})
	if err != nil {
		t.Fatal(err)
	}
	handler.Start(1000)
	return &testHandler{db: db, chain: chain, txpool: txpool, handler: handler}
}

// A peer with a longer chain which drops a sealed block of this node: the chain is not taken and the peer is dropped, so
// that it is not chosen for every sync from then on.
func TestPeerWithRefusedChainIsDropped(t *testing.T) {
	local := sealedTestHandler(t, 10, common.Address{1})
	defer local.close()
	other := sealedTestHandler(t, 64, common.Address{2})
	defer other.close()
	head := local.chain.CurrentBlock().Hash()

	caps := []p2p.Cap{{Name: "eth", Version: eth.ETH68}}
	localPipe, otherPipe := p2p.MsgPipe()
	defer localPipe.Close()
	defer otherPipe.Close()
	// the pipe is closed when the node disconnects the peer
	peerOfLocal := eth.NewPeer(eth.ETH68, p2p.NewPeerPipe(enode.ID{2}, "", caps, localPipe), localPipe, local.txpool)
	peerOfOther := eth.NewPeer(eth.ETH68, p2p.NewPeerPipe(enode.ID{1}, "", caps, otherPipe), otherPipe, other.txpool)
	defer peerOfLocal.Close()
	defer peerOfOther.Close()
	go local.handler.runEthPeer(peerOfLocal, func(peer *eth.Peer) error { return eth.Handle((*ethHandler)(local.handler), peer) })
	go other.handler.runEthPeer(peerOfOther, func(peer *eth.Peer) error { return eth.Handle((*ethHandler)(other.handler), peer) })

	connected := false
	for deadline := time.Now().Add(forceSyncCycle / 2); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		n := local.handler.peers.len()
		connected = connected || n == 1
		if connected && n == 0 {
			if got := local.chain.CurrentBlock().Hash(); got != head {
				t.Fatalf("the refused chain was taken: head %x", got)
			}
			return
		}
	}
	t.Fatalf("the peer is still there (was connected: %v, peers %d)", connected, local.handler.peers.len())
}
