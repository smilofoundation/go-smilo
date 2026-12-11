package eth

import (
	"errors"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/forkid"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/trie"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// The node speaks eth/69 next to eth/68, as go-ethereum 1.17 does (it speaks only 69 and newer).
func TestVersionsOfEth(t *testing.T) {
	assert.Equal(t, []uint{ETH69, ETH68}, ProtocolVersions)
	assert.Equal(t, uint64(17), protocolLengths[ETH68])
	assert.Equal(t, uint64(18), protocolLengths[ETH69], "eth/69 adds the block range update, code 0x11")
}

// A handshake of eth/69 has no total difficulty: it carries the range of blocks, which must be valid.
func TestHandshake69(t *testing.T) {
	t.Parallel()

	backend := newTestBackend(3)
	defer backend.close()

	var (
		genesis = backend.chain.Genesis()
		head    = backend.chain.CurrentBlock()
		forkID  = forkid.NewID(backend.chain.Config(), backend.chain.Genesis(), backend.chain.CurrentHeader().Number.Uint64(), backend.chain.CurrentHeader().Time)
		own     = BlockRangeUpdatePacket{LatestBlock: head.Number.Uint64(), LatestBlockHash: head.Hash()}
		good    = StatusPacket69{ProtocolVersion: ETH69, NetworkID: 1, Genesis: genesis.Hash(), ForkID: forkID, EarliestBlock: 0, LatestBlock: 7, LatestBlockHash: common.Hash{7}}
	)
	with := func(change func(*StatusPacket69)) StatusPacket69 {
		s := good
		change(&s)
		return s
	}
	tests := []struct {
		name string
		code uint64
		data interface{}
		want error
	}{
		{"no status", TransactionsMsg, []interface{}{}, errNoStatusMsg},
		{"version", StatusMsg, with(func(s *StatusPacket69) { s.ProtocolVersion = ETH68 }), errProtocolVersionMismatch},
		{"network", StatusMsg, with(func(s *StatusPacket69) { s.NetworkID = 999 }), errNetworkIDMismatch},
		{"genesis", StatusMsg, with(func(s *StatusPacket69) { s.Genesis = common.Hash{3} }), errGenesisMismatch},
		{"fork id", StatusMsg, with(func(s *StatusPacket69) { s.ForkID = forkid.ID{Hash: [4]byte{0, 1, 2, 3}} }), errForkIDRejected},
		{"earliest above latest", StatusMsg, with(func(s *StatusPacket69) { s.EarliestBlock = 8 }), errInvalidBlockRange},
		{"no latest hash", StatusMsg, with(func(s *StatusPacket69) { s.LatestBlockHash = common.Hash{} }), errInvalidBlockRange},
		{"fine", StatusMsg, good, nil},
	}
	for _, test := range tests {
		app, net := p2p.MsgPipe()
		peer := NewPeer(ETH69, p2p.NewPeer(enode.ID{}, "peer", nil), net, nil)

		go p2p.Send(app, test.code, test.data)
		// the node's own status goes to the other side of the pipe: take it, as the remote would
		go func() {
			if msg, err := app.ReadMsg(); err == nil {
				msg.Discard()
			}
		}()
		err := peer.Handshake(1, nil, common.Hash{}, genesis.Hash(), forkID, forkid.NewFilter(backend.chain), own)
		if test.want == nil {
			require.NoError(t, err, test.name)
			number, ok := peer.LatestBlock()
			assert.True(t, ok)
			assert.Equal(t, uint64(7), number)
			hash, td := peer.Head()
			assert.Equal(t, common.Hash{7}, hash)
			assert.Equal(t, big.NewInt(8), td, "the total difficulty of a peer of eth/69 is its latest block plus one")
		} else {
			assert.True(t, errors.Is(err, test.want), "%s: have %v, want %v", test.name, err, test.want)
		}
		peer.Close()
		app.Close()
		net.Close()
	}
}

// An eth/69 peer says the status of its own chain with the same fields as ours.
func TestHandshake69SendsTheRange(t *testing.T) {
	backend := newTestBackend(3)
	defer backend.close()

	app, net := p2p.MsgPipe()
	defer app.Close()
	defer net.Close()
	peer := NewPeer(ETH69, p2p.NewPeer(enode.ID{}, "peer", nil), net, nil)
	defer peer.Close()

	genesis := backend.chain.Genesis()
	head := backend.chain.CurrentBlock()
	forkID := forkid.NewID(backend.chain.Config(), genesis, head.Number.Uint64(), head.Time)
	own := BlockRangeUpdatePacket{EarliestBlock: 0, LatestBlock: head.Number.Uint64(), LatestBlockHash: head.Hash()}

	sent := make(chan StatusPacket69, 1)
	go func() {
		msg, err := app.ReadMsg()
		if err != nil {
			return
		}
		var s StatusPacket69
		if msg.Decode(&s) == nil {
			sent <- s
		}
		p2p.Send(app, StatusMsg, &StatusPacket69{ProtocolVersion: ETH69, NetworkID: 1, Genesis: genesis.Hash(), ForkID: forkID, LatestBlock: 1, LatestBlockHash: common.Hash{1}})
	}()
	require.NoError(t, peer.Handshake(1, nil, common.Hash{}, genesis.Hash(), forkID, forkid.NewFilter(backend.chain), own))
	select {
	case s := <-sent:
		assert.Equal(t, uint32(ETH69), s.ProtocolVersion)
		assert.Equal(t, own.LatestBlock, s.LatestBlock)
		assert.Equal(t, own.LatestBlockHash, s.LatestBlockHash)
		assert.Equal(t, genesis.Hash(), s.Genesis)
	case <-time.After(5 * time.Second):
		t.Fatal("no status sent")
	}
}

func testReceipts() types.Receipts {
	addr := common.Address{1}
	log := &types.Log{Address: addr, Topics: []common.Hash{{1}, {2}}, Data: []byte{0xde, 0xad}}
	return types.Receipts{
		{Type: types.LegacyTxType, Status: types.ReceiptStatusSuccessful, CumulativeGasUsed: 21000, Logs: []*types.Log{log}},
		{Type: types.DynamicFeeTxType, Status: types.ReceiptStatusFailed, CumulativeGasUsed: 50000, Logs: []*types.Log{}},
		{Type: types.AccessListTxType, Status: types.ReceiptStatusSuccessful, CumulativeGasUsed: 90000, Logs: []*types.Log{log, log}},
		{Type: types.LegacyTxType, PostState: crypto.Keccak256([]byte("root")), CumulativeGasUsed: 100000, Logs: []*types.Log{}},
	}
}

// Receipts go without their bloom in eth/69, and the receiver computes it: the receipts root the receiver derives
// is the one of the block.
func TestReceipts69RoundTrip(t *testing.T) {
	receipts := testReceipts()
	for _, r := range receipts {
		r.Bloom = types.CreateBloom(r)
	}
	root := types.DeriveSha(receipts, trie.NewStackTrie(nil))

	encoded, err := encodeReceipts69(receipts)
	require.NoError(t, err)

	// the wire form has no bloom: 4 fields, the first the transaction type
	var wire []rlp.RawValue
	require.NoError(t, rlp.DecodeBytes(encoded, &wire))
	require.Len(t, wire, len(receipts))
	for i, raw := range wire {
		content, _, err := rlp.SplitList(raw)
		require.NoError(t, err)
		fields := 0
		for len(content) > 0 {
			_, _, content, err = rlp.Split(content)
			require.NoError(t, err)
			fields++
		}
		assert.Equal(t, 4, fields, "receipt %d is [txType, postStateOrStatus, cumulativeGasUsed, logs]", i)
	}
	// a typed receipt is smaller than its consensus encoding by the 256 bytes of the bloom, plus the prefix byte
	consensusBytes, err := receipts[0].MarshalBinary()
	require.NoError(t, err)
	assert.Less(t, len(wire[0]), len(consensusBytes)-200)

	var decoded [][]*receipt69
	require.NoError(t, rlp.DecodeBytes(mustList(t, encoded), &decoded))
	back, err := receiptsOf69(decoded)
	require.NoError(t, err)
	require.Len(t, back, 1)
	require.Len(t, back[0], len(receipts))
	for i := range receipts {
		assert.Equal(t, receipts[i].Type, back[0][i].Type, i)
		assert.Equal(t, receipts[i].Status, back[0][i].Status, i)
		assert.Equal(t, receipts[i].PostState, back[0][i].PostState, i)
		assert.Equal(t, receipts[i].CumulativeGasUsed, back[0][i].CumulativeGasUsed, i)
		assert.Equal(t, receipts[i].Bloom, back[0][i].Bloom, "bloom of receipt %d", i)
		assert.Equal(t, len(receipts[i].Logs), len(back[0][i].Logs), i)
	}
	assert.Equal(t, root, types.DeriveSha(types.Receipts(back[0]), trie.NewStackTrie(nil)))
}

// wraps one encoded block of receipts as the list of blocks of a response
func mustList(t *testing.T, block rlp.RawValue) []byte {
	out, err := rlp.EncodeToBytes([]rlp.RawValue{block})
	require.NoError(t, err)
	return out
}

func TestReceipts69Refuses(t *testing.T) {
	for name, r := range map[string]*receipt69{
		"type above 0x7f": {TxType: 0x80, PostStateOrStatus: status69Success},
		"status of 2":     {PostStateOrStatus: []byte{0x02}},
		"short root":      {PostStateOrStatus: make([]byte, 31)},
	} {
		_, err := r.receipt()
		assert.Error(t, err, name)
	}
}

// A node serves the receipts of eth/69 in the new form, and they decode to the receipts of the chain.
func TestGetBlockReceipts69(t *testing.T) {
	t.Parallel()

	key, _ := crypto.HexToECDSA("8a1f9a8f95be41cd7ccb6168179afb4504aefe388d1e14474d32c45c72ce7b7a")
	to := crypto.PubkeyToAddress(key.PublicKey)
	signer := types.HomesteadSigner{}
	generator := func(i int, block *core.BlockGen) {
		tx, _ := types.SignTx(types.NewTransaction(block.TxNonce(testAddr), to, big.NewInt(1_000_000_000_000_000), params.TxGas, block.BaseFee(), nil), signer, testKey)
		block.AddTx(tx)
	}
	backend := newTestBackendWithGenerator(3, generator)
	defer backend.close()

	peer, _ := newTestPeer("peer", ETH69, backend)
	defer peer.close()

	var (
		hashes   []common.Hash
		receipts [][]*receipt69
	)
	for i := uint64(0); i <= backend.chain.CurrentBlock().Number.Uint64(); i++ {
		block := backend.chain.GetBlockByNumber(i)
		hashes = append(hashes, block.Hash())
		var list []*receipt69
		for _, r := range backend.chain.GetReceiptsByHash(block.Hash()) {
			list = append(list, newReceipt69(r))
		}
		receipts = append(receipts, list)
	}
	require.NotEmpty(t, receipts[1], "the test chain has transactions")

	p2p.Send(peer.app, GetReceiptsMsg, &GetReceiptsPacket{RequestId: 5, GetReceiptsRequest: hashes})
	if err := p2p.ExpectMsg(peer.app, ReceiptsMsg, &ReceiptsPacket69{RequestId: 5, Receipts: receipts}); err != nil {
		t.Errorf("receipts mismatch: %v", err)
	}
}

// An eth/69 peer which tells its block range is known by it; a range which is not valid ends the connection.
func TestBlockRangeUpdate(t *testing.T) {
	t.Parallel()

	backend := newTestBackend(1)
	defer backend.close()
	peer, errc := newTestPeer("peer", ETH69, backend)
	defer peer.close()

	require.NoError(t, p2p.Send(peer.app, BlockRangeUpdateMsg, &BlockRangeUpdatePacket{LatestBlock: 42, LatestBlockHash: common.Hash{42}}))
	deadline := time.Now().Add(5 * time.Second)
	for {
		if number, _ := peer.LatestBlock(); number == 42 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the block range update was not taken")
		}
		time.Sleep(10 * time.Millisecond)
	}
	hash, td := peer.Head()
	assert.Equal(t, common.Hash{42}, hash)
	assert.Equal(t, big.NewInt(43), td)

	require.NoError(t, p2p.Send(peer.app, BlockRangeUpdateMsg, &BlockRangeUpdatePacket{EarliestBlock: 9, LatestBlock: 1, LatestBlockHash: common.Hash{1}}))
	select {
	case err := <-errc:
		assert.True(t, errors.Is(err, errInvalidBlockRange), "have %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("an invalid block range did not end the connection")
	}
}

// eth/69 has no block announcements: a peer which sends one is dropped, and the node sends none.
func TestNoBlockAnnouncementsOnEth69(t *testing.T) {
	t.Parallel()

	backend := newTestBackend(1)
	defer backend.close()
	peer, errc := newTestPeer("peer", ETH69, backend)
	defer peer.close()

	require.NoError(t, p2p.Send(peer.app, NewBlockHashesMsg, &NewBlockHashesPacket{{Hash: common.Hash{1}, Number: 1}}))
	select {
	case err := <-errc:
		assert.True(t, errors.Is(err, errInvalidMsgCode), "have %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("the announcement was not refused")
	}
	// and the node sends nothing of the kind: these are no-ops on an eth/69 peer
	assert.NoError(t, peer.SendNewBlockHashes([]common.Hash{{1}}, []uint64{1}))
	assert.NoError(t, peer.SendNewBlock(backend.chain.GetBlockByNumber(1), nil))
}

// The code 0x11 is the block range update on eth/69, and it is never the engine's: the engines which used it on eth
// (Sport, SportDAO, Istanbul) have a capability of their own now.
func TestBlockRangeUpdateIsNotForTheEngine(t *testing.T) {
	t.Parallel()

	db := rawdb.NewMemoryDatabase()
	(&core.Genesis{Config: params.TestChainConfig}).MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	engine := newMessageEngine("istanbul", 1)
	chain, err := core.NewBlockChain(db, nil, params.TestChainConfig, engine, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	backend := newTestBackend(1)
	defer backend.close()
	backend.chain = chain

	// a peer with a public key (the engine takes the address of the node) and the engine of the chain, as
	// MakeProtocols makes it
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	node := enode.NewV4(&key.PublicKey, net.IP{127, 0, 0, 1}, 30303, 30303)
	app, rw := p2p.MsgPipe()
	defer app.Close()
	peer := NewPeer(ETH69, p2p.NewPeerWithNode(node, "peer", nil), rw, backend.TxPool())
	peer.engine = engine
	defer peer.Close()
	go Handle(backend, peer)

	require.NoError(t, p2p.Send(app, BlockRangeUpdateMsg, &BlockRangeUpdatePacket{LatestBlock: 3, LatestBlockHash: common.Hash{3}}))
	deadline := time.Now().Add(5 * time.Second)
	for {
		if number, _ := peer.LatestBlock(); number == 3 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the block range update was not taken")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case got := <-engine.received:
		t.Fatalf("the engine got the block range update: %+v", got)
	default:
	}
}
