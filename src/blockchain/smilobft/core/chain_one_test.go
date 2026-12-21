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
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// chainOneConfig is an Ethereum chain with chain ID 1 (no isSmilo): the V of its EIP-155 legacy transactions is 37 or 38,
// the V of a private transaction of a Smilo chain (#297).
func chainOneConfig() *params.ChainConfig {
	c := *params.AllEthashProtocolChanges
	c.ChainID = big.NewInt(1)
	c.IsSmilo = false
	return &c
}

// A chain with ID 1 runs the legacy transactions of its accounts: the sender is the key which signed, whatever the
// parity of the signature (V 37 or 38), the transactions are executed as public ones, and a node which imports the blocks
// gets the same state.
func TestAChainWithIDOneRunsItsLegacyTransactions(t *testing.T) {
	config := chainOneConfig()
	require.NoError(t, config.CheckChainID())
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	from := crypto.PubkeyToAddress(key.PublicKey)
	to := common.Address{0x42}
	signer := types.LatestSigner(config)

	gspec := &Genesis{Config: config, GasLimit: 210_000_000, Alloc: types.GenesisAlloc{from: {Balance: big.NewInt(1e18)}}}
	db := rawdb.NewMemoryDatabase()
	genesis := gspec.MustCommit(db, nil)
	const n = 24
	seen := map[uint64]bool{}
	blocks, _ := GenerateChain(config, genesis, ethash.NewFaker(), db, 3, func(i int, gen *BlockGen) {
		for j := 0; j < n/3; j++ {
			tx, err := types.SignTx(types.NewTransaction(gen.TxNonce(from), to, big.NewInt(1000), 21000, big.NewInt(1), nil), signer, key)
			require.NoError(t, err)
			v, _, _ := tx.RawSignatureValues()
			require.True(t, v.Uint64() == 37 || v.Uint64() == 38, "v of chain 1 is %v", v)
			seen[v.Uint64()] = true
			gen.AddTx(tx) // it panics if the sender has no funds: another account is read
		}
	})
	require.Len(t, seen, 2, "both parities of v were tried")

	cdb := rawdb.NewMemoryDatabase()
	gspec.MustCommit(cdb, nil)
	chain, err := NewBlockChain(cdb, nil, config, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	_, err = chain.InsertChain(blocks)
	require.NoError(t, err)

	statedb, _, err := chain.State()
	require.NoError(t, err)
	assert.Equal(t, uint64(n), statedb.GetNonce(from))
	assert.Equal(t, uint64(n*1000), statedb.GetBalance(to).Uint64())
	for _, block := range blocks {
		for _, tx := range block.Transactions() {
			assert.False(t, tx.IsPrivateOn(config.ChainID))
			sender, err := types.Sender(types.MakeSigner(config, block.Number(), block.Time()), tx)
			require.NoError(t, err)
			assert.Equal(t, from, sender)
		}
		for _, r := range chain.GetReceiptsByHash(block.Hash()) {
			assert.Equal(t, uint64(21000), r.GasUsed, "a public transaction pays its gas")
		}
	}
}

// A transaction of chain 1 with no gas price is not a free private one (the pool ranks it as one, as it has no chain, but
// the state transition has the chain): a block which holds it is refused, as for any public transaction below the base fee.
func TestAFreeTransactionOfChainOneIsNotValid(t *testing.T) {
	config := chainOneConfig()
	config.NoSmiloPay = true
	config.IstanbulBlock, config.MuirGlacierBlock, config.BerlinBlock, config.LondonBlock = common.Big0, common.Big0, common.Big0, common.Big0
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	from := crypto.PubkeyToAddress(key.PublicKey)
	gspec := &Genesis{Config: config, GasLimit: 210_000_000, Alloc: types.GenesisAlloc{from: {Balance: big.NewInt(1e18)}}}
	db := rawdb.NewMemoryDatabase()
	genesis := gspec.MustCommit(db, nil)
	require.NotNil(t, genesis.BaseFee())
	chain, err := NewBlockChain(db, nil, config, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()

	free, err := types.SignTx(types.NewTransaction(0, common.Address{1}, big.NewInt(1), 21000, new(big.Int), nil), types.LatestSigner(config), key)
	require.NoError(t, err)
	v, _, _ := free.RawSignatureValues()
	require.True(t, v.Uint64() == 37 || v.Uint64() == 38)
	_, err = chain.InsertChain(types.Blocks{GenerateBadBlock(genesis, ethash.NewFaker(), types.Transactions{free}, config)})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "max fee per gas less than block base fee")
	assert.NotContains(t, err.Error(), "insufficient funds", "the sender is the key")
}
