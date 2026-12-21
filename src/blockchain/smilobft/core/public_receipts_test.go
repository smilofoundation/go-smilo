package core

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/private"
	"go-smilo/src/blockchain/smilobft/trie"
	"go-smilo/src/blockchain/smilobft/triedb"
)

var (
	revertingContract = common.HexToAddress("0xdead")
	loggingContract   = common.HexToAddress("0xbeef")
)

// receiptsChain is a chain with a block of three private transactions: one whose run reverts, one which logs and one which stores a word, and a
// public one. With a vault which has the payload the node is a party of them, with one which has not it is not.
func receiptsChain(t *testing.T, party bool) (*BlockChain, *types.Block) {
	savedVault := private.VaultInstance
	payloads := map[string][]byte{}
	if party {
		payloads["\x01\x02\x03"] = word(42)
	}
	private.VaultInstance = &keyedVault{payloads: payloads}
	t.Cleanup(func() { private.VaultInstance = savedVault })

	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	sender := crypto.PubkeyToAddress(key.PublicKey)
	config := *params.TestChainConfig
	config.IsSmilo, config.IsGas = true, false
	gspec := &Genesis{Config: &config, Alloc: GenesisAlloc{sender: {Balance: big.NewInt(1000000)}}}

	newDB := func() (ethdb.Database, *types.Block) {
		db := rawdb.NewMemoryDatabase()
		genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
		sdb := state.NewDatabase(triedb.NewDatabase(db, triedb.HashDefaults), nil)
		privateState, err := state.New(types.EmptyRootHash, sdb)
		require.NoError(t, err)
		privateState.SetCode(revertingContract, common.FromHex("0x60006000fd")) // PUSH1 0 PUSH1 0 REVERT
		privateState.SetNonce(revertingContract, 1)
		privateState.SetCode(loggingContract, common.FromHex("0x60006000a0")) // PUSH1 0 PUSH1 0 LOG0
		privateState.SetNonce(loggingContract, 1)
		privateState.SetCode(vaultContract, common.FromHex("0x600035600055"))
		privateState.SetNonce(vaultContract, 1)
		root, err := privateState.Commit(0, true)
		require.NoError(t, err)
		require.NoError(t, sdb.TrieDB().Commit(root, false))
		require.NoError(t, WritePrivateStateRoot(db, genesis.Root(), root))
		return db, genesis
	}
	genDB, genesis := newDB()
	blocks, _ := GenerateChain(&config, genesis, ethash.NewFaker(), genDB, 1, func(_ int, block *BlockGen) {
		for i, to := range []common.Address{revertingContract, loggingContract, vaultContract} {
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
	db, _ := newDB()
	chain, err := NewBlockChain(db, nil, &config, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	t.Cleanup(chain.Stop)
	_, err = chain.InsertChain(blocks)
	require.NoError(t, err)
	return chain, blocks[0]
}

func receiptRoot(receipts types.Receipts) common.Hash {
	return types.DeriveSha(receipts, trie.NewStackTrie(nil))
}

// A party gives a peer the receipts which the header commits to. What it holds, and shows its own users, is the receipt of its own run: that is
// not what is served, and serving it does not change it.
func TestAPartyServesTheReceiptsOfTheHeader(t *testing.T) {
	chain, block := receiptsChain(t, true)

	held := chain.GetReceiptsByHash(block.Hash())
	require.Len(t, held, 4)
	require.NotEqual(t, block.ReceiptHash(), receiptRoot(held), "what the party holds is not what the header commits to")
	assert.Equal(t, uint64(0), held[0].Status, "the private run reverted")
	assert.Len(t, held[1].Logs, 1, "and one logged")

	for i := 0; i < 2; i++ { // twice: the first does not change what the second gets
		served := chain.GetPublicReceiptsByHash(block.Hash())
		require.Len(t, served, 4)
		assert.Equal(t, block.ReceiptHash(), receiptRoot(served), "served the %d. time", i+1)
		for _, r := range served {
			assert.Equal(t, types.ReceiptStatusSuccessful, r.Status)
			assert.Empty(t, r.Logs)
		}
	}
	again := chain.GetReceiptsByHash(block.Hash())
	assert.Equal(t, uint64(0), again[0].Status, "the receipt of the party's own run is still the one of its run")
	assert.Len(t, again[1].Logs, 1)
	assert.Equal(t, held[0].TxHash, again[0].TxHash)
}

// A node which is no party holds the public receipts: served as they are.
func TestANonPartyServesWhatItHolds(t *testing.T) {
	chain, block := receiptsChain(t, false)

	held := chain.GetReceiptsByHash(block.Hash())
	require.Equal(t, block.ReceiptHash(), receiptRoot(held))
	served := chain.GetPublicReceiptsByHash(block.Hash())
	require.Len(t, served, 4)
	assert.Equal(t, block.ReceiptHash(), receiptRoot(served))
	for i := range served {
		assert.Equal(t, held[i].Status, served[i].Status)
		assert.Equal(t, held[i].CumulativeGasUsed, served[i].CumulativeGasUsed)
	}
}

// A block which it cannot prove is not served: before Byzantium the receipt of a private transaction has the public root after it, which the
// node does not keep; on a chain which has no private transactions nothing changes.
func TestPublicReceiptsAreProvenOrNotServed(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	signer := types.HomesteadSigner{}
	sign := func(tx *types.Transaction, private bool) *types.Transaction {
		if private {
			tx.SetPrivate()
			tx, err := types.SignTx(tx, types.QuorumPrivateTxSigner{}, key)
			require.NoError(t, err)
			return tx
		}
		tx, err := types.SignTx(tx, signer, key)
		require.NoError(t, err)
		return tx
	}
	txs := types.Transactions{
		sign(types.NewTransaction(0, common.Address{1}, new(big.Int), 21000, new(big.Int), nil), false),
		sign(types.NewTransaction(1, common.Address{2}, new(big.Int), 21000, new(big.Int), []byte{1}), true),
	}
	public := types.Receipts{
		{Status: 1, CumulativeGasUsed: 21000},
		{Status: 1, CumulativeGasUsed: 42000},
	}
	header := &types.Header{Number: big.NewInt(5), ReceiptHash: receiptRoot(public)}
	partys := types.Receipts{
		{Status: 1, CumulativeGasUsed: 21000},
		{Status: 0, CumulativeGasUsed: 42000, Logs: []*types.Log{{Address: common.Address{3}}}}, // the party's own run
	}
	partys[1].Bloom = types.CreateBloom(partys[1])

	config := *params.TestChainConfig
	config.IsSmilo = true

	got := PublicReceipts(&config, header, txs, partys)
	require.Len(t, got, 2)
	assert.Equal(t, header.ReceiptHash, receiptRoot(got))
	assert.Equal(t, uint64(0), partys[1].Status, "what it was given is not changed")
	assert.Len(t, partys[1].Logs, 1)

	// the receipts which a light server reads have no type: it comes from the transaction
	access, err := types.SignTx(types.NewTx(&types.AccessListTx{ChainID: big.NewInt(10), Nonce: 2, GasPrice: new(big.Int), Gas: 21000, To: &common.Address{4}}), types.NewEIP2930Signer(big.NewInt(10)), key)
	require.NoError(t, err)
	typed := append(types.Transactions{access}, txs...)
	typedPublic := types.Receipts{{Type: types.AccessListTxType, Status: 1, CumulativeGasUsed: 21000}, {Status: 1, CumulativeGasUsed: 42000}, {Status: 1, CumulativeGasUsed: 63000}}
	typedHeader := &types.Header{Number: big.NewInt(5), ReceiptHash: receiptRoot(typedPublic)}
	typedParty := types.Receipts{{Status: 1, CumulativeGasUsed: 21000}, {Status: 1, CumulativeGasUsed: 42000}, {Status: 0, CumulativeGasUsed: 63000}}
	typedGot := PublicReceipts(&config, typedHeader, typed, typedParty)
	require.Len(t, typedGot, 3)
	assert.Equal(t, typedHeader.ReceiptHash, receiptRoot(typedGot))

	// receipts which are not those of the transactions
	assert.Nil(t, PublicReceipts(&config, header, txs, partys[:1]), "a receipt less")
	// receipts which are not what the header commits to, public or a party's
	wrong := &types.Header{Number: big.NewInt(5), ReceiptHash: common.Hash{1}}
	assert.Nil(t, PublicReceipts(&config, wrong, txs, partys))
	assert.Nil(t, PublicReceipts(&config, wrong, txs, public))
	// before Byzantium: not provable
	old := config
	old.ByzantiumBlock = big.NewInt(100)
	assert.Nil(t, PublicReceipts(&old, header, txs, partys))
	assert.NotNil(t, PublicReceipts(&old, header, txs, public), "a node which is no party can still serve what it holds")
	// not a Smilo chain: a transaction of V 37 is a transaction like any, and nothing is replaced
	off := config
	off.IsSmilo = false
	assert.Equal(t, partys, PublicReceipts(&off, header, txs, partys))
	// no private transaction: the receipts as they are, the same slice
	plain := types.Transactions{txs[0]}
	own := types.Receipts{public[0]}
	assert.Same(t, own[0], PublicReceipts(&config, header, plain, own)[0])
}

// A light server reads receipts with no type from its database, and answers with the receipts of the header: the party's own run is
// replaced, the receipts of a block without private transactions are what the database has, a block it cannot prove is not answered.
func TestAServerOfLightClientsAnswersWithTheReceiptsOfTheHeader(t *testing.T) {
	chain, block := receiptsChain(t, true)
	db := chain.db
	config := chain.Config()

	raw := rawdb.ReadRawReceipts(db, block.Hash(), block.NumberU64())
	require.Len(t, raw, 4)
	require.NotEqual(t, block.ReceiptHash(), receiptRoot(raw), "what the database holds is not what the header commits to")

	got, ok := ServedRawReceipts(db, config, block.Header(), block.Hash(), block.NumberU64())
	require.True(t, ok)
	require.Len(t, got, 4)
	assert.Equal(t, block.ReceiptHash(), receiptRoot(got))

	// the genesis has no receipts and the header says so: answered, with none
	genesis := chain.Genesis()
	got, ok = ServedRawReceipts(db, config, genesis.Header(), genesis.Hash(), 0)
	assert.True(t, ok)
	assert.Empty(t, got)
	// a block whose header is not known, or whose body is missing, is not answered
	_, ok = ServedRawReceipts(db, config, nil, block.Hash(), block.NumberU64())
	assert.False(t, ok)
	rawdb.DeleteBody(db, block.Hash(), block.NumberU64())
	_, ok = ServedRawReceipts(db, config, block.Header(), block.Hash(), block.NumberU64())
	assert.False(t, ok, "a body is missing: the receipts cannot be proved")
	// a header which the receipts do not match is not answered
	wrong := types.CopyHeader(block.Header())
	wrong.ReceiptHash = common.Hash{1}
	rawdb.WriteBody(db, block.Hash(), block.NumberU64(), block.Body())
	_, ok = ServedRawReceipts(db, config, wrong, block.Hash(), block.NumberU64())
	assert.False(t, ok)
}
