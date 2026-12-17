package core

import (
	"errors"
	"math/big"
	"sync/atomic"
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb/ledger"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// A verifier of the tests of this package: it says yes unless it is told no, and counts.
type validFake struct {
	no    atomic.Bool
	calls atomic.Int64
}

func (f *validFake) take() error {
	f.calls.Add(1)
	if f.no.Load() {
		return errors.New("the proof does not verify")
	}
	return nil
}
func (f *validFake) VerifyRegister(*stageb.Proof, *stageb.RegisterInputs) error { return f.take() }
func (f *validFake) VerifyDeposit(*stageb.Proof, *stageb.DepositInputs) error   { return f.take() }
func (f *validFake) VerifyExit(*stageb.Proof, *stageb.ExitInputs) error         { return f.take() }
func (f *validFake) VerifyBond(*stageb.Proof, *stageb.BondInputs) error         { return f.take() }
func (f *validFake) VerifyUnshield(*stageb.Proof, *stageb.UnshieldInputs) error { return f.take() }

func validElement(v uint64) []byte { var e fr.Element; e.SetUint64(v); b := e.Bytes(); return b[:] }

// A transaction which holds an anonymous operation that does not hold is not applied: TransitionDb returns the error, the block which
// holds it is invalid, and the state of the block before is as it was. One which holds it and does hold is applied, and its proof is
// checked before the block runs, in parallel.
func TestZBFTStageBInvalidAnonymousTransaction(t *testing.T) {
	cfg := stageBGenesisConfig(t)
	cfg.HomesteadBlock, cfg.EIP150Block, cfg.EIP155Block, cfg.EIP158Block = big.NewInt(0), big.NewInt(0), big.NewInt(0), big.NewInt(0)
	cfg.ByzantiumBlock, cfg.ConstantinopleBlock, cfg.PetersburgBlock = big.NewInt(0), big.NewInt(0), big.NewInt(0)
	cfg.NoSmiloPay = true
	fake := &validFake{}
	t.Cleanup(vm.SetStageBVerifier(func(*params.ZBFTStageB) (ledger.Verifier, error) { return fake, nil }))

	user, err := crypto.GenerateKey()
	require.NoError(t, err)
	from := crypto.PubkeyToAddress(user.PublicKey)
	g := &Genesis{Config: cfg, GasLimit: 30_000_000, Alloc: types.GenesisAlloc{from: {Balance: big.NewInt(1e18)}}}
	db := rawdb.NewMemoryDatabase()
	genesis := g.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	p := staking.ParamsOf(cfg.ChainID, cfg.ZBFT)

	st, err := state.New(genesis.Root(), state.NewDatabase(triedb.NewDatabase(db, triedb.HashDefaults), nil))
	require.NoError(t, err)
	l, err := ledger.New(st, p, nil)
	require.NoError(t, err)
	root := l.Root()
	unshield := func(nf uint64) []byte {
		to := common.HexToAddress("0xcafe")
		in := append([]byte{vm.StageBOpUnshield}, validElement(nf)...)
		in = append(in, validElement(nf+5000)...)
		in = append(in, root[:]...)
		in = append(in, common.BigToHash(big.NewInt(1)).Bytes()...)
		in = append(in, to[:]...)
		return append(in, make([]byte, 256)...)
	}
	signer := types.LatestSignerForChainID(cfg.ChainID)
	sign := func(nonce uint64, data []byte, gas uint64) *types.Transaction {
		tx, err := types.SignNewTx(user, signer, &types.LegacyTx{Nonce: nonce, GasPrice: big.NewInt(0), Gas: gas, To: &staking.Address, Data: data})
		require.NoError(t, err)
		return tx
	}

	// a block which holds three valid operations
	engine := ethash.NewFaker()
	blocks, receipts := GenerateChain(cfg, genesis, engine, db, 1, func(i int, b *BlockGen) {
		b.SetMixDigest(common.Hash{})
		for n := uint64(0); n < 3; n++ {
			b.AddTx(sign(n, unshield(10+n), 3_000_000))
		}
	})
	require.Len(t, receipts[0], 3)
	for _, r := range receipts[0] {
		require.Equal(t, types.ReceiptStatusSuccessful, r.Status)
	}
	newChain := func() *BlockChain {
		chainDB := rawdb.NewMemoryDatabase()
		g.MustCommit(chainDB, triedb.NewDatabase(chainDB, triedb.HashDefaults))
		chain, err := NewBlockChain(chainDB, nil, cfg, engine, vm.Config{}, nil, nil, nil, nil)
		require.NoError(t, err)
		t.Cleanup(chain.Stop)
		return chain
	}

	// they hold: the block goes in, and the proofs were checked before the transactions ran (the fake has no cache: twice each)
	fake.calls.Store(0)
	chain := newChain()
	_, err = chain.InsertChain(blocks)
	require.NoError(t, err)
	require.Equal(t, int64(6), fake.calls.Load(), "three proofs before the block and three in it")

	// they do not: the block is invalid
	fake.no.Store(true)
	chain = newChain()
	_, err = chain.InsertChain(blocks)
	require.Error(t, err)
	require.Contains(t, err.Error(), vm.ErrAnonInvalid.Error())
	require.Equal(t, genesis.Hash(), chain.CurrentBlock().Hash(), "the chain did not move")
	fake.no.Store(false)

	// ApplyMessage: the error, and nothing taken (not the nonce, not the gas)
	chain = newChain()
	statedb, _, err := chain.StateAt(genesis.Root())
	require.NoError(t, err)
	before := statedb.IntermediateRoot(true)
	run := func(data []byte, gas uint64) error {
		msg := &Message{From: from, To: &staking.Address, Nonce: statedb.GetNonce(from), Value: new(big.Int), GasLimit: gas, GasPrice: new(big.Int), GasFeeCap: new(big.Int), GasTipCap: new(big.Int), Data: data}
		evm := vm.NewEVM(NewEVMBlockContext(blocks[0].Header(), chain, nil), NewEVMTxContext(msg), statedb, statedb, cfg, vm.Config{})
		_, err := ApplyMessage(evm, msg, new(GasPool).AddGas(30_000_000))
		return err
	}
	fake.no.Store(true)
	snap := statedb.Snapshot() // what the miner does: it takes the snapshot before a transaction and goes back to it when it fails
	held := statedb.GetBalance(staking.Address).ToBig()
	err = run(unshield(30), 3_000_000)
	require.True(t, errors.Is(err, vm.ErrAnonInvalid), "%v", err)
	require.Equal(t, held, statedb.GetBalance(staking.Address).ToBig(), "the operation did not run")
	require.Zero(t, staking.LaneUsed(statedb, staking.LaneOther, blocks[0].NumberU64()), "and took no place")
	statedb.RevertToSnapshot(snap)
	require.Equal(t, before, statedb.IntermediateRoot(true), "the state is as it was")
	fake.no.Store(false)
	// not enough gas for the operation: the error says intrinsic gas, so that estimateGas goes up
	err = run(unshield(31), 1_000_000)
	require.True(t, errors.Is(err, ErrIntrinsicGas), "%v", err)
	require.True(t, errors.Is(err, vm.ErrAnonInvalid), "%v", err)
	// the same call with enough gas goes through
	require.NoError(t, run(unshield(32), 3_000_000))
}

// A stage B genesis whose gas limit cannot hold the dearest anonymous operation is refused: no registration could ever be included.
func TestZBFTStageBGenesisGasLimit(t *testing.T) {
	cfg := stageBGenesisConfig(t)
	need := vm.StageBMinBlockGas()
	require.Greater(t, need, uint64(1_600_000), "the dearest operation and its intrinsic gas")
	try := func(limit uint64) error {
		db, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
		require.NoError(t, err)
		return (&Genesis{Config: cfg, GasLimit: limit}).initZBFTStaking(db)
	}
	require.NoError(t, try(need))
	require.NoError(t, try(30_000_000))
	err := try(need - 1)
	require.Error(t, err)
	require.Contains(t, err.Error(), "cannot hold one anonymous operation")
	// the default limit of a genesis without one is enough
	require.NoError(t, try(0))
}

// A simulation (eth_call, estimateGas: the nonce is not checked) is marked in the context of the transaction, so the lane of its block is neither
// checked nor taken; a transaction of a block is not.
func TestEVMTxContextIsSimulated(t *testing.T) {
	msg := &Message{From: common.Address{1}, GasPrice: new(big.Int)}
	require.False(t, NewEVMTxContext(msg).Simulated)
	msg.SkipNonceChecks = true
	require.True(t, NewEVMTxContext(msg).Simulated)
}

// The gas the API names for an operation is a limit the transaction can use: its intrinsic gas for the worst calldata of the operation (all bytes
// not zero) before Istanbul and after it, and the floor of EIP-7623, are all inside it with the cost of the operation left over, and a limit of the cost alone is short.
func TestZBFTStageBGasLimitCoversTheIntrinsicGas(t *testing.T) {
	for _, tc := range []struct {
		op   byte
		size int
	}{
		{vm.StageBOpDeposit, ledger.DepositSize}, {vm.StageBOpRegister, ledger.RegisterSize}, {vm.StageBOpExit, ledger.ExitSize},
		{vm.StageBOpBond, ledger.BondSize}, {vm.StageBOpUnshield, ledger.UnshieldSize},
	} {
		data := make([]byte, 1+tc.size)
		for i := range data {
			data[i] = 0xff
		}
		intrinsic, err := IntrinsicGas(data, nil, nil, false, true, true, true)
		require.NoError(t, err)
		old, err := IntrinsicGas(data, nil, nil, false, true, false, false) // before Istanbul: 68 gas for a non zero byte (the e2e genesis has no Istanbul block)
		require.NoError(t, err)
		require.Greater(t, old, intrinsic)
		floor, err := FloorDataGas(data)
		require.NoError(t, err)
		limit := vm.StageBGasLimitOf(tc.op)
		cost := vm.StageBGasOf(tc.op)
		require.GreaterOrEqual(t, limit, old+cost, "op %#x: the intrinsic gas of the worst calldata before Istanbul", tc.op)
		require.GreaterOrEqual(t, limit, intrinsic+cost, "op %#x: the intrinsic gas of the worst calldata", tc.op)
		require.GreaterOrEqual(t, limit, floor+cost, "op %#x: the floor of the data", tc.op)
	}
	require.Zero(t, vm.StageBGasLimitOf(0x99))
	// the least block gas limit of a genesis is the limit of the dearest operation: a wallet which gives the gas the node names can be included
	require.Equal(t, vm.StageBGasLimitOf(vm.StageBOpRegister), vm.StageBMinBlockGas())
}
