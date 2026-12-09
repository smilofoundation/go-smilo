package miner

import (
	"go-smilo/src/blockchain/smilobft/triedb"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus/beacon"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/txpool/blobpool"
	"go-smilo/src/blockchain/smilobft/core/txpool/legacypool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/crypto/kzg4844"
	"go-smilo/src/blockchain/smilobft/params"
)

// blobChain gives the blob pool a chain with the one state it knows.
type blobChain struct{ *core.BlockChain }

func (c *blobChain) StateAt(root common.Hash) (*state.StateDB, error) {
	statedb, _, err := c.BlockChain.StateAt(root)
	return statedb, err
}

func zero(v uint64) *uint64 { return &v }

// The pool takes a blob transaction with its blobs, the worker puts it in the block without them and gives the
// blobs on the side, and the block is valid for the chain: the worker and the chain agree on the beacon root call, the
// blob gas, the fee and the state.
func TestWorkerBlockWithBlobTransaction(t *testing.T) {
	key, _ := crypto.GenerateKey()
	sender := crypto.PubkeyToAddress(key.PublicKey)
	config := *params.AllEthashProtocolChanges
	config.IstanbulBlock, config.BerlinBlock, config.LondonBlock = new(big.Int), new(big.Int), new(big.Int)
	config.TerminalTotalDifficulty, config.TerminalTotalDifficultyPassed = new(big.Int), true
	config.ShanghaiTime, config.CancunTime = zero(0), zero(0)

	var (
		engine = beacon.NewFaker()
		db     = rawdb.NewMemoryDatabase()
		funds  = new(big.Int).Mul(big.NewInt(1000000), big.NewInt(params.Ether))
		gspec  = core.Genesis{Config: &config, Alloc: core.GenesisAlloc{sender: {Balance: funds}}, BaseFee: big.NewInt(params.InitialBaseFee), GasLimit: params.MinGasLimit}
	)
	genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := core.NewBlockChain(db, nil, gspec.Config, engine, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	// a few blocks, so that the sender has SmiloPay
	blocks, _ := core.GenerateChain(&config, genesis, engine, db, 3, func(i int, gen *core.BlockGen) {})
	_, err = chain.InsertChain(blocks)
	require.NoError(t, err)

	legacy := legacypool.New(legacypool.DefaultConfig, chain)
	blobs := blobpool.New(blobpool.Config{Datadir: t.TempDir(), Datacap: 1 << 30, PriceBump: 100}, &blobChain{chain}, nil)
	pool, err := txpool.New(1, chain, []txpool.SubPool{legacy, blobs})
	require.NoError(t, err)
	defer pool.Close()

	// a transaction with one blob
	var blob kzg4844.Blob
	blob[0], blob[100] = 1, 2
	commitment, err := kzg4844.BlobToCommitment(&blob)
	require.NoError(t, err)
	proof, err := kzg4844.ComputeBlobProof(&blob, commitment)
	require.NoError(t, err)
	sidecar := &types.BlobTxSidecar{Blobs: []kzg4844.Blob{blob}, Commitments: []kzg4844.Commitment{commitment}, Proofs: []kzg4844.Proof{proof}}
	tx, err := types.SignTx(types.NewTx(&types.BlobTx{
		ChainID: uint256.MustFromBig(config.ChainID), Nonce: 0, GasTipCap: uint256.NewInt(2), GasFeeCap: uint256.NewInt(10 * params.InitialBaseFee),
		Gas: params.TxGas, To: common.Address{0xbb}, Value: new(uint256.Int), BlobFeeCap: uint256.NewInt(100),
		BlobHashes: sidecar.BlobHashes(), Sidecar: sidecar,
	}), types.LatestSigner(&config), key)
	require.NoError(t, err)
	require.NoError(t, pool.Add([]*types.Transaction{tx}, true, true)[0])
	// the legacy pool does not take it, the blob pool has it
	require.False(t, legacy.Has(tx.Hash()))
	require.True(t, blobs.Has(tx.Hash()))
	pending := pool.Pending(txpool.PendingFilter{})
	require.Len(t, pending[sender], 1)

	// the blobs are given by their versioned hash (engine_getBlobsV1), the one the pool has not is nil
	gotBlobs, gotProofs := pool.GetBlobs([]common.Hash{common.Hash{0x01, 0x02}, sidecar.BlobHashes()[0]})
	require.Len(t, gotBlobs, 2)
	require.Nil(t, gotBlobs[0])
	require.NotNil(t, gotBlobs[1])
	require.Equal(t, blob, *gotBlobs[1])
	require.Equal(t, proof, *gotProofs[1])

	backend := &testWorkerBackend{db: db, chain: chain, txPool: pool}
	w := newWorker(testConfig, &config, engine, common.Address{}, backend, new(cmn.TypeMux), minBlocksEmptyMining)
	defer w.close()

	parent := chain.CurrentBlock()
	beaconRoot := common.Hash{0xbe, 0xac}
	block, fees, sidecars, _, err := w.getSealingBlock(parent.Hash(), parent.Time+12, common.Address{0xc0}, common.Hash{0x01}, types.Withdrawals{}, &beaconRoot, false)
	require.NoError(t, err)
	require.Len(t, block.Transactions(), 1)
	require.Equal(t, tx.Hash(), block.Transactions()[0].Hash())
	require.Nil(t, block.Transactions()[0].BlobTxSidecar(), "a block has the blob transaction without its blobs")
	require.Len(t, sidecars, 1, "the blobs are given on the side")
	require.Equal(t, sidecar.Commitments, sidecars[0].Commitments)
	require.True(t, fees.Sign() > 0)
	require.Equal(t, uint64(params.BlobTxBlobGasPerBlob), *block.BlobGasUsed())
	require.Equal(t, uint64(0), *block.ExcessBlobGas())
	require.Equal(t, beaconRoot, *block.BeaconRoot())

	// the chain takes the block: the state root of the worker is the one of the processing
	_, err = chain.InsertChain([]*types.Block{block})
	require.NoError(t, err)
	receipts := chain.GetReceiptsByHash(block.Hash())
	require.Len(t, receipts, 1)
	require.Equal(t, uint64(params.BlobTxBlobGasPerBlob), receipts[0].BlobGasUsed)
	require.Equal(t, types.ReceiptStatusSuccessful, receipts[0].Status)
}

// The fields of the Cancun fork are set only from the fork on, with the blob gas of the parent.
func TestSetCancunFields(t *testing.T) {
	config := *params.TestChainConfig
	config.LondonBlock = big.NewInt(0)
	fork := uint64(100)
	config.CancunTime = &fork
	parent := &types.Header{Number: big.NewInt(5), Time: 99}

	before := &types.Header{Number: big.NewInt(6), Time: 99}
	setCancunFields(&config, before, parent, nil)
	require.Nil(t, before.BlobGasUsed)
	require.Nil(t, before.ExcessBlobGas)
	require.Nil(t, before.ParentBeaconRoot)

	first := &types.Header{Number: big.NewInt(6), Time: 100}
	setCancunFields(&config, first, parent, nil)
	require.Equal(t, uint64(0), *first.BlobGasUsed)
	require.Equal(t, uint64(0), *first.ExcessBlobGas)
	require.Equal(t, common.Hash{}, *first.ParentBeaconRoot, "the root of a chain without beacon chain is the zero hash")

	used := uint64(6 * params.BlobTxBlobGasPerBlob)
	full := &types.Header{Number: big.NewInt(6), Time: 100, BlobGasUsed: &used, ExcessBlobGas: new(uint64)}
	next := &types.Header{Number: big.NewInt(7), Time: 101}
	root := common.Hash{7}
	setCancunFields(&config, next, full, &root)
	require.Equal(t, uint64(params.BlobTxTargetBlobGasPerBlock), *next.ExcessBlobGas)
	require.Equal(t, root, *next.ParentBeaconRoot)
}
