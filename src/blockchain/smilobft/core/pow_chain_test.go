package core

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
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

// A chain with the rules of Ethereum Classic, with the forks a few blocks apart, through the real state processor: the miner
// is paid by the eras of ECIP-1017, PUSH0 exists from Spiral and not before, the refund of a contract which clears storage is
// the one of the rule of the block. (The code which makes the blocks is the code which checks them: this checks the plumbing
// of the flags, the rules themselves are checked against real blocks in consensus/ethash and core/vm.)
func TestClassicChainRulesByBlock(t *testing.T) {
	cfg := &params.ChainConfig{
		ChainID: big.NewInt(61), HomesteadBlock: big.NewInt(0), EIP150Block: big.NewInt(0), EIP155Block: big.NewInt(0), EIP158Block: big.NewInt(0),
		ByzantiumBlock: big.NewInt(0), ConstantinopleBlock: big.NewInt(0), PetersburgBlock: big.NewInt(0), IstanbulBlock: big.NewInt(0),
		BerlinBlock: big.NewInt(0), NoSmiloPay: true, IsGas: true,
		PoW: &params.PoWConfig{Classic: &params.ClassicConfig{
			EIP160Block: big.NewInt(0), ECIP1041Block: big.NewInt(0), ECIP1017Block: big.NewInt(1), ECIP1017EraRounds: big.NewInt(3),
			EIP3529Block: big.NewInt(6), EIP3541Block: big.NewInt(6),
			EIP3651Block: big.NewInt(9), EIP3855Block: big.NewInt(9), EIP3860Block: big.NewInt(9),
		}},
	}
	require.NoError(t, cfg.CheckPoW())
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	sender := crypto.PubkeyToAddress(key.PublicKey)
	push0 := common.HexToAddress("0x5f5f")  // code: PUSH0 STOP
	clears := common.HexToAddress("0xc1ea") // code: SSTORE(0, 0) twice: sets nothing, gets the refund of a clear
	// the contract `clears` has its slot 0 set, and clears it: PUSH1 0 PUSH1 0 SSTORE STOP
	gspec := &Genesis{Config: cfg, Difficulty: big.NewInt(131072), GasLimit: 8_000_000, Alloc: types.GenesisAlloc{
		sender: {Balance: new(big.Int).Mul(big.NewInt(1e18), big.NewInt(1000))},
		push0:  {Code: []byte{0x5f, 0x00}},
		clears: {Code: []byte{0x60, 0x00, 0x60, 0x00, 0x55, 0x00}, Storage: map[common.Hash]common.Hash{{}: common.BigToHash(big.NewInt(1))}},
	}}
	miner := common.HexToAddress("0xbeef")
	engine := ethash.NewFaker()
	defer engine.Close()
	signer := types.LatestSignerForChainID(cfg.ChainID)
	db := rawdb.NewMemoryDatabase()
	genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	nonce := uint64(0)
	call := func(gen *BlockGen, to common.Address) {
		tx, err := types.SignTx(types.NewTx(&types.LegacyTx{Nonce: nonce, To: &to, Gas: 100_000, GasPrice: big.NewInt(1_000_000_000)}), signer, key)
		require.NoError(t, err)
		nonce++
		gen.AddTx(tx)
	}
	blocks, receipts := GenerateChain(cfg, genesis, engine, db, 12, func(i int, gen *BlockGen) {
		gen.SetCoinbase(miner)
		n := i + 1
		if n == 5 || n == 10 { // before and after Spiral
			call(gen, push0)
		}
		if n == 5 || n == 7 { // before and after the refund reduction of Mystique
			call(gen, clears)
		}
	})
	bc, err := NewBlockChain(db, nil, cfg, engine, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer bc.Stop()
	_, err = bc.InsertChain(blocks)
	require.NoError(t, err)

	// the PUSH0: an invalid opcode before Spiral (the transaction fails and uses all its gas), executed after it
	require.Equal(t, types.ReceiptStatusFailed, receipts[4][0].Status, "PUSH0 before Spiral")
	require.Equal(t, uint64(100_000), receipts[4][0].GasUsed)
	require.Equal(t, types.ReceiptStatusSuccessful, receipts[9][0].Status, "PUSH0 after Spiral")
	require.Less(t, receipts[9][0].GasUsed, uint64(30_000))
	// the refund of the clear of a storage slot: 4800 before Mystique (a half of the gas at most), 4800 and the cap 1/5 after: the gas
	// used differs by the rule (the cap of a fifth of the gas used is hit by the transaction with 21000 + ~5000)
	before, after := receipts[4][1].GasUsed, receipts[6][0].GasUsed
	require.NotEqual(t, before, after, "the refund of a clear is not the same before and after Mystique")
	// the miner: 5 ETC for the blocks 1-3, 4 for 4-6, 3.2 for 7-9, 2.56 for 10-12 (eras of 3 blocks), and the fees of the transactions
	state, _, err := bc.State()
	require.NoError(t, err)
	want := new(big.Int)
	for n := 1; n <= 12; n++ {
		r, _ := ethash.ClassicRewards(cfg, &types.Header{Number: big.NewInt(int64(n))}, nil)
		want.Add(want, r.ToBig())
	}
	fees := new(big.Int)
	for _, rs := range receipts {
		for _, r := range rs {
			fees.Add(fees, new(big.Int).Mul(new(big.Int).SetUint64(r.GasUsed), big.NewInt(1_000_000_000)))
		}
	}
	require.Equal(t, want.Add(want, fees).String(), state.GetBalance(miner).ToBig().String(), "the miner got the rewards of the eras and the fees")
	// 3x5 + 3x4 + 3x3.2 + 3x2.56 = 44.28 ETC
	require.Equal(t, "44280000000000000000", new(big.Int).Sub(state.GetBalance(miner).ToBig(), fees).String())
}
