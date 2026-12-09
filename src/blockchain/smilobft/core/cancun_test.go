package core

import (
	"go-smilo/src/blockchain/smilobft/triedb"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/beacon"
	"go-smilo/src/blockchain/smilobft/consensus/misc/eip4844"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// cancunTestConfig is the configuration of a chain which has the Cancun fork from its genesis. The engine of such a
// chain is the beacon engine: ethash and clique do not support the fork.
func cancunTestConfig(cancunTime *uint64) *params.ChainConfig {
	config := *params.AllEthashProtocolChanges
	config.IstanbulBlock = big.NewInt(0)
	config.BerlinBlock = big.NewInt(0)
	config.LondonBlock = big.NewInt(0)
	config.TerminalTotalDifficulty = common.Big0
	config.TerminalTotalDifficultyPassed = true
	config.ShanghaiTime = u64(0)
	config.CancunTime = cancunTime
	return &config
}

// blobTestHash is the versioned hash of a blob, as a blob transaction gives it.
func blobTestHash(seed byte) common.Hash {
	hash := common.Hash{seed}
	hash[0] = 0x01
	hash[1] = seed
	return hash
}

// The blob transactions of the Cancun fork go through the state transition: the blob gas goes in the header, the
// blob fee is paid by the sender in coin and in SmiloPay, the receipt tells the blob gas and its price, and a block
// which does not agree with its blobs is refused.
func TestCancunBlobTransactions(t *testing.T) {
	var (
		key, _  = crypto.HexToECDSA("b71c71a67e1177ad4e901695e1b4b9ee17ae16c6668d313eac2f96dbcda3f291")
		sender  = crypto.PubkeyToAddress(key.PublicKey)
		to      = common.Address{0xbb}
		funds   = new(big.Int).Mul(big.NewInt(1000000), big.NewInt(params.Ether))
		config  = cancunTestConfig(u64(0))
		engine  = beacon.NewFaker()
		gspec   = &Genesis{Config: config, Alloc: GenesisAlloc{sender: {Balance: funds}}, BaseFee: big.NewInt(params.InitialBaseFee), Difficulty: common.Big0, GasLimit: params.MinGasLimit}
		signer  = types.LatestSigner(config)
		gendb   = rawdb.NewMemoryDatabase()
		genesis = gspec.MustCommit(gendb, triedb.NewDatabase(gendb, triedb.HashDefaults))
	)
	blobTx := func(nonce uint64, blobs int) *types.Transaction {
		hashes := make([]common.Hash, blobs)
		for i := range hashes {
			hashes[i] = blobTestHash(byte(i + 1))
		}
		tx, err := types.SignTx(types.NewTx(&types.BlobTx{
			ChainID:    uint256.MustFromBig(config.ChainID),
			Nonce:      nonce,
			GasTipCap:  uint256.NewInt(2),
			GasFeeCap:  uint256.NewInt(10 * params.InitialBaseFee),
			Gas:        params.TxGas,
			To:         to,
			Value:      new(uint256.Int),
			BlobFeeCap: uint256.NewInt(100),
			BlobHashes: hashes,
		}), signer, key)
		require.NoError(t, err)
		return tx
	}

	// 6 blobs fill the block: the next block has the excess of the blob gas
	blocks, receipts := GenerateChain(config, genesis, engine, gendb, 2, func(i int, gen *BlockGen) {
		gen.SetCoinbase(common.Address{0xcc})
		if i == 0 {
			gen.AddTx(blobTx(0, 6))
		} else {
			gen.AddTx(blobTx(1, 1))
		}
	})

	// the header: the fields of the Cancun fork, with the blob gas of the parent
	require.Equal(t, uint64(6*params.BlobTxBlobGasPerBlob), *blocks[0].BlobGasUsed())
	require.Equal(t, uint64(0), *blocks[0].ExcessBlobGas())
	require.NotNil(t, blocks[0].BeaconRoot())
	require.Equal(t, uint64(params.BlobTxBlobGasPerBlob), *blocks[1].BlobGasUsed())
	require.Equal(t, eip4844.CalcExcessBlobGas(config, &types.Header{ExcessBlobGas: new(uint64), BlobGasUsed: func() *uint64 { v := uint64(6 * params.BlobTxBlobGasPerBlob); return &v }()}, blocks[1].Time()), *blocks[1].ExcessBlobGas())
	require.Equal(t, uint64(params.BlobTxTargetBlobGasPerBlock), *blocks[1].ExcessBlobGas())

	// the chain is valid: the state root, the receipts root and the blob gas of the headers agree
	db := rawdb.NewMemoryDatabase()
	gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := NewBlockChain(db, nil, gspec.Config, engine, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	n, err := chain.InsertChain(blocks)
	require.NoError(t, err, "block %d", n)

	// the receipts tell the blob gas used and its price at the block
	for i, block := range blocks {
		stored := chain.GetReceiptsByHash(block.Hash())
		require.Len(t, stored, 1)
		require.Equal(t, types.BlobTxType, int(stored[0].Type))
		require.Equal(t, block.Transactions()[0].BlobGas(), stored[0].BlobGasUsed)
		require.Equal(t, eip4844.CalcBlobFee(config, block.Header()).String(), stored[0].BlobGasPrice.String(), "block %d", i)
		require.Equal(t, receipts[i][0].BlobGasUsed, stored[0].BlobGasUsed)
	}

	// the blob fee is paid by the sender, in coin and in SmiloPay, and by nobody else: it is burned. Block 1 had the
	// blob gas price 1.
	statedb, _, err := chain.StateAt(blocks[0].Root())
	require.NoError(t, err)
	baseFee := blocks[0].BaseFee()
	gasUsed := blocks[0].GasUsed()
	price := new(big.Int).Add(baseFee, big.NewInt(2))                  // tip 2 on top of the base fee, under the fee cap
	blobFee := new(big.Int).SetUint64(6 * params.BlobTxBlobGasPerBlob) // at the price 1
	spent := new(big.Int).Add(new(big.Int).Mul(new(big.Int).SetUint64(gasUsed), price), blobFee)
	require.Equal(t, spent.String(), new(big.Int).Sub(funds, statedb.GetBalance(sender).ToBig()).String(), "coin the sender lost")
	require.Equal(t, new(big.Int).Mul(new(big.Int).SetUint64(gasUsed), big.NewInt(2)).String(), statedb.GetBalance(common.Address{0xcc}).String(), "the block producer only gets the tip")
	require.Equal(t, "0", statedb.GetBalance(to).String(), "a blob transaction carries no value here")
	pre, err := state0(chain, genesis)
	require.NoError(t, err)
	require.Equal(t, spent.String(), new(big.Int).Sub(pre.GetSmiloPay(sender, blocks[0].Number()), statedb.GetSmiloPay(sender, blocks[0].Number())).String(), "SmiloPay the sender lost")

	// the blob gas of the header has to be the one of the blobs of the body
	bad, _ := GenerateChain(config, genesis, engine, gendb, 1, func(i int, gen *BlockGen) {
		gen.SetBlobGas(5 * params.BlobTxBlobGasPerBlob)
		gen.AddTx(blobTx(0, 6))
	})
	db2 := rawdb.NewMemoryDatabase()
	gspec.MustCommit(db2, triedb.NewDatabase(db2, triedb.HashDefaults))
	chain2, err := NewBlockChain(db2, nil, gspec.Config, engine, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain2.Stop()
	_, err = chain2.InsertChain(bad)
	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "blob gas used mismatch"), "have %v", err)

	// a transaction which pays less than the blob fee of the block is not valid
	low, err := types.SignTx(types.NewTx(&types.BlobTx{
		ChainID: uint256.MustFromBig(config.ChainID), Nonce: 0, GasTipCap: uint256.NewInt(2), GasFeeCap: uint256.NewInt(10 * params.InitialBaseFee),
		Gas: params.TxGas, To: to, Value: new(uint256.Int), BlobFeeCap: uint256.NewInt(0), BlobHashes: []common.Hash{blobTestHash(1)},
	}), signer, key)
	require.NoError(t, err)
	require.Panics(t, func() {
		GenerateChain(config, genesis, engine, gendb, 1, func(i int, gen *BlockGen) { gen.AddTx(low) })
	})
}

// state0 is the state of the genesis block of the chain.
func state0(chain *BlockChain, genesis *types.Block) (*state.StateDB, error) {
	statedb, _, err := chain.StateAt(genesis.Root())
	return statedb, err
}
