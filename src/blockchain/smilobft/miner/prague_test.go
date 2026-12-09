package miner

import (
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
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/txpool/blobpool"
	"go-smilo/src/blockchain/smilobft/core/txpool/legacypool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// The worker builds a block of the Prague fork from the pool: a set code transaction (EIP-7702) and a call of the
// withdrawal queue contract (EIP-7002) go in, the parent hash goes to the history storage contract (EIP-2935), the
// header commits to the requests which the system calls at the end of the block give (EIP-7685), and the chain takes the block
// (so what the worker did is what the processing does).
func TestWorkerPragueBlock(t *testing.T) {
	senderKey, _ := crypto.GenerateKey()
	sender := crypto.PubkeyToAddress(senderKey.PublicKey)
	authorityKey, _ := crypto.GenerateKey()
	authority := crypto.PubkeyToAddress(authorityKey.PublicKey)
	target := common.Address{0xde, 0x1e}
	config := *params.AllEthashProtocolChanges
	config.IstanbulBlock, config.BerlinBlock, config.LondonBlock = new(big.Int), new(big.Int), new(big.Int)
	config.TerminalTotalDifficulty, config.TerminalTotalDifficultyPassed = new(big.Int), true
	config.ShanghaiTime, config.CancunTime, config.PragueTime = zero(0), zero(0), zero(0)

	var (
		engine = beacon.NewFaker()
		db     = rawdb.NewMemoryDatabase()
		funds  = new(big.Int).Mul(big.NewInt(1000000), big.NewInt(params.Ether))
		gspec  = core.Genesis{Config: &config, BaseFee: big.NewInt(params.InitialBaseFee), GasLimit: params.MinGasLimit, Alloc: core.GenesisAlloc{
			sender:                           {Balance: funds},
			authority:                        {Balance: funds},
			target:                           {Balance: common.Big0, Code: []byte{byte(vm.CALLER), byte(vm.PUSH1), 0, byte(vm.SSTORE), byte(vm.STOP)}},
			params.BeaconRootsAddress:        {Balance: common.Big0, Nonce: 1, Code: params.BeaconRootsCode},
			params.HistoryStorageAddress:     {Balance: common.Big0, Nonce: 1, Code: params.HistoryStorageCode},
			params.WithdrawalQueueAddress:    {Balance: common.Big0, Nonce: 1, Code: params.WithdrawalQueueCode},
			params.ConsolidationQueueAddress: {Balance: common.Big0, Nonce: 1, Code: params.ConsolidationQueueCode},
		}}
	)
	genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := core.NewBlockChain(db, nil, gspec.Config, engine, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	// a few blocks, so that the senders have SmiloPay
	blocks, _ := core.GenerateChain(&config, genesis, engine, db, 60, func(i int, gen *core.BlockGen) {})
	_, err = chain.InsertChain(blocks)
	require.NoError(t, err)

	legacy := legacypool.New(legacypool.DefaultConfig, chain)
	blobs := blobpool.New(blobpool.Config{Datadir: t.TempDir(), Datacap: 1 << 30, PriceBump: 100}, &blobChain{chain}, nil)
	pool, err := txpool.New(1, chain, []txpool.SubPool{legacy, blobs})
	require.NoError(t, err)
	defer pool.Close()

	signer := types.LatestSigner(&config)
	auth, err := types.SignSetCode(authorityKey, types.SetCodeAuthorization{ChainID: *uint256.MustFromBig(config.ChainID), Address: target, Nonce: 0})
	require.NoError(t, err)
	setCode, err := types.SignTx(types.NewTx(&types.SetCodeTx{
		ChainID: uint256.MustFromBig(config.ChainID), Nonce: 0, GasTipCap: uint256.NewInt(2), GasFeeCap: uint256.NewInt(10 * params.InitialBaseFee),
		Gas: 100000, To: authority, Value: new(uint256.Int), AuthList: []types.SetCodeAuthorization{auth},
	}), signer, senderKey)
	require.NoError(t, err)
	withdrawal := make([]byte, 56)
	withdrawal[0], withdrawal[55] = 0xaa, 0x07
	request, err := types.SignTx(types.NewTx(&types.DynamicFeeTx{
		ChainID: config.ChainID, Nonce: 1, GasTipCap: big.NewInt(2), GasFeeCap: big.NewInt(10 * params.InitialBaseFee),
		Gas: 300000, To: &params.WithdrawalQueueAddress, Value: big.NewInt(1), Data: withdrawal,
	}), signer, senderKey)
	require.NoError(t, err)
	for _, err := range pool.Add([]*types.Transaction{setCode, request}, true, true) {
		require.NoError(t, err)
	}
	require.True(t, legacy.Has(setCode.Hash()), "the pool takes the set code transaction")

	backend := &testWorkerBackend{db: db, chain: chain, txPool: pool}
	w := newWorker(testConfig, &config, engine, common.Address{}, backend, new(cmn.TypeMux), minBlocksEmptyMining)
	defer w.close()

	parent := chain.CurrentBlock()
	beaconRoot := common.Hash{0xbe, 0xac}
	block, fees, _, requests, err := w.getSealingBlock(parent.Hash(), parent.Time+12, common.Address{0xc0}, common.Hash{0x01}, types.Withdrawals{}, &beaconRoot, false)
	require.NoError(t, err)
	require.Len(t, block.Transactions(), 2)
	require.True(t, fees.Sign() > 0)
	require.NotNil(t, block.RequestsHash())
	require.Len(t, requests, 1, "the withdrawal request")
	require.Equal(t, byte(0x01), requests[0][0])
	require.Equal(t, types.CalcRequestsHash(requests), *block.RequestsHash(), "the header commits to the requests")
	require.NotEqual(t, types.EmptyRequestsHash, *block.RequestsHash())

	// an empty block commits to no request
	empty, _, _, noRequests, err := w.getSealingBlock(parent.Hash(), parent.Time+12, common.Address{0xc0}, common.Hash{0x01}, types.Withdrawals{}, &beaconRoot, true)
	require.NoError(t, err)
	require.Empty(t, noRequests)
	require.Equal(t, types.EmptyRequestsHash, *empty.RequestsHash())

	// the chain takes the block: its state root is the one of the processing
	_, err = chain.InsertChain([]*types.Block{block})
	require.NoError(t, err)
	for _, receipt := range chain.GetReceiptsByHash(block.Hash()) {
		require.Equal(t, types.ReceiptStatusSuccessful, receipt.Status)
	}
	statedb, _, err := chain.State()
	require.NoError(t, err)
	require.Equal(t, types.AddressToDelegation(target), statedb.GetCode(authority), "the delegation of the authorization")
	require.Equal(t, common.BytesToHash(sender.Bytes()), statedb.GetState(authority, common.Hash{}), "the code of the delegation ran")
	slot := common.BigToHash(new(big.Int).SetUint64(block.NumberU64() - 1))
	require.Equal(t, parent.Hash(), statedb.GetState(params.HistoryStorageAddress, slot), "the parent hash in the history storage contract")
}
