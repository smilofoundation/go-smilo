package eth

import (
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/consensus/reproposal/reproposaltest"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/eth/downloader"
	"go-smilo/src/blockchain/smilobft/eth/protocols/eth"
	"go-smilo/src/blockchain/smilobft/eth/protocols/snap"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// largeReceiptsHandler is a node with a chain of this many blocks, the third with receipts of 12.5 MiB, which is more than
// a message of eth may be. With no block it is a node which has to sync.
func largeReceiptsHandler(t *testing.T, blocks int) *testHandler {
	db := rawdb.NewMemoryDatabase()
	(&core.Genesis{
		Config:   params.TestChainConfig,
		Alloc:    core.GenesisAlloc{testAddr: {Balance: new(big.Int).Lsh(common.Big1, 100)}},
		GasLimit: 1_000_000_000,
	}).MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := core.NewBlockChain(db, nil, params.TestChainConfig, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	signer := types.LatestSigner(params.TestChainConfig)
	bs, _ := core.GenerateChain(params.TestChainConfig, chain.Genesis(), ethash.NewFaker(), db, blocks, func(i int, gen *core.BlockGen) {
		if i != 2 {
			return
		}
		tx, err := types.SignTx(reproposaltest.LogTx(gen.TxNonce(testAddr), 100, gen.BaseFee()), signer, testKey)
		if err != nil {
			t.Fatal(err)
		}
		gen.AddTx(tx)
	})
	if _, err := chain.InsertChain(bs); err != nil {
		t.Fatal(err)
	}
	txpool := newTestTxPool()
	handler, err := newHandler(&handlerConfig{Database: db, Chain: chain, TxPool: txpool, Network: 1, Sync: downloader.SnapSync, BloomCache: 1})
	if err != nil {
		t.Fatal(err)
	}
	handler.Start(1000)
	return &testHandler{db: db, chain: chain, txpool: txpool, handler: handler}
}

// A node syncs past a block whose receipts fit no message: it fetches them in parts, over the protocols which a node
// runs (eth.MakeProtocols).
func TestSnapSyncPastLargeReceipts68(t *testing.T) { testSnapSyncPastLargeReceipts(t, eth.ETH68) }
func TestSnapSyncPastLargeReceipts69(t *testing.T) { testSnapSyncPastLargeReceipts(t, eth.ETH69) }

func testSnapSyncPastLargeReceipts(t *testing.T, ethVer uint) {
	original := defaultMinSyncPeers
	defaultMinSyncPeers = 2 // the test syncs by hand
	defer func() { defaultMinSyncPeers = original }()

	empty, full := largeReceiptsHandler(t, 0), largeReceiptsHandler(t, 128)
	defer empty.close()
	defer full.close()

	caps := []p2p.Cap{{Name: "eth", Version: ethVer}, {Name: "rcpt", Version: 1}, {Name: "snap", Version: snap.SNAP1}}
	// once for each node, as a node does: the capabilities of one call belong together
	protocols := [2][]p2p.Protocol{
		eth.MakeProtocols((*ethHandler)(empty.handler), 1, nil),
		eth.MakeProtocols((*ethHandler)(full.handler), 1, nil),
	}
	for _, name := range []string{"eth", "rcpt"} {
		var run [2]func(*p2p.Peer, p2p.MsgReadWriter) error
		for i := range protocols {
			for _, proto := range protocols[i] {
				if proto.Name == name && (name == "rcpt" || proto.Version == ethVer) {
					run[i] = proto.Run
				}
			}
			if run[i] == nil {
				t.Fatalf("no protocol %s", name)
			}
		}
		emptyPipe, fullPipe := p2p.MsgPipe()
		defer emptyPipe.Close()
		defer fullPipe.Close()
		// a node sees the other one: the id of the peer pairs the channels of a connection
		go run[0](p2p.NewPeer(enode.ID{1}, "", caps), emptyPipe)
		go run[1](p2p.NewPeer(enode.ID{2}, "", caps), fullPipe)
	}
	emptyPipeSnap, fullPipeSnap := p2p.MsgPipe()
	defer emptyPipeSnap.Close()
	defer fullPipeSnap.Close()
	emptyPeerSnap := snap.NewPeer(snap.SNAP1, p2p.NewPeer(enode.ID{1}, "", caps), emptyPipeSnap)
	fullPeerSnap := snap.NewPeer(snap.SNAP1, p2p.NewPeer(enode.ID{2}, "", caps), fullPipeSnap)
	go empty.handler.runSnapExtension(emptyPeerSnap, func(peer *snap.Peer) error {
		return snap.Handle((*snapHandler)(empty.handler), peer)
	})
	go full.handler.runSnapExtension(fullPeerSnap, func(peer *snap.Peer) error {
		return snap.Handle((*snapHandler)(full.handler), peer)
	})
	time.Sleep(250 * time.Millisecond)

	ourBlock := empty.handler.chain.CurrentSnapBlock()
	ourNumber, ourTD := ourBlock.Number.Uint64(), empty.handler.chain.GetTd(ourBlock.Hash(), ourBlock.Number.Uint64())
	op := peerToSyncOp(downloader.SnapSync, empty.handler.peers.peerWithHighestTD(ourNumber, ourTD), ourNumber, ourTD)
	done := make(chan error, 1)
	go func() { done <- empty.handler.doSync(op) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal("sync failed:", err)
		}
	case <-time.After(time.Minute):
		t.Fatalf("the sync does not end: at block %d", empty.chain.CurrentSnapBlock().Number)
	}
	if head := empty.chain.CurrentBlock().Number.Uint64(); head != 128 {
		t.Fatalf("head at %d", head)
	}
	receipts := empty.chain.GetReceiptsByHash(full.chain.GetBlockByNumber(3).Hash())
	if len(receipts) != 1 || len(receipts[0].Logs) != 100 {
		t.Fatalf("the receipts of the large block did not arrive: %d", len(receipts))
	}
}
