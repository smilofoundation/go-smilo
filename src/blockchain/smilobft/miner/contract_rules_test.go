package miner

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/accounts/abi"
	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	istanbulBackend "go-smilo/src/blockchain/smilobft/consensus/istanbul/backend"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/txpool/legacypool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// The blocks which the miner of an Istanbul chain builds are the ones which a node accepts: the fees are
// redistributed by the Autonity contract as an import does it, at the price the transactions paid, and no transaction
// is below the minimum gas price of the contract.

type contractChain struct {
	t       *testing.T
	config  *params.ChainConfig
	genesis *core.Genesis
	nodeKey *ecdsa.PrivateKey
	userKey *ecdsa.PrivateKey // funded, the operator of the contract

	chain  *core.BlockChain
	engine *istanbulBackend.Backend
	pool   *txpool.TxPool
	worker *worker
}

func newContractChain(t *testing.T, change func(config *params.ChainConfig)) *contractChain {
	c := &contractChain{t: t}
	c.nodeKey, _ = crypto.GenerateKey()
	c.userKey, _ = crypto.GenerateKey()
	node, user := crypto.PubkeyToAddress(c.nodeKey.PublicKey), crypto.PubkeyToAddress(c.userKey.PublicKey)

	config := *params.TestChainConfig
	config.IsGas = true
	config.Ethash = nil
	config.Istanbul = &params.IstanbulConfig{}
	config.AutonityContractConfig = &params.AutonityContractGenesis{
		Deployer: common.Address{9},
		Operator: user,
		Users: []params.User{{Address: &node, Type: params.UserValidator, Stake: 100,
			Enode: "enode://d73b857969c86415c0c000371bcebd9ed3cca6c376032b3f65e58e9e2b79276fbc6f59eb1e22fcd6356ab95f42a666f70afd4985933bd8f3e05beb1a2bf8fdde@172.25.0.11:30303"}},
	}
	if change != nil {
		change(&config)
	}
	require.NoError(t, config.AutonityContractConfig.Prepare(""))
	c.config = &config

	extra, err := rlp.EncodeToBytes(&types.BFTExtra{Validators: []common.Address{node}, Seal: []byte{}, CommittedSeal: [][]byte{}})
	require.NoError(t, err)
	c.genesis = &core.Genesis{
		Config:     c.config,
		ExtraData:  append(bytes.Repeat([]byte{0}, types.BFTExtraVanity), extra...),
		GasLimit:   8_000_000,
		Difficulty: big.NewInt(1),
		Mixhash:    types.BFTDigest,
		Alloc:      core.GenesisAlloc{user: {Balance: new(big.Int).Lsh(common.Big1, 100)}},
	}

	c.chain, c.engine = c.newNode()
	c.pool, err = txpool.New(1, c.chain, []txpool.SubPool{legacypool.New(testTxPoolConfig, c.chain)})
	require.NoError(t, err)
	t.Cleanup(func() { c.pool.Close() })
	backend := &testWorkerBackend{db: rawdb.NewMemoryDatabase(), chain: c.chain, txPool: c.pool}
	c.worker = newWorker(testConfig, c.config, c.engine, node, backend, new(cmn.TypeMux), big.NewInt(20000000))
	t.Cleanup(c.worker.close)
	c.worker.mining = 1
	return c
}

func (c *contractChain) newNode() (*core.BlockChain, *istanbulBackend.Backend) {
	db := rawdb.NewMemoryDatabase()
	engine := istanbulBackend.New(istanbul.DefaultConfig, c.nodeKey, db, c.config, &vm.Config{})
	c.genesis.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := core.NewBlockChain(db, nil, c.config, engine, vm.Config{}, nil, nil, nil, nil)
	require.NoError(c.t, err)
	require.NoError(c.t, engine.Start(context.Background(), chain, chain.CurrentFullBlock, chain.HasBadBlock))
	c.t.Cleanup(func() { engine.Stop(); chain.Stop() })
	return chain, engine
}

