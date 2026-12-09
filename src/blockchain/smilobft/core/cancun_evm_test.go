package core

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/beacon"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/trie"
)

// cancunChainTest runs the blocks which gen makes on a chain with the accounts of alloc, and gives the chain.
func cancunChainTest(t *testing.T, config *params.ChainConfig, alloc GenesisAlloc, n int, gen func(int, *BlockGen)) (*BlockChain, []*types.Block) {
	t.Helper()
	var (
		engine  = beacon.NewFaker()
		gspec   = &Genesis{Config: config, Alloc: alloc, BaseFee: big.NewInt(params.InitialBaseFee), Difficulty: common.Big0, GasLimit: params.MinGasLimit}
		gendb   = rawdb.NewMemoryDatabase()
		genesis = gspec.MustCommit(gendb, trie.NewDatabase(gendb, trie.HashDefaults))
	)
	blocks, _ := GenerateChain(config, genesis, engine, gendb, n, gen)
	db := rawdb.NewMemoryDatabase()
	gspec.MustCommit(db, trie.NewDatabase(db, trie.HashDefaults))
	chain, err := NewBlockChain(db, nil, gspec.Config, engine, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	t.Cleanup(chain.Stop)
	i, err := chain.InsertChain(blocks)
	require.NoError(t, err, "block %d", i)
	return chain, blocks
}

// the code of the contract which EIP-4788 deploys (the version of go-ethereum 1.13.1, with a ring buffer of 98304
// timestamps)
var beaconRootsCode = common.FromHex("0x3373fffffffffffffffffffffffffffffffffffffffe14604457602036146024575f5ffd5b620180005f350680545f35146037575f5ffd5b6201800001545f5260205ff35b42620180004206555f3562018000420662018000015500")

// The block of the Cancun fork gives the beacon root of its parent to the beacon roots contract before its
// transactions, and a chain which has no such contract is not hurt by it.
func TestCancunBeaconRoot(t *testing.T) {
	key, _ := crypto.HexToECDSA("b71c71a67e1177ad4e901695e1b4b9ee17ae16c6668d313eac2f96dbcda3f291")
	sender := crypto.PubkeyToAddress(key.PublicKey)
	funds := new(big.Int).Mul(big.NewInt(1000000), big.NewInt(params.Ether))
	config := cancunTestConfig(u64(0))
	root := common.HexToHash("0xcafe0001")

	chain, blocks := cancunChainTest(t, config, GenesisAlloc{
		sender:                           {Balance: funds},
		params.BeaconRootsStorageAddress: {Balance: common.Big0, Code: beaconRootsCode},
	}, 2, func(i int, gen *BlockGen) {
		if i == 1 {
			gen.SetParentBeaconRoot(root)
		}
	})
	statedb, _, err := chain.State()
	require.NoError(t, err)
	// the timestamps and the roots are in the contract: the timestamp at the slot and the root 98304 slots after
	for i, block := range blocks {
		want := common.Hash{} // the root of block 1 is the zero hash
		if i == 1 {
			want = root
		}
		slot := block.Time() % 98304
		require.Equal(t, common.BigToHash(new(big.Int).SetUint64(block.Time())), statedb.GetState(params.BeaconRootsStorageAddress, common.BigToHash(new(big.Int).SetUint64(slot))), "timestamp of block %d", i+1)
		require.Equal(t, want, statedb.GetState(params.BeaconRootsStorageAddress, common.BigToHash(new(big.Int).SetUint64(slot+98304))), "root of block %d", i+1)
		require.NotNil(t, block.BeaconRoot())
	}

	// a chain without the contract imports the same blocks: the call goes to an account without code
	_, _ = cancunChainTest(t, config, GenesisAlloc{sender: {Balance: funds}}, 2, nil)
}

// The opcodes of the Cancun fork run in a block of the fork: TSTORE and TLOAD (EIP-1153), MCOPY (EIP-5656) and
// BLOBHASH (EIP-4844). Before the fork they are invalid.
func TestCancunOpcodes(t *testing.T) {
	key, _ := crypto.HexToECDSA("b71c71a67e1177ad4e901695e1b4b9ee17ae16c6668d313eac2f96dbcda3f291")
	sender := crypto.PubkeyToAddress(key.PublicKey)
	funds := new(big.Int).Mul(big.NewInt(1000000), big.NewInt(params.Ether))
	contract := common.Address{0xc0}
	word := common.HexToHash("0x1122334455667788990011223344556677889900112233445566778899001122")

	code := []byte{
		byte(vm.PUSH1), 0x42, byte(vm.PUSH1), 0x01, byte(vm.TSTORE), // TSTORE(1, 0x42)
		byte(vm.PUSH1), 0x01, byte(vm.TLOAD), byte(vm.PUSH1), 0x00, byte(vm.SSTORE), // slot 0 = TLOAD(1)
		byte(vm.PUSH32)}
	code = append(code, word[:]...)
	code = append(code,
		byte(vm.PUSH1), 0x00, byte(vm.MSTORE), // memory[0:32] = word
		byte(vm.PUSH1), 0x20, byte(vm.PUSH1), 0x00, byte(vm.PUSH1), 0x20, byte(vm.MCOPY), // MCOPY(32, 0, 32)
		byte(vm.PUSH1), 0x20, byte(vm.MLOAD), byte(vm.PUSH1), 0x01, byte(vm.SSTORE), // slot 1 = memory[32:64]
		byte(vm.PUSH1), 0x00, byte(vm.BLOBHASH), byte(vm.PUSH1), 0x02, byte(vm.SSTORE), // slot 2 = BLOBHASH(0)
		byte(vm.STOP),
	)

	run := func(cancun *uint64) (*BlockChain, []*types.Block) {
		config := cancunTestConfig(cancun)
		signer := types.LatestSigner(config)
		inFork := *cancun == 0
		return cancunChainTest(t, config, GenesisAlloc{sender: {Balance: funds}, contract: {Balance: common.Big0, Code: code}}, 1, func(i int, gen *BlockGen) {
			var tx *types.Transaction
			if inFork {
				gen.SetBlobGas(params.BlobTxBlobGasPerBlob)
				tx, _ = types.SignTx(types.NewTx(&types.BlobTx{
					ChainID: uint256.MustFromBig(config.ChainID), GasTipCap: uint256.NewInt(2), GasFeeCap: uint256.NewInt(10 * params.InitialBaseFee),
					Gas: 200000, To: contract, Value: new(uint256.Int), BlobFeeCap: uint256.NewInt(100), BlobHashes: []common.Hash{blobTestHash(7)},
				}), signer, key)
			} else {
				tx, _ = types.SignTx(types.NewTx(&types.DynamicFeeTx{
					ChainID: config.ChainID, GasTipCap: big.NewInt(2), GasFeeCap: big.NewInt(10 * params.InitialBaseFee),
					Gas: 200000, To: &contract,
				}), signer, key)
			}
			gen.AddTx(tx)
		})
	}

	// in the fork
	chain, blocks := run(u64(0))
	statedb, _, err := chain.State()
	require.NoError(t, err)
	require.Equal(t, common.BytesToHash([]byte{0x42}), statedb.GetState(contract, common.Hash{}), "TLOAD of what TSTORE stored")
	require.Equal(t, word, statedb.GetState(contract, common.BigToHash(common.Big1)), "MCOPY")
	require.Equal(t, blobTestHash(7), statedb.GetState(contract, common.BigToHash(common.Big2)), "BLOBHASH")
	receipts := chain.GetReceiptsByHash(blocks[0].Hash())
	require.Equal(t, types.ReceiptStatusSuccessful, receipts[0].Status)
	// the transient storage is gone at the end of the transaction, in the state itself
	require.Equal(t, common.Hash{}, statedb.GetTransientState(contract, common.BigToHash(common.Big1)))

	// before the fork (the fork is a day after the block) the opcodes are invalid: the transaction fails
	chain, blocks = run(u64(86400))
	receipts = chain.GetReceiptsByHash(blocks[0].Hash())
	require.Equal(t, types.ReceiptStatusFailed, receipts[0].Status, "TSTORE is not an opcode before the fork")
	statedb, _, err = chain.State()
	require.NoError(t, err)
	require.Equal(t, common.Hash{}, statedb.GetState(contract, common.Hash{}))
}

// The selfdestruct of EIP-6780 (Cancun) only destroys a contract which was created in the same transaction. It
// still moves the balance. Before the fork it destroys any contract.
func TestCancunSelfdestruct(t *testing.T) {
	key, _ := crypto.HexToECDSA("b71c71a67e1177ad4e901695e1b4b9ee17ae16c6668d313eac2f96dbcda3f291")
	sender := crypto.PubkeyToAddress(key.PublicKey)
	funds := new(big.Int).Mul(big.NewInt(1000000), big.NewInt(params.Ether))
	beneficiary := common.Address{0xbe}
	existing := common.Address{0xde}
	initcode := append(append([]byte{byte(vm.PUSH20)}, beneficiary[:]...), byte(vm.SELFDESTRUCT))
	// the code of an existing contract: selfdestruct to the beneficiary
	code := initcode

	run := func(cancun *uint64) (*BlockChain, []*types.Block) {
		config := cancunTestConfig(cancun)
		signer := types.LatestSigner(config)
		return cancunChainTest(t, config, GenesisAlloc{sender: {Balance: funds}, existing: {Balance: big.NewInt(1000), Code: code}}, 1, func(i int, gen *BlockGen) {
			call, _ := types.SignTx(types.NewTx(&types.DynamicFeeTx{
				ChainID: config.ChainID, Nonce: 0, GasTipCap: big.NewInt(2), GasFeeCap: big.NewInt(10 * params.InitialBaseFee), Gas: 100000, To: &existing,
			}), signer, key)
			gen.AddTx(call)
			// a contract which destroys itself in the transaction which creates it
			create, _ := types.SignTx(types.NewTx(&types.DynamicFeeTx{
				ChainID: config.ChainID, Nonce: 1, GasTipCap: big.NewInt(2), GasFeeCap: big.NewInt(10 * params.InitialBaseFee), Gas: 200000, Data: initcode,
			}), signer, key)
			gen.AddTx(create)
		})
	}
	created := crypto.CreateAddress(sender, 1)

	// Cancun: the old contract stays with its code, without the balance; the new one is gone
	chain, _ := run(u64(0))
	statedb, _, err := chain.State()
	require.NoError(t, err)
	require.True(t, statedb.Exist(existing), "a contract which existed is not destroyed")
	require.Equal(t, code, statedb.GetCode(existing))
	require.Equal(t, "0", statedb.GetBalance(existing).String(), "the balance went to the beneficiary")
	require.Equal(t, "1000", statedb.GetBalance(beneficiary).String())
	require.False(t, statedb.Exist(created), "a contract created in the transaction is destroyed")

	// before the fork both are destroyed
	chain, _ = run(u64(86400))
	statedb, _, err = chain.State()
	require.NoError(t, err)
	require.False(t, statedb.Exist(existing), "before Cancun a selfdestruct destroys the contract")
	require.Equal(t, "1000", statedb.GetBalance(beneficiary).String())
	require.False(t, statedb.Exist(created))
}
