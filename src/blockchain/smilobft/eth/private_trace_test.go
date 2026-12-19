package eth

import (
	"context"
	"math/big"
	"os"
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
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/private"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// payloadVault answers every private transaction with the same payload; nil is a node which is not a party.
type payloadVault struct {
	private.BlackboxVault
	payload []byte
}

func (v payloadVault) Get([]byte) ([]byte, error) { return v.payload, nil }

// A replay of a block for a trace ends each transaction on the private state as block processing does: a
// contract which the first transaction destroyed is not there for the second one.
func TestTraceReplayEndsEachTransactionOnThePrivateState(t *testing.T) {
	saved := private.VaultInstance
	defer func() { private.VaultInstance = saved }()
	private.VaultInstance = payloadVault{}

	var (
		key, _   = crypto.GenerateKey()
		sender   = crypto.PubkeyToAddress(key.PublicKey)
		contract = common.HexToAddress("0xc0de")
		config   = *params.TestChainConfig
		db       = rawdb.NewMemoryDatabase()
		txs      []*types.Transaction
	)
	config.IsSmilo, config.IsGas = true, false
	gspec := &core.Genesis{Config: &config, Alloc: core.GenesisAlloc{sender: {Balance: big.NewInt(1000000)}}}
	genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))

	// the private contract of the parties: CALLER SELFDESTRUCT
	sdb := state.NewDatabase(triedb.NewDatabase(db, triedb.HashDefaults), nil)
	privateState, err := state.New(types.EmptyRootHash, sdb)
	require.NoError(t, err)
	privateState.SetCode(contract, common.FromHex("0x33ff"))
	privateState.SetNonce(contract, 1)
	root, err := privateState.Commit(0, true)
	require.NoError(t, err)
	require.NoError(t, sdb.TrieDB().Commit(root, false))
	require.NoError(t, core.WritePrivateStateRoot(db, genesis.Root(), root))

	blocks, _ := core.GenerateChain(&config, genesis, ethash.NewFaker(), db, 1, func(_ int, block *core.BlockGen) {
		for nonce := uint64(0); nonce < 2; nonce++ {
			tx := types.NewTransaction(nonce, contract, new(big.Int), 100000, new(big.Int), []byte{byte(nonce + 1)})
			tx.SetPrivate()
			tx, err := types.SignTx(tx, types.QuorumPrivateTxSigner{}, key)
			require.NoError(t, err)
			block.AddTx(tx)
			txs = append(txs, tx)
		}
	})
	chain, err := core.NewBlockChain(db, nil, &config, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	_, err = chain.InsertChain(blocks)
	require.NoError(t, err)

	smilo := &Smilo{blockchain: chain, chainConfig: &config, chainDb: db, config: &Config{}, engine: ethash.NewFaker()}
	debug := NewDebugAPI(&config, smilo)
	private.VaultInstance = payloadVault{payload: []byte{1}}

	_, _, _, atSecond, err := debug.computeTxEnv(blocks[0], 1, 128)
	require.NoError(t, err)
	assert.Empty(t, atSecond.GetCode(contract), "destroyed by the first transaction")

	dumps, err := debug.standardTraceBlockToFile(context.Background(), blocks[0], nil)
	require.NoError(t, err)
	require.Len(t, dumps, 2)
	for i, dump := range dumps {
		trace, err := os.ReadFile(dump)
		require.NoError(t, err)
		require.NoError(t, os.Remove(dump))
		if i == 0 {
			assert.Contains(t, string(trace), "SELFDESTRUCT", "the trace of the first transaction")
		} else {
			assert.NotContains(t, string(trace), "SELFDESTRUCT", "the trace of the second transaction")
		}
	}
}
