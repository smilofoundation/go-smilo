package miner

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus/beacon"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/txpool/legacypool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// More transactions wait than a block may hold by its size: the block takes what fits, the chain takes the block, and it is
// small enough for one message between validators.
func TestWorkerBlockSizeLimit(t *testing.T) {
	const (
		count = 400
		data  = 30 << 10
	)
	key, _ := crypto.GenerateKey()
	config := *params.AllEthashProtocolChanges
	config.IstanbulBlock, config.BerlinBlock, config.LondonBlock = new(big.Int), new(big.Int), new(big.Int)
	config.TerminalTotalDifficulty, config.TerminalTotalDifficultyPassed = new(big.Int), true
	config.ShanghaiTime, config.CancunTime = zero(0), zero(0)

	var (
		engine = beacon.NewFaker()
		db     = rawdb.NewMemoryDatabase()
		funds  = new(big.Int).Mul(big.NewInt(1000000), big.NewInt(params.Ether))
		gspec  = core.Genesis{Config: &config, BaseFee: big.NewInt(params.InitialBaseFee), GasLimit: 500_000_000, Alloc: core.GenesisAlloc{
			crypto.PubkeyToAddress(key.PublicKey): {Balance: funds},
			params.BeaconRootsAddress:             {Balance: common.Big0, Nonce: 1, Code: params.BeaconRootsCode},
		}}
	)
	genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := core.NewBlockChain(db, nil, gspec.Config, engine, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	blocks, _ := core.GenerateChain(&config, genesis, engine, db, 60, func(i int, gen *core.BlockGen) {})
	_, err = chain.InsertChain(blocks)
	require.NoError(t, err)

	pool, err := txpool.New(1, chain, []txpool.SubPool{legacypool.New(legacypool.DefaultConfig, chain)})
	require.NoError(t, err)
	defer pool.Close()
	signer := types.LatestSigner(&config)
	var txs []*types.Transaction
	for nonce := uint64(0); nonce < count; nonce++ {
		tx, err := types.SignTx(types.NewTx(&types.DynamicFeeTx{
			ChainID: config.ChainID, Nonce: nonce, GasTipCap: big.NewInt(2), GasFeeCap: big.NewInt(10 * params.InitialBaseFee),
			Gas: 200000, To: &common.Address{0xbb}, Data: make([]byte, data),
		}), signer, key)
		require.NoError(t, err)
		txs = append(txs, tx)
	}
	for _, err := range pool.Add(txs, true, true) {
		require.NoError(t, err)
	}

	backend := &testWorkerBackend{db: db, chain: chain, txPool: pool}
	w := newWorker(testConfig, &config, engine, common.Address{}, backend, new(cmn.TypeMux), minBlocksEmptyMining)
	defer w.close()

	parent := chain.CurrentBlock()
	beaconRoot := common.Hash{0xbe, 0xac}
	block, _, _, _, err := w.getSealingBlock(parent.Hash(), parent.Time+12, common.Address{0xc0}, common.Hash{0x01}, types.Withdrawals{}, &beaconRoot, false)
	require.NoError(t, err)

	one := txs[0].Size()
	require.Equal(t, int(maxBlockTxBytes/float64(one)), len(block.Transactions()), "as many as fit")
	require.Less(t, float64(block.Size()), float64(8<<20))
	_, err = chain.InsertChain([]*types.Block{block})
	require.NoError(t, err)
}
