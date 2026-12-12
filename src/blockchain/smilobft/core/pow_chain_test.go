package core

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// A chain of proof of work, with the engine of the test mode (a tiny dataset: the nonce is searched and checked for real):
// the blocks are sealed, the chain takes them, and takes no block whose nonce, mix digest or difficulty was changed.
func TestPoWChainTakesSealedBlocksOnly(t *testing.T) {
	cfg := &params.ChainConfig{
		ChainID: big.NewInt(1337), HomesteadBlock: big.NewInt(0), EIP150Block: big.NewInt(0), EIP155Block: big.NewInt(0), EIP158Block: big.NewInt(0),
		ByzantiumBlock: big.NewInt(0), ConstantinopleBlock: big.NewInt(0), PetersburgBlock: big.NewInt(0),
		NoSmiloPay: true, PoW: &params.PoWConfig{},
	}
	engine := ethash.NewTester()
	defer engine.Close()
	gspec := &Genesis{Config: cfg, Difficulty: big.NewInt(131072), GasLimit: 8_000_000, Alloc: types.GenesisAlloc{common.HexToAddress("0x1"): {Balance: big.NewInt(1)}}}

	chainDB := rawdb.NewMemoryDatabase()
	genesis := gspec.MustCommit(chainDB, triedb.NewDatabase(chainDB, triedb.HashDefaults))
	bc, err := NewBlockChain(chainDB, nil, cfg, engine, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer bc.Stop()

	// the blocks are made on another database (their state is there), then sealed, one after the other
	genDB := rawdb.NewMemoryDatabase()
	genGenesis := gspec.MustCommit(genDB, triedb.NewDatabase(genDB, triedb.HashDefaults))
	require.Equal(t, genesis.Hash(), genGenesis.Hash())
	parent := genGenesis
	stop := make(chan struct{})
	var sealed []*types.Block
	for i := 0; i < 5; i++ {
		blocks, _ := GenerateChain(cfg, parent, engine, genDB, 1, nil)
		block, err := engine.Seal(bc, blocks[0], stop)
		require.NoError(t, err)
		require.NotNil(t, block)
		require.NotZero(t, block.Header().Nonce.Uint64()+uint64(block.MixDigest()[0]), "a sealed block has a nonce or a mix digest")
		sealed = append(sealed, block)
		parent = block
	}
	n, err := bc.InsertChain(sealed[:3])
	require.NoError(t, err)
	require.Equal(t, 3, n)
	require.Equal(t, uint64(3), bc.CurrentBlock().Number.Uint64())

	// a block with another nonce, another mix digest, another difficulty: refused
	for name, tt := range map[string]struct {
		mutate func(h *types.Header)
		reason string
	}{
		"nonce":      {func(h *types.Header) { h.Nonce = types.EncodeNonce(h.Nonce.Uint64() + 1) }, "invalid"},
		"mix digest": {func(h *types.Header) { h.MixDigest[0] ^= 0xff }, "mix digest"},
		"difficulty": {func(h *types.Header) { h.Difficulty = new(big.Int).Add(h.Difficulty, big.NewInt(1)) }, "difficulty"},
	} {
		h := sealed[3].Header()
		tt.mutate(h)
		bad := types.NewBlockWithHeader(h)
		_, err := bc.InsertChain(types.Blocks{bad})
		require.Error(t, err, name)
		require.Contains(t, err.Error(), tt.reason, name)
		t.Logf("%s: %v", name, err)
	}
	require.Equal(t, uint64(3), bc.CurrentBlock().Number.Uint64(), "no bad block came in")
	// the good ones still do
	n, err = bc.InsertChain(sealed[3:])
	require.NoError(t, err)
	require.Equal(t, 2, n)
	require.Equal(t, uint64(5), bc.CurrentBlock().Number.Uint64())
}
