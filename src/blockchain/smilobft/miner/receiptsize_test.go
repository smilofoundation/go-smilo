package miner

import (
	"crypto/ecdsa"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus/beacon"
	"go-smilo/src/blockchain/smilobft/consensus/reproposal/reproposaltest"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/txpool/legacypool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/private"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// The logs of the waiting transactions would make receipts which no node can send: the block takes what fits. A transaction
// which alone does not fit is left out, the ones of other senders are taken after it, and the chain takes the block, so the
// state is the one of the transactions which are in it.
func TestWorkerReceiptSizeLimit(t *testing.T) {
	config := *params.AllEthashProtocolChanges
	config.IstanbulBlock, config.BerlinBlock, config.LondonBlock = new(big.Int), new(big.Int), new(big.Int)
	config.TerminalTotalDifficulty, config.TerminalTotalDifficultyPassed = new(big.Int), true
	config.ShanghaiTime, config.CancunTime = zero(0), zero(0)
	config.NoSmiloPay = true // the senders need a lot of gas at once; the rule has nothing to do with who pays

	// logs 128 KiB of memory as often as the first word of the call data says
	logger := common.Address{0xbb}
	code := common.FromHex("6000355b620200006000a06001900380600357" + "00")

	big1, _ := crypto.GenerateKey()
	medium, _ := crypto.GenerateKey()
	small, _ := crypto.GenerateKey()
	funds := new(big.Int).Mul(big.NewInt(1000000), big.NewInt(params.Ether))
	var (
		engine = beacon.NewFaker()
		db     = rawdb.NewMemoryDatabase()
		gspec  = core.Genesis{Config: &config, BaseFee: big.NewInt(params.InitialBaseFee), GasLimit: 500_000_000, Alloc: core.GenesisAlloc{
			crypto.PubkeyToAddress(big1.PublicKey):   {Balance: funds},
			crypto.PubkeyToAddress(medium.PublicKey): {Balance: funds},
			crypto.PubkeyToAddress(small.PublicKey):  {Balance: funds},
			logger:                                   {Code: code, Balance: new(big.Int)},
			params.BeaconRootsAddress:                {Balance: common.Big0, Nonce: 1, Code: params.BeaconRootsCode},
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
	call := func(key *ecdsa.PrivateKey, nonce uint64, tip int64, gas uint64, to common.Address, logs int64) *types.Transaction {
		tx, err := types.SignTx(types.NewTx(&types.DynamicFeeTx{
			ChainID: config.ChainID, Nonce: nonce, GasTipCap: big.NewInt(tip), GasFeeCap: big.NewInt(10 * params.InitialBaseFee),
			Gas: gas, To: &to, Data: common.BigToHash(big.NewInt(logs)).Bytes(),
		}), signer, key)
		require.NoError(t, err)
		return tx
	}
	// 12.5 MiB of logs, then three times 3 MiB, then a transaction without logs which needs most of the gas of the block: it
	// fits only if the gas of the ones left out is given back
	tooLarge := call(big1, 0, 100, 150_000_000, logger, 100)
	three := []*types.Transaction{call(medium, 0, 50, 30_000_000, logger, 24), call(medium, 1, 50, 30_000_000, logger, 24),
		call(medium, 2, 50, 30_000_000, logger, 24)}
	last := call(small, 0, 2, 400_000_000, common.Address{0xcc}, 0)
	for _, err := range pool.Add(append([]*types.Transaction{tooLarge, last}, three...), true, true) {
		require.NoError(t, err)
	}

	backend := &testWorkerBackend{db: db, chain: chain, txPool: pool}
	w := newWorker(testConfig, &config, engine, common.Address{}, backend, new(cmn.TypeMux), minBlocksEmptyMining)
	defer w.close()

	parent := chain.CurrentBlock()
	beaconRoot := common.Hash{0xbe, 0xac}
	block, _, _, _, err := w.getSealingBlock(parent.Hash(), parent.Time+12, common.Address{0xc0}, common.Hash{0x01}, types.Withdrawals{}, &beaconRoot, false)
	require.NoError(t, err)

	var in []common.Hash
	for _, tx := range block.Transactions() {
		in = append(in, tx.Hash())
	}
	require.Equal(t, []common.Hash{three[0].Hash(), three[1].Hash(), last.Hash()}, in)
	_, err = chain.InsertChain([]*types.Block{block})
	require.NoError(t, err)
	receipts := chain.GetReceiptsByHash(block.Hash())
	for i, r := range receipts {
		require.Equal(t, types.ReceiptStatusSuccessful, r.Status, "transaction %d", i)
	}
	encoded, err := rlp.EncodeToBytes(receipts)
	require.NoError(t, err)
	require.Less(t, len(encoded), maxBlockReceiptBytes)
}

// A node which is a party to a private transaction keeps the private receipt: the larger of the two counts.
func TestReceiptSize(t *testing.T) {
	short := &types.Receipt{Status: types.ReceiptStatusSuccessful}
	long := &types.Receipt{Status: types.ReceiptStatusSuccessful, Logs: []*types.Log{{Data: make([]byte, 1000)}}}
	want, err := rlp.EncodeToBytes(long)
	require.NoError(t, err)
	for name, pair := range map[string][2]*types.Receipt{"public": {long, nil}, "private larger": {short, long}, "public larger": {long, short}} {
		size, err := receiptSize(pair[0], pair[1])
		require.NoError(t, err)
		require.Equal(t, uint64(len(want)), size, name)
	}
}

// An execution which is thrown away is paid by nobody. A transaction which no block takes is executed once, and a build
// throws away no more than about the gas of a block: the ones which may not fit are left for the next one.
func TestDiscardedExecutionsAreBounded(t *testing.T) {
	env, chain, gp, call := newReceiptWork(t)
	logger := common.Address{0xbb}
	var large []*types.Transaction
	for i := 0; i < 5; i++ {
		large = append(large, call(i, 150_000_000, logger, 100)) // 12.5 MiB of logs, about 105 million gas
	}
	small := call(5, 150_000_000, logger, 1)
	commit := func(tx *types.Transaction) error {
		env.state.SetTxContext(tx.Hash(), len(env.txs))
		env.privateState.SetTxContext(tx.Hash(), len(env.txs))
		err, _ := env.commitTransaction(tx, chain, common.Address{}, gp)
		return err
	}
	for _, tx := range large {
		require.Equal(t, errReceiptsFull, commit(tx))
	}
	require.Equal(t, 3, env.neverFit.Len(), "the fourth and the fifth were not executed: the gas of a block was thrown away")
	require.Equal(t, errReceiptsFull, commit(small), "one which may not fit is left for the next block too")

	// the next build: the three are known, so the other two are executed
	env.discardedGas = 0
	for _, tx := range large {
		require.Equal(t, errReceiptsFull, commit(tx))
	}
	require.Equal(t, 5, env.neverFit.Len())
	require.Less(t, env.discardedGas, env.header.GasLimit, "only two executions this time")
	require.NoError(t, commit(small))
	require.Len(t, env.txs, 1)
}

// A transaction which is left out leaves nothing behind: not in the state, not in the private state of a party to it, not
// in the gas of the block.
func TestPrivateTransactionWithLargeReceiptIsUndone(t *testing.T) {
	saved := private.VaultInstance
	defer func() { private.VaultInstance = saved }()
	// the payload of the private transaction is a contract creation which logs 12.5 MiB
	private.VaultInstance = stubVault(reproposaltest.LogTx(0, 100, new(big.Int)).Data())

	env, chain, gp, _ := newReceiptWork(t)
	key, sender := env.keys(0)
	tx, err := types.SignTx(types.NewContractCreation(0, new(big.Int), 150_000_000, new(big.Int), make([]byte, 64)), types.QuorumPrivateTxSigner{}, key)
	require.NoError(t, err)
	require.True(t, tx.IsPrivate())
	contract := crypto.CreateAddress(sender, 0)
	gasLeft := gp.Gas()

	env.state.SetTxContext(tx.Hash(), 0)
	env.privateState.SetTxContext(tx.Hash(), 0)
	err, _ = env.commitTransaction(tx, chain, common.Address{}, gp)
	require.Equal(t, errReceiptsFull, err)
	require.Zero(t, env.state.GetNonce(sender), "the public state")
	require.Zero(t, env.privateState.GetNonce(contract), "the private state")
	require.Equal(t, gasLeft, gp.Gas())
	require.Zero(t, env.header.GasUsed)
	require.Empty(t, env.txs)
	require.Empty(t, env.receipts)
	require.Empty(t, env.vaultReceipts)
	require.Equal(t, tx.Gas(), env.discardedGas, "the whole gas limit of a private transaction counts as thrown away")
}

// The estimate before a transaction is finalised is not below the receipt which it gets.
func TestLogsSizeCoversTheReceipt(t *testing.T) {
	logs := []*types.Log{{Address: common.Address{1}, Topics: []common.Hash{{1}, {2}}, Data: make([]byte, 70000)}}
	for _, r := range []*types.Receipt{
		types.NewReceipt(make([]byte, 32), false, 1<<60),
		{Type: types.BlobTxType, Status: types.ReceiptStatusSuccessful, CumulativeGasUsed: 1 << 60},
	} {
		r.Logs = logs
		r.Bloom = types.CreateBloom(r)
		actual, err := receiptSize(r, nil)
		require.NoError(t, err)
		for name, pair := range map[string][2][]*types.Log{"public": {logs, nil}, "private": {nil, logs}} {
			estimate, err := logsSize(1<<60, pair[0], pair[1])
			require.NoError(t, err)
			require.GreaterOrEqual(t, estimate, actual, name)
			require.Less(t, estimate, actual+100, name)
		}
	}
}