// mine is the next block of the miner as the consensus of the one validator commits it. It is not inserted.
func (c *contractChain) mine() *types.Block {
	c.worker.commitNewWork(time.Now().Unix())
	c.worker.currentMu.Lock()
	block := c.worker.current.Block
	c.worker.currentMu.Unlock()
	require.NotNil(c.t, block, "the miner built no block")
	// the validator executes it, votes for it and commits it, or else waits for another round
	stop := make(chan struct{})
	timer := time.AfterFunc(30*time.Second, func() { close(stop) })
	defer timer.Stop()
	committed, err := c.engine.Seal(c.chain, block, stop)
	require.NoError(c.t, err)
	require.NotNil(c.t, committed, "the validator does not commit the block %d of its own miner", block.NumberU64())
	return committed
}

func (c *contractChain) insert(block *types.Block) {
	_, err := c.chain.InsertChain(types.Blocks{block})
	require.NoError(c.t, err, "the miner's own node imports block %d", block.NumberU64())
	require.NoError(c.t, c.pool.Sync())
}

// send signs a transaction of the user and adds it to the pool.
func (c *contractChain) send(tx types.TxData) {
	signed, err := types.SignNewTx(c.userKey, types.LatestSigner(c.config), tx)
	require.NoError(c.t, err)
	require.NoError(c.t, c.pool.Add([]*types.Transaction{signed}, true, true)[0])
}

// imports checks that a node which has not built the blocks imports them.
func (c *contractChain) imports(blocks ...*types.Block) {
	other, _ := c.newNode()
	_, err := other.InsertChain(blocks)
	require.NoError(c.t, err, "another node imports the blocks of the miner")
}

func transfer(nonce uint64, price int64) *types.LegacyTx {
	to := common.Address{0xaa}
	return &types.LegacyTx{Nonce: nonce, To: &to, Value: big.NewInt(1), Gas: 21000, GasPrice: big.NewInt(price)}
}

func TestMinedBlockWithFeesIsImported(t *testing.T) {
	for name, price := range map[string]int64{"no fee": 0, "a fee": 1_000_000_000} {
		t.Run(name, func(t *testing.T) {
			c := newContractChain(t, nil)
			first := c.mine()
			c.insert(first)
			c.send(transfer(0, price))
			second := c.mine()
			require.Len(t, second.Transactions(), 1)
			c.imports(first, second)
		})
	}
}

// A transaction of London pays the base fee and its tip, not its fee cap: the fees which the contract redistributes are
// the ones which it was paid.
func TestMinedBlockWithADynamicFeeIsImported(t *testing.T) {
	c := newContractChain(t, func(config *params.ChainConfig) {
		config.BerlinBlock, config.LondonBlock = big.NewInt(0), big.NewInt(0)
	})
	first := c.mine()
	c.insert(first)
	to := common.Address{0xaa}
	c.send(&types.DynamicFeeTx{ChainID: c.config.ChainID, To: &to, Gas: 21000,
		GasFeeCap: big.NewInt(100_000_000_000), GasTipCap: big.NewInt(1)})
	second := c.mine()
	require.Len(t, second.Transactions(), 1)
	c.imports(first, second)
}

// The operator raises the minimum gas price. A transaction which the pool admitted before stays in it, and the miner
// leaves it out: a block with it is refused.
func TestMinedBlockHasNoTransactionBelowTheMinimumGasPrice(t *testing.T) {
	c := newContractChain(t, func(config *params.ChainConfig) {
		config.AutonityContractConfig.MinGasPrice = 1000
	})
	first := c.mine()
	c.insert(first)

	contract, err := abi.JSON(strings.NewReader(c.config.AutonityContractConfig.ABI))
	require.NoError(t, err)
	data, err := contract.Pack("setMinimumGasPrice", big.NewInt(2000))
	require.NoError(t, err)
	to := crypto.CreateAddress(c.config.AutonityContractConfig.Deployer, 0)
	c.send(&types.LegacyTx{To: &to, Value: new(big.Int), Gas: 200000, GasPrice: big.NewInt(5000), Data: data})
	second := c.mine()
	require.Len(t, second.Transactions(), 1)

	// admitted while the minimum is still 1000: the head is block 1
	c.send(transfer(1, 1000))
	c.insert(second)
	third := c.mine()
	require.Empty(t, third.Transactions())
	c.insert(third)

	// one which pays the new minimum replaces it
	c.send(transfer(1, 2000))
	fourth := c.mine()
	require.Len(t, fourth.Transactions(), 1)
	c.imports(first, second, third, fourth)
}
