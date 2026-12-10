package core

import (
	"errors"
	"math"
	"math/big"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/beacon"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// pragueTestConfig is the configuration of a chain which has the Prague fork at the given time (and the forks before
// it from its genesis). The engine of such a chain is the beacon engine: ethash and clique do not support the fork.
func pragueTestConfig(pragueTime *uint64) *params.ChainConfig {
	config := cancunTestConfig(u64(0))
	config.PragueTime = pragueTime
	return config
}

// pragueAlloc is the genesis allocation of a chain of the Prague fork: the system contracts of the fork have to be in
// the genesis (a chain has no way to deploy them later), and the accounts of the test.
func pragueAlloc(accounts GenesisAlloc) GenesisAlloc {
	alloc := GenesisAlloc{
		params.BeaconRootsAddress:        {Balance: common.Big0, Nonce: 1, Code: params.BeaconRootsCode},
		params.HistoryStorageAddress:     {Balance: common.Big0, Nonce: 1, Code: params.HistoryStorageCode},
		params.WithdrawalQueueAddress:    {Balance: common.Big0, Nonce: 1, Code: params.WithdrawalQueueCode},
		params.ConsolidationQueueAddress: {Balance: common.Big0, Nonce: 1, Code: params.ConsolidationQueueCode},
	}
	for addr, account := range accounts {
		alloc[addr] = account
	}
	return alloc
}

var (
	pragueSenderKey, _     = crypto.HexToECDSA("b71c71a67e1177ad4e901695e1b4b9ee17ae16c6668d313eac2f96dbcda3f291")
	pragueSender           = crypto.PubkeyToAddress(pragueSenderKey.PublicKey)
	pragueAuthorityKey, _  = crypto.HexToECDSA("8a1f9a8f95be41cd7ccb6168179afb4504aefe388d1e14474d32c45c72ce7b7a")
	pragueAuthority        = crypto.PubkeyToAddress(pragueAuthorityKey.PublicKey)
	pragueAuthority2Key, _ = crypto.HexToECDSA("49a7b37aa6f6645917e7b807e9d1c00d4fa71f18343b0d4122a4d2df64dd6fee")
	pragueAuthority2       = crypto.PubkeyToAddress(pragueAuthority2Key.PublicKey)
	pragueFunds            = new(big.Int).Mul(big.NewInt(1000000), big.NewInt(params.Ether))
	// the code which a delegation points to in the tests: it stores the caller in the slot 0 and the call value in the slot 1
	pragueDelegateCode = []byte{byte(vm.CALLER), byte(vm.PUSH1), 0x00, byte(vm.SSTORE), byte(vm.CALLVALUE), byte(vm.PUSH1), 0x01, byte(vm.SSTORE), byte(vm.STOP)}
	pragueDelegate     = common.Address{0xde, 0x1e}
)

// The set code transactions of the Prague fork go through the state transition (EIP-7702): the authority gets the
// delegation of its code and its nonce is increased, the code of the delegation runs in the account of the authority,
// the authority can send transactions, an invalid authorization is skipped and a delegation can be cleared. A chain
// which has not got to the fork refuses the transaction type.
func TestPragueSetCodeTransactions(t *testing.T) {
	config := pragueTestConfig(u64(0))
	signer := types.LatestSigner(config)
	to := common.Address{0xbb}
	chainID := config.ChainID.Uint64()
	alloc := pragueAlloc(GenesisAlloc{
		pragueSender:     {Balance: pragueFunds},
		pragueAuthority:  {Balance: pragueFunds},
		pragueAuthority2: {Balance: pragueFunds},
		pragueDelegate:   {Balance: common.Big0, Code: pragueDelegateCode},
	})
	setCodeTx := func(nonce uint64, target common.Address, auths ...types.SetCodeAuthorization) *types.Transaction {
		tx, err := types.SignTx(types.NewTx(&types.SetCodeTx{
			ChainID: uint256.MustFromBig(config.ChainID), Nonce: nonce, GasTipCap: uint256.NewInt(2), GasFeeCap: uint256.NewInt(10 * params.InitialBaseFee),
			Gas: 200000, To: target, Value: uint256.NewInt(5), AuthList: auths,
		}), signer, pragueSenderKey)
		require.NoError(t, err)
		return tx
	}
	authority2 := func(chain, nonce uint64, target common.Address) types.SetCodeAuthorization {
		auth, err := types.SignSetCode(pragueAuthority2Key, types.SetCodeAuthorization{ChainID: *uint256.NewInt(chain), Address: target, Nonce: nonce})
		require.NoError(t, err)
		return auth
	}
	authority1 := func(chain, nonce uint64, target common.Address) types.SetCodeAuthorization {
		auth, err := types.SignSetCode(pragueAuthorityKey, types.SetCodeAuthorization{ChainID: *uint256.NewInt(chain), Address: target, Nonce: nonce})
		require.NoError(t, err)
		return auth
	}

	chain, blocks := cancunChainTest(t, config, alloc, 3, func(i int, gen *BlockGen) {
		switch i {
		case 0:
			// the authority 1 delegates (valid), the authority 2 has the wrong nonce (skipped)
			gen.AddTx(setCodeTx(0, pragueAuthority, authority1(chainID, 0, pragueDelegate), authority2(chainID, 7, pragueDelegate)))
		case 1:
			// the delegated authority sends a transaction itself (it is still an EOA) and is called by the sender
			tx, err := types.SignTx(types.NewTx(&types.DynamicFeeTx{
				ChainID: config.ChainID, Nonce: 1, GasTipCap: big.NewInt(2), GasFeeCap: big.NewInt(10 * params.InitialBaseFee),
				Gas: 21000, To: &to, Value: big.NewInt(1),
			}), signer, pragueAuthorityKey)
			require.NoError(t, err)
			gen.AddTx(tx)
			call, err := types.SignTx(types.NewTx(&types.DynamicFeeTx{
				ChainID: config.ChainID, Nonce: 1, GasTipCap: big.NewInt(2), GasFeeCap: big.NewInt(10 * params.InitialBaseFee),
				Gas: 100000, To: &pragueAuthority, Value: big.NewInt(3),
			}), signer, pragueSenderKey)
			require.NoError(t, err)
			gen.AddTx(call)
		case 2:
			// the authority clears its delegation (the nonce is the one of its transactions: 2)
			// and the chain id 0 of an authorization is valid on every chain
			gen.AddTx(setCodeTx(2, pragueAuthority, authority1(0, 2, common.Address{}), authority2(0, 0, pragueDelegate)))
		}
	})

	// block 1
	state1, _, err := chain.StateAt(blocks[0].Root())
	require.NoError(t, err)
	require.Equal(t, types.AddressToDelegation(pragueDelegate), state1.GetCode(pragueAuthority), "the delegation of the valid authorization")
	require.Equal(t, uint64(1), state1.GetNonce(pragueAuthority), "the nonce of the authority is increased by the authorization")
	require.Empty(t, state1.GetCode(pragueAuthority2), "the authorization with the wrong nonce is skipped")
	require.Equal(t, uint64(0), state1.GetNonce(pragueAuthority2))
	require.Equal(t, uint64(1), state1.GetNonce(pragueSender))
	// the call of the transaction ran the delegate code in the account of the authority
	require.Equal(t, common.BytesToHash(pragueSender.Bytes()), state1.GetState(pragueAuthority, common.Hash{}), "caller")
	require.Equal(t, common.BigToHash(big.NewInt(5)), state1.GetState(pragueAuthority, common.BigToHash(big.NewInt(1))), "value")
	receipts := chain.GetReceiptsByHash(blocks[0].Hash())
	require.Len(t, receipts, 1)
	require.Equal(t, types.ReceiptStatusSuccessful, receipts[0].Status)
	require.Equal(t, uint8(types.SetCodeTxType), receipts[0].Type)
	// two authorizations cost 25000 each, the second is not refunded because it is skipped: its account exists
	// anyway, so the first one gets the refund of the account which exists
	require.True(t, receipts[0].GasUsed > 21000+2*25000-12500-5000, "gas used %d", receipts[0].GasUsed)
	// the fee is paid like any other fee: SmiloPay and coin of the sender are the gas used at the price of the block
	pre, err := state0(chain, chain.Genesis())
	require.NoError(t, err)
	price := new(big.Int).Add(blocks[0].BaseFee(), big.NewInt(2))
	paid := new(big.Int).Mul(new(big.Int).SetUint64(receipts[0].GasUsed), price)
	require.Equal(t, paid.String(), new(big.Int).Sub(pre.GetSmiloPay(pragueSender, blocks[0].Number()), state1.GetSmiloPay(pragueSender, blocks[0].Number())).String(), "SmiloPay of the sender")
	lost := new(big.Int).Sub(pre.GetBalance(pragueSender).ToBig(), state1.GetBalance(pragueSender).ToBig())
	require.Equal(t, new(big.Int).Add(paid, big.NewInt(5)).String(), lost.String(), "coin of the sender: the fee and the value")

	// block 2: the delegated account sent a transaction (its nonce is 2 now), and the call ran the delegate code
	state2, _, err := chain.StateAt(blocks[1].Root())
	require.NoError(t, err)
	require.Equal(t, uint64(2), state2.GetNonce(pragueAuthority))
	require.Equal(t, common.BigToHash(big.NewInt(3)), state2.GetState(pragueAuthority, common.BigToHash(big.NewInt(1))))
	require.Equal(t, big.NewInt(1).String(), state2.GetBalance(to).String())
	for _, receipt := range chain.GetReceiptsByHash(blocks[1].Hash()) {
		require.Equal(t, types.ReceiptStatusSuccessful, receipt.Status)
	}

	// block 3: the delegation is cleared by the authorization of the zero address, the authority 2 delegates
	state3, _, err := chain.StateAt(blocks[2].Root())
	require.NoError(t, err)
	require.Empty(t, state3.GetCode(pragueAuthority), "the delegation is cleared")
	require.Equal(t, uint64(3), state3.GetNonce(pragueAuthority))
	require.Equal(t, types.AddressToDelegation(pragueDelegate), state3.GetCode(pragueAuthority2))

	// before the fork: the transaction type is not known
	preFork := cancunTestConfig(u64(0))
	preFork.PragueTime = u64(1000)
	_, err = types.Sender(types.MakeSigner(preFork, big.NewInt(1), 10), setCodeTx(0, pragueAuthority, authority1(chainID, 0, pragueDelegate)))
	requireErrorIs(t, err, types.ErrTxTypeNotSupported)
	_, err = types.Sender(types.MakeSigner(preFork, big.NewInt(1), 1000), setCodeTx(0, pragueAuthority, authority1(chainID, 0, pragueDelegate)))
	require.NoError(t, err)
	// a chain which never has the fork does not know it at all
	cancunOnly := cancunTestConfig(u64(0))
	_, err = types.Sender(types.MakeSigner(cancunOnly, big.NewInt(1), 1<<40), setCodeTx(0, pragueAuthority, authority1(chainID, 0, pragueDelegate)))
	requireErrorIs(t, err, types.ErrTxTypeNotSupported)
	require.Panics(t, func() {
		cancunChainTest(t, cancunOnly, alloc, 1, func(i int, gen *BlockGen) {
			gen.AddTx(setCodeTx(0, pragueAuthority, authority1(chainID, 0, pragueDelegate)))
		})
	})

	// a set code transaction can not be a private one, nor a contract creation: the type has no V of a private transaction
	require.False(t, setCodeTx(0, pragueAuthority, authority1(chainID, 0, pragueDelegate)).IsPrivate())
	// an empty authorization list is refused by the state transition
	require.Panics(t, func() {
		cancunChainTest(t, config, alloc, 1, func(i int, gen *BlockGen) { gen.AddTx(setCodeTx(0, pragueAuthority)) })
	})
}

// EIP-2935: the block of the Prague fork stores the hash of its parent in the history storage contract before any
// transaction (the system call is seen by a live tracer), and a chain without the contract is not hurt by it.
func TestPragueHistoryStorage(t *testing.T) {
	config := pragueTestConfig(u64(0))
	var starts, ends int
	tracer := &tracing.Hooks{
		OnSystemCallStart: func() { starts++ },
		OnSystemCallEnd:   func() { ends++ },
	}
	var (
		engine  = beacon.NewFaker()
		gspec   = &Genesis{Config: config, Alloc: pragueAlloc(GenesisAlloc{pragueSender: {Balance: pragueFunds}}), BaseFee: big.NewInt(params.InitialBaseFee), Difficulty: common.Big0, GasLimit: params.MinGasLimit}
		gendb   = rawdb.NewMemoryDatabase()
		genesis = gspec.MustCommit(gendb, triedb.NewDatabase(gendb, triedb.HashDefaults))
	)
	blocks, _ := GenerateChain(config, genesis, engine, gendb, 3, nil)
	db := rawdb.NewMemoryDatabase()
	gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := NewBlockChain(db, nil, gspec.Config, engine, vm.Config{Tracer: tracer}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	_, err = chain.InsertChain(blocks)
	require.NoError(t, err)

	statedb, _, err := chain.State()
	require.NoError(t, err)
	// the block n stores the hash of the block n-1 in the slot n-1 of the ring of 8191 hashes
	parent := genesis.Hash()
	for i, block := range blocks {
		slot := common.BigToHash(new(big.Int).SetUint64(uint64(i)))
		require.Equal(t, parent, statedb.GetState(params.HistoryStorageAddress, slot), "parent hash of block %d", i+1)
		parent = block.Hash()
	}
	// the system calls of every block: the beacon root, the parent hash, the withdrawal and consolidation queues
	require.Equal(t, 4*len(blocks), starts)
	require.Equal(t, starts, ends)
	// the contract answers the hash of a block of the window: the tests of the contract are the ones of the EIP, here
	// it is only checked that it is the contract of the specification
	require.Equal(t, params.HistoryStorageCode, statedb.GetCode(params.HistoryStorageAddress))

	// a chain of the fork without the contracts imports its blocks, which have the hash of no requests
	bare := GenesisAlloc{pragueSender: {Balance: pragueFunds}}
	_, bareBlocks := cancunChainTest(t, config, bare, 2, nil)
	for _, block := range bareBlocks {
		require.NotNil(t, block.RequestsHash())
		require.Equal(t, types.EmptyRequestsHash, *block.RequestsHash())
	}
}

// EIP-2935 is an unchecked system call: a history contract which reverts does not stop the chain (go-ethereum 1.17.7,
// before it panicked).
func TestPragueHistoryStorageRevert(t *testing.T) {
	alloc := pragueAlloc(GenesisAlloc{
		pragueSender:                 {Balance: pragueFunds},
		params.HistoryStorageAddress: {Balance: common.Big0, Nonce: 1, Code: common.FromHex("0x5f5ffd")}, // PUSH0 PUSH0 REVERT
	})
	chain, blocks := cancunChainTest(t, pragueTestConfig(u64(0)), alloc, 2, nil)
	require.Equal(t, blocks[len(blocks)-1].Hash(), chain.CurrentBlock().Hash())
}

// the data of a deposit event: it is ABI encoded, the request takes the fields at their positions
func depositEventData() []byte {
	data := make([]byte, 576)
	for i := range data {
		data[i] = byte(i % 251)
	}
	return data
}

// EIP-7685: a block of the Prague fork commits to its requests in its header. The requests are the deposits of the
// logs of the deposit contract (EIP-6110), and what the withdrawal (EIP-7002) and consolidation (EIP-7251) queue
// contracts hand out at the end of the block. A block with another hash is refused.
func TestPragueRequests(t *testing.T) {
	config := pragueTestConfig(u64(0))
	deposit := common.Address{0xde, 0x90}
	config.DepositContractAddress = deposit
	signer := types.LatestSigner(config)

	// the code of the deposit contract of the test: it logs the 576 bytes of data which follow its code
	data := depositEventData()
	code := []byte{
		byte(vm.PUSH2), 0x02, 0x40, // length
		byte(vm.PUSH1), 0x0c, // offset of the data in the code
		byte(vm.PUSH1), 0x00,
		byte(vm.CODECOPY),
		byte(vm.PUSH2), 0x02, 0x40, // length
		byte(vm.PUSH1), 0x00,
		byte(vm.LOG0), // a log without topic of the deposit contract is no deposit
		byte(vm.PUSH32),
	}
	code = append(code, depositTopic[:]...) // the topic of the deposit event
	code = append(code,
		byte(vm.PUSH2), 0x02, 0x40, // length
		byte(vm.PUSH1), 0x00,
		byte(vm.LOG1),
		byte(vm.STOP),
	)
	// patch the offset of the data: it follows the code
	code[4] = byte(len(code))
	code = append(code, data...)

	// the request of a withdrawal: the public key of the validator (48 bytes) and the amount (8 bytes) with a fee of 1 wei
	withdrawal := make([]byte, 56)
	for i := range withdrawal {
		withdrawal[i] = byte(0xa0 + i)
	}
	alloc := pragueAlloc(GenesisAlloc{pragueSender: {Balance: pragueFunds}, deposit: {Balance: common.Big0, Code: code}})
	tx := func(nonce uint64, to common.Address, value int64, data []byte) *types.Transaction {
		tx, err := types.SignTx(types.NewTx(&types.DynamicFeeTx{
			ChainID: config.ChainID, Nonce: nonce, GasTipCap: big.NewInt(2), GasFeeCap: big.NewInt(10 * params.InitialBaseFee),
			Gas: 300000, To: &to, Value: big.NewInt(value), Data: data,
		}), signer, pragueSenderKey)
		require.NoError(t, err)
		return tx
	}
	chain, blocks := cancunChainTest(t, config, alloc, 3, func(i int, gen *BlockGen) {
		switch i {
		case 0: // no request
		case 1:
			gen.AddTx(tx(0, deposit, 0, nil))
			gen.AddTx(tx(1, params.WithdrawalQueueAddress, 1, withdrawal))
		case 2: // the queue was handed out in the block before
		}
	})
	require.Equal(t, types.EmptyRequestsHash, *blocks[0].RequestsHash(), "no request")
	require.Equal(t, types.EmptyRequestsHash, *blocks[2].RequestsHash(), "the queue is empty again")

	// the request of the deposit: the fields of the event in the layout of the request (EIP-6110), then the one of
	// the withdrawal: the address of the sender and the 56 bytes
	depositRequest, err := types.DepositLogToRequest(data)
	require.NoError(t, err)
	require.Len(t, depositRequest, 192)
	// the queue contract gives the amount of the withdrawal (the last 8 bytes) in the other byte order
	queued := append(append([]byte{0x01}, pragueSender.Bytes()...), withdrawal[:48]...)
	for i := 7; i >= 0; i-- {
		queued = append(queued, withdrawal[48+i])
	}
	want := types.CalcRequestsHash([][]byte{append([]byte{0x00}, depositRequest...), queued})
	require.Equal(t, want, *blocks[1].RequestsHash(), "the requests of the block")
	require.NotEqual(t, types.EmptyRequestsHash, *blocks[1].RequestsHash())
	require.Len(t, chain.GetReceiptsByHash(blocks[1].Hash())[0].Logs, 2, "the deposit log and the log without topic")

	// a block which commits to other requests than the ones it makes is refused, and so is one of a chain before the fork
	// which has the field
	var (
		engine = beacon.NewFaker()
		gspec  = &Genesis{Config: config, Alloc: alloc, BaseFee: big.NewInt(params.InitialBaseFee), Difficulty: common.Big0, GasLimit: params.MinGasLimit}
		db     = rawdb.NewMemoryDatabase()
	)
	gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	bad, err := NewBlockChain(db, nil, gspec.Config, engine, vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer bad.Stop()
	header := blocks[0].Header()
	other := common.Hash{0x01}
	header.RequestsHash = &other
	_, err = bad.InsertChain([]*types.Block{types.NewBlockWithHeader(header).WithBody(types.Body{Withdrawals: blocks[0].Withdrawals()})})
	require.Error(t, err)
	require.True(t, strings.Contains(err.Error(), "requests hash"), "have %v", err)
}

// The data floor of EIP-7623: from the Prague fork a transaction pays at least the floor of its data, 10 gas per
// token (4 for a byte which is not zero, 1 for a zero) on top of 21000. The gas it used up to the floor is paid
// like the gas used is: SmiloPay and coin, to whom the chain gives the fee; and a transaction whose gas limit is
// below the floor is not valid.
func TestPragueFloorDataGas(t *testing.T) {
	from, to, coinbase := common.Address{1}, common.Address{2}, common.Address{3}
	const price = 1000000000
	data := make([]byte, 1000)
	for i := range data {
		data[i] = 0xff
	}
	intrinsic, err := IntrinsicGas(data, nil, nil, false, true, true, true)
	require.NoError(t, err)
	floor, err := FloorDataGas(data)
	require.NoError(t, err)
	require.Equal(t, uint64(21000+4*1000*10), floor)
	require.Equal(t, uint64(21000+16*1000), intrinsic)
	require.True(t, floor > intrinsic)

	zeros := make([]byte, 100)
	zfloor, err := FloorDataGas(zeros)
	require.NoError(t, err)
	require.Equal(t, uint64(21000+100*10), zfloor, "a zero byte is one token")
	_, err = FloorDataGas(nil)
	require.NoError(t, err)

	withPrague := func(c *params.ChainConfig, prague bool) *params.ChainConfig {
		c.LondonBlock = big.NewInt(0)
		c.ShanghaiTime = u64(0)
		c.CancunTime = u64(0)
		if prague {
			c.PragueTime = u64(0)
		}
		return c
	}
	cases := []struct {
		name     string
		config   func(prague bool) *params.ChainConfig
		paidTo   string
		contract common.Address
	}{
		{"Sport, gas refunded", func(p bool) *params.ChainConfig {
			return withPrague(feeTestConfig(func(c *params.ChainConfig) { c.Sport = &params.SportConfig{} }), p)
		}, "nobody", common.Address{}},
		{"Sport, gas not refunded", func(p bool) *params.ChainConfig {
			return withPrague(feeTestConfig(func(c *params.ChainConfig) { c.Sport, c.IsGasRefunded = &params.SportConfig{}, false }), p)
		}, "block producer", common.Address{}},
		{"Tendermint with the contract", func(p bool) *params.ChainConfig {
			return withPrague(feeTestConfig(func(c *params.ChainConfig) {
				c.Tendermint = &params.TendermintConfig{}
				c.AutonityContractConfig = &params.AutonityContractGenesis{Deployer: common.Address{9}}
			}), p)
		}, "contract", params.AutonityContractAddress},
	}
	for _, c := range cases {
		c := c
		for _, prague := range []bool{false, true} {
			name := c.name + ", before Prague"
			if prague {
				name = c.name + ", Prague"
			}
			t.Run(name, func(t *testing.T) {
				config := c.config(prague)
				var floorGas []uint64
				hooks := &tracing.Hooks{OnGasChange: func(old, new uint64, reason tracing.GasChangeReason) {
					if reason == tracing.GasChangeTxDataFloor {
						floorGas = append(floorGas, old-new)
					}
				}}
				run := func(gasLimit uint64) (*ExecutionResult, error, *state.StateDB, *big.Int, *big.Int) {
					statedb, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
					require.NoError(t, err)
					start := new(big.Int).Mul(big.NewInt(1000000), big.NewInt(params.Ether))
					statedb.SetBalance(from, uint256.MustFromBig(start), big.NewInt(0), tracing.BalanceChangeUnspecified)
					block := big.NewInt(1000)
					payBefore := statedb.GetSmiloPay(from, block)
					random := common.Hash{1}
					evm := vm.NewEVM(vm.BlockContext{
						CanTransfer: CanTransfer, Transfer: Transfer, GetHash: func(uint64) common.Hash { return common.Hash{} },
						Coinbase: coinbase, BlockNumber: block, Time: big.NewInt(1), GasLimit: math.MaxUint64,
						Difficulty: big.NewInt(0), BaseFee: new(big.Int), Random: &random,
					}, vm.TxContext{Origin: from, GasPrice: big.NewInt(price)}, statedb, statedb, config, vm.Config{Tracer: hooks})
					pool := new(GasPool).AddGas(10 * gasLimit)
					msg := newTestMessage(from, &to, 0, new(big.Int), gasLimit, big.NewInt(price), big.NewInt(price), big.NewInt(price), data, nil, true)
					result, err := ApplyMessage(evm, msg, pool)
					spent := new(big.Int).Sub(payBefore, statedb.GetSmiloPay(from, block))
					lost := new(big.Int).Sub(start, statedb.GetBalance(from).ToBig())
					return result, err, statedb, spent, lost
				}
				result, err, statedb, spent, lost := run(100000)
				require.NoError(t, err)
				require.False(t, result.Failed())
				want := intrinsic
				if prague {
					want = floor
				}
				require.Equal(t, want, result.UsedGas, "gas used")
				if prague {
					require.Equal(t, []uint64{floor - intrinsic}, floorGas, "the tracer hears of the gas up to the floor")
				} else {
					require.Empty(t, floorGas)
				}
				cost := new(big.Int).Mul(new(big.Int).SetUint64(want), big.NewInt(price))
				require.Equal(t, cost.String(), spent.String(), "SmiloPay spent: the gas used, up to the floor")
				wantLost, wantProducer, wantContract := cost, new(big.Int), new(big.Int)
				switch c.paidTo {
				case "nobody":
					wantLost = new(big.Int)
				case "block producer":
					wantProducer = cost
				case "contract":
					wantContract = cost
				}
				require.Equal(t, wantLost.String(), lost.String(), "coin the sender lost")
				require.Equal(t, wantProducer.String(), statedb.GetBalance(coinbase).String(), "coin of the block producer")
				if c.contract != (common.Address{}) {
					require.Equal(t, wantContract.String(), statedb.GetBalance(c.contract).String(), "coin of the contract")
				}

				// the gas limit has to cover the floor: with only the intrinsic gas the transaction is not valid
				_, err, _, _, _ = run(intrinsic + 1000)
				if prague {
					requireErrorIs(t, err, ErrFloorDataGas)
				} else {
					require.NoError(t, err)
				}
			})
		}
	}
}

// The precompiles of the fork: the ones of Cancun and the BLS12-381 of EIP-2537 from Prague (0x0b to 0x11), and the
// tracer hears of the data floor.
func TestPragueActivePrecompiles(t *testing.T) {
	cancun := cancunTestConfig(u64(0))
	prague := pragueTestConfig(u64(0))
	rulesAt := func(c *params.ChainConfig) params.Rules { return c.Rules(big.NewInt(1), true, 10) }
	have := vm.ActivePrecompiles(rulesAt(cancun))
	require.Len(t, have, 10, "Cancun")
	have = vm.ActivePrecompiles(rulesAt(prague))
	require.Len(t, have, 17, "Prague: the 10 of Cancun and the 7 of BLS12-381")
	set := map[common.Address]bool{}
	for _, addr := range have {
		set[addr] = true
	}
	for i := byte(1); i <= 0x11; i++ {
		require.True(t, set[common.BytesToAddress([]byte{i})], "precompile %#x", i)
	}
}

// requireErrorIs: the version of testify of go-smilo has no ErrorIs.
func requireErrorIs(t *testing.T, err, target error) {
	t.Helper()
	require.True(t, errors.Is(err, target), "have %v, want %v", err, target)
}

// callerCode is the code of a contract which calls the address once, without value and data.
func callerCode(target common.Address) []byte {
	code := []byte{
		byte(vm.PUSH1), 0, byte(vm.PUSH1), 0, byte(vm.PUSH1), 0, byte(vm.PUSH1), 0, byte(vm.PUSH1), 0,
		byte(vm.PUSH20),
	}
	code = append(code, target.Bytes()...)
	return append(code, byte(vm.GAS), byte(vm.CALL), byte(vm.POP), byte(vm.STOP))
}

// A call to an account which delegates its code runs the code it points to, and costs the access of the target on
// top of the one of the account (EIP-7702): 2600 more gas for the cold target than the call to a contract which has
// the same code. EXTCODESIZE and EXTCODEHASH see the delegation designator, not the code.
func TestPragueDelegationInCalls(t *testing.T) {
	config := pragueTestConfig(u64(0))
	signer := types.LatestSigner(config)
	var (
		plain      = common.Address{0xaa, 0x01} // has the code itself
		callsPlain = common.Address{0xaa, 0x02}
		callsAuth  = common.Address{0xaa, 0x03}
		sizeOf     = common.Address{0xaa, 0x04}
	)
	delegation := types.AddressToDelegation(pragueDelegate)
	sizeCode := append([]byte{byte(vm.PUSH20)}, pragueAuthority.Bytes()...)
	sizeCode = append(sizeCode, byte(vm.EXTCODESIZE), byte(vm.PUSH1), 0, byte(vm.SSTORE),
		byte(vm.PUSH20))
	sizeCode = append(sizeCode, pragueAuthority.Bytes()...)
	sizeCode = append(sizeCode, byte(vm.EXTCODEHASH), byte(vm.PUSH1), 1, byte(vm.SSTORE), byte(vm.STOP))
	alloc := pragueAlloc(GenesisAlloc{
		pragueSender:    {Balance: pragueFunds},
		pragueDelegate:  {Balance: common.Big0, Code: pragueDelegateCode},
		pragueAuthority: {Balance: common.Big0, Nonce: 1, Code: delegation},
		plain:           {Balance: common.Big0, Code: pragueDelegateCode},
		callsPlain:      {Balance: common.Big0, Code: callerCode(plain)},
		callsAuth:       {Balance: common.Big0, Code: callerCode(pragueAuthority)},
		sizeOf:          {Balance: common.Big0, Code: sizeCode},
	})
	chain, blocks := cancunChainTest(t, config, alloc, 3, func(i int, gen *BlockGen) {
		target := []common.Address{callsPlain, callsAuth, sizeOf}[i]
		tx, err := types.SignTx(types.NewTx(&types.DynamicFeeTx{
			ChainID: config.ChainID, Nonce: uint64(i), GasTipCap: big.NewInt(2), GasFeeCap: big.NewInt(10 * params.InitialBaseFee),
			Gas: 200000, To: &target,
		}), signer, pragueSenderKey)
		require.NoError(t, err)
		gen.AddTx(tx)
	})
	used := make([]uint64, 3)
	for i, block := range blocks {
		receipts := chain.GetReceiptsByHash(block.Hash())
		require.Equal(t, types.ReceiptStatusSuccessful, receipts[0].Status, "block %d", i+1)
		used[i] = receipts[0].GasUsed
	}
	require.Equal(t, used[0]+params.ColdAccountAccessCostEIP2929, used[1], "the delegation costs the cold access of its target")

	statedb, _, err := chain.State()
	require.NoError(t, err)
	// the code of the delegation ran in the account of the contract which called: it stored the caller (a contract)
	require.Equal(t, common.BytesToHash(callsAuth.Bytes()), statedb.GetState(pragueAuthority, common.Hash{}))
	require.Equal(t, common.BytesToHash(callsPlain.Bytes()), statedb.GetState(plain, common.Hash{}))
	// the designator is what the code of the account is
	require.Equal(t, common.BigToHash(big.NewInt(int64(len(delegation)))), statedb.GetState(sizeOf, common.Hash{}), "EXTCODESIZE")
	require.Equal(t, crypto.Keccak256Hash(delegation), statedb.GetState(sizeOf, common.BigToHash(common.Big1)), "EXTCODEHASH")
}

// A live tracer hears of what Prague changes: the code of the authority changes to the delegation designator and
// its nonce changes (EIP-7702), the transaction pays the gas up to the data floor (EIP-7623) and the system calls
// of the block are between their start and end hooks (the one with the context of the VM first).
func TestPragueTracing(t *testing.T) {
	config := pragueTestConfig(u64(0))
	signer := types.LatestSigner(config)
	alloc := pragueAlloc(GenesisAlloc{
		pragueSender:    {Balance: pragueFunds},
		pragueAuthority: {Balance: pragueFunds},
		pragueDelegate:  {Balance: common.Big0, Code: pragueDelegateCode},
	})
	var (
		engine  = beacon.NewFaker()
		gspec   = &Genesis{Config: config, Alloc: alloc, BaseFee: big.NewInt(params.InitialBaseFee), Difficulty: common.Big0, GasLimit: params.MinGasLimit}
		gendb   = rawdb.NewMemoryDatabase()
		genesis = gspec.MustCommit(gendb, triedb.NewDatabase(gendb, triedb.HashDefaults))
	)
	data := make([]byte, 400)
	for i := range data {
		data[i] = 1
	}
	blocks, _ := GenerateChain(config, genesis, engine, gendb, 1, func(i int, gen *BlockGen) {
		auth, err := types.SignSetCode(pragueAuthorityKey, types.SetCodeAuthorization{ChainID: *uint256.MustFromBig(config.ChainID), Address: pragueDelegate, Nonce: 0})
		require.NoError(t, err)
		tx, err := types.SignTx(types.NewTx(&types.SetCodeTx{
			ChainID: uint256.MustFromBig(config.ChainID), Nonce: 0, GasTipCap: uint256.NewInt(2), GasFeeCap: uint256.NewInt(10 * params.InitialBaseFee),
			Gas: 200000, To: common.Address{0xbb}, Data: data, AuthList: []types.SetCodeAuthorization{auth},
		}), signer, pragueSenderKey)
		require.NoError(t, err)
		gen.AddTx(tx)
	})
	var (
		codeChanges  = map[common.Address][]byte{}
		nonceChanges = map[common.Address]uint64{}
		floor        []uint64
		starts       int
		withContext  int
	)
	tracer := &tracing.Hooks{
		OnCodeChange: func(addr common.Address, _ common.Hash, _ []byte, _ common.Hash, code []byte) {
			codeChanges[addr] = code
		},
		OnNonceChange:       func(addr common.Address, _, new uint64) { nonceChanges[addr] = new },
		OnSystemCallStart:   func() { starts++ },
		OnSystemCallStartV2: func(ctx *tracing.VMContext) { withContext++ },
		OnGasChange: func(old, new uint64, reason tracing.GasChangeReason) {
			if reason == tracing.GasChangeTxDataFloor {
				floor = append(floor, old-new)
			}
		},
	}
	db := rawdb.NewMemoryDatabase()
	gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := NewBlockChain(db, nil, gspec.Config, engine, vm.Config{Tracer: tracer}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()
	_, err = chain.InsertChain(blocks)
	require.NoError(t, err)

	require.Equal(t, types.AddressToDelegation(pragueDelegate), codeChanges[pragueAuthority], "OnCodeChange of the delegation")
	require.Equal(t, uint64(1), nonceChanges[pragueAuthority], "OnNonceChange of the authority")
	require.Equal(t, 4, withContext, "the system calls have the hook with the context, the older one is not called")
	require.Zero(t, starts)
	// 400 bytes which are not zero: 21000 + 400*40 = 37000 is the floor; the intrinsic gas 21000 + 6400 + 25000 is above it
	require.Empty(t, floor, "the floor is below what the transaction used")
}
