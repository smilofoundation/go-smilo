package eth

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/private"
	"go-smilo/src/blockchain/smilobft/trie"
	"go-smilo/src/blockchain/smilobft/triedb"
)

type payloadVault struct {
	private.BlackboxVault
	payload []byte
}

func (v *payloadVault) Get([]byte) ([]byte, error) { return v.payload, nil }

// partyBackend is a node which is a party of three private transactions of a block: one whose run reverts, one which logs and one
// which stores a word; and has a public one in it.
func partyBackend(t *testing.T) (*testBackend, *types.Block) {
	saved := private.VaultInstance
	private.VaultInstance = &payloadVault{payload: common.LeftPadBytes([]byte{42}, 32)}
	t.Cleanup(func() { private.VaultInstance = saved })

	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	sender := crypto.PubkeyToAddress(key.PublicKey)
	config := *params.TestChainConfig
	config.IsSmilo, config.IsGas = true, false
	gspec := &core.Genesis{Config: &config, Alloc: core.GenesisAlloc{sender: {Balance: big.NewInt(1000000)}}}
	contracts := []common.Address{{0xde, 0xad}, {0xbe, 0xef}, {0xca, 0xfe}}
	codes := []string{"0x60006000fd", "0x60006000a0", "0x600035600055"} // REVERT, LOG0, SSTORE

	newDB := func() *testBackend {
		db := rawdb.NewMemoryDatabase()
		genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
		sdb := state.NewDatabase(triedb.NewDatabase(db, triedb.HashDefaults), nil)
		privateState, err := state.New(types.EmptyRootHash, sdb)
		require.NoError(t, err)
		for i, c := range contracts {
			privateState.SetCode(c, common.FromHex(codes[i]))
			privateState.SetNonce(c, 1)
		}
		root, err := privateState.Commit(0, true)
		require.NoError(t, err)
		require.NoError(t, sdb.TrieDB().Commit(root, false))
		require.NoError(t, core.WritePrivateStateRoot(db, genesis.Root(), root))
		return &testBackend{db: db}
	}
	gen := newDB()
	blocks, _ := core.GenerateChain(&config, gspec.MustCommit(rawdb.NewMemoryDatabase(), triedb.NewDatabase(rawdb.NewMemoryDatabase(), triedb.HashDefaults)), ethash.NewFaker(), gen.db, 1, func(_ int, block *core.BlockGen) {
		for i, to := range contracts {
			tx := types.NewTransaction(uint64(i), to, new(big.Int), 100000, new(big.Int), []byte{1, 2, 3})
			tx.SetPrivate()
			tx, err := types.SignTx(tx, types.QuorumPrivateTxSigner{}, key)
			require.NoError(t, err)
			block.AddTx(tx)
		}
		tx, err := types.SignTx(types.NewTransaction(3, common.Address{9}, big.NewInt(5), 21000, new(big.Int), nil), types.HomesteadSigner{}, key)
		require.NoError(t, err)
		block.AddTx(tx)
	})
	backend := newDB()
	chain, err := core.NewBlockChain(backend.db, nil, &config, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	_, err = chain.InsertChain(blocks)
	require.NoError(t, err)
	backend.chain = chain
	t.Cleanup(chain.Stop)
	return backend, blocks[0]
}

// A party of a private transaction holds the receipt of its own run, and answers a peer which syncs the receipts with the ones the
// header commits to: the peer checks them against the header and drops a node which sends others (#295).
func TestAPartyAnswersGetReceiptsWithTheReceiptsOfTheHeader(t *testing.T) {
	for _, protocol := range []uint{ETH68, ETH69} {
		protocol := protocol
		t.Run(map[uint]string{ETH68: "eth68", ETH69: "eth69"}[protocol], func(t *testing.T) {
			backend, block := partyBackend(t)
			held := backend.chain.GetReceiptsByHash(block.Hash())
			require.Len(t, held, 4)
			require.NotEqual(t, block.ReceiptHash(), types.DeriveSha(held, trie.NewStackTrie(nil)), "the party holds its own receipts")

			peer, _ := newTestPeer("peer", protocol, backend)
			defer peer.close()
			require.NoError(t, p2p.Send(peer.app, GetReceiptsMsg, &GetReceiptsPacket{RequestId: 7, GetReceiptsRequest: []common.Hash{block.Hash()}}))
			msg, err := peer.app.ReadMsg()
			require.NoError(t, err)
			require.Equal(t, uint64(ReceiptsMsg), msg.Code)

			var got types.Receipts
			if protocol == ETH69 {
				var packet ReceiptsPacket69
				require.NoError(t, msg.Decode(&packet))
				require.Len(t, packet.Receipts, 1)
				decoded, err := receiptsOf69(packet.Receipts)
				require.NoError(t, err)
				got = decoded[0]
			} else {
				var packet ReceiptsPacket
				require.NoError(t, msg.Decode(&packet))
				require.Len(t, packet.ReceiptsResponse, 1)
				got = packet.ReceiptsResponse[0]
			}
			require.Len(t, got, 4)
			assert.Equal(t, block.ReceiptHash(), types.DeriveSha(got, trie.NewStackTrie(nil)), "what the peer gets is what the header commits to")
			assert.Equal(t, uint64(0), backend.chain.GetReceiptsByHash(block.Hash())[0].Status, "and the party still has its own")
		})
	}
}
