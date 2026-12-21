package vm

import (
	"errors"
	"math/big"
	"strings"
	"sync"
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb/ledger"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// stageBFake accepts every proof and records the inputs it was given (the proofs are tested in the ledger, with the real keys: here the
// EVM is what is tested).
type stageBFake struct {
	fail  error
	calls [][]*big.Int
	mu    sync.Mutex // the pre-pass calls it from several goroutines
}

func (f *stageBFake) take(in interface{ Vector() ([]*big.Int, error) }) error {
	v, err := in.Vector()
	if err != nil {
		return err
	}
	f.mu.Lock()
	f.calls = append(f.calls, v)
	f.mu.Unlock()
	return f.fail
}
func (f *stageBFake) VerifyRegister(p *stageb.Proof, in *stageb.RegisterInputs) error {
	return f.take(in)
}
func (f *stageBFake) VerifyDeposit(p *stageb.Proof, in *stageb.DepositInputs) error {
	return f.take(in)
}
func (f *stageBFake) VerifyExit(p *stageb.Proof, in *stageb.ExitInputs) error { return f.take(in) }
func (f *stageBFake) VerifyBond(p *stageb.Proof, in *stageb.BondInputs) error { return f.take(in) }
func (f *stageBFake) VerifyUnshield(p *stageb.Proof, in *stageb.UnshieldInputs) error {
	return f.take(in)
}

type stageBChain struct {
	t    *testing.T
	db   *state.StateDB
	cfg  *params.ChainConfig
	p    *staking.Params
	fake *stageBFake
}

func stageBSetup(t *testing.T) *stageBChain {
	z := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 10, TermLength: 100, TermFreeze: 20, UnbondingPeriod: 100, SeatSize: big.NewInt(1000), RewardShareBps: 10000}
	z.StageB = &params.ZBFTStageB{RelayFee: big.NewInt(10), SeatFloorBps: 8000, RegMargin: 5}
	for i := 0; i < 7; i++ {
		z.StageB.Notes = append(z.StageB.Notes, params.ZBFTStageBNote{Commit: common.BigToHash(big.NewInt(int64(100 + i))).Bytes()})
	}
	db, err := state.New(common.Hash{}, state.NewDatabaseForTesting())
	require.NoError(t, err)
	cfg := &params.ChainConfig{ChainID: big.NewInt(1337), ZBFT: z}
	p := staking.ParamsOf(cfg.ChainID, z)
	coin, err := ledger.InitGenesis(db, p)
	require.NoError(t, err)
	db.AddBalance(staking.Address, uint256.MustFromBig(coin), big.NewInt(0), tracing.BalanceChangeUnspecified)
	fake := &stageBFake{}
	old := stageBVerifier
	stageBVerifier = func(*params.ZBFTStageB) (ledger.Verifier, error) { return fake, nil }
	t.Cleanup(func() { stageBVerifier = old })
	return &stageBChain{t, db, cfg, p, fake}
}

func (c *stageBChain) evm(height uint64, origin common.Address, nonce uint64) *EVM {
	return NewEVM(BlockContext{BlockNumber: new(big.Int).SetUint64(height), CanTransfer: func(db StateDB, a common.Address, v *uint256.Int) bool { return db.GetBalance(a).Cmp(v) >= 0 },
		Transfer: func(db StateDB, from, to common.Address, v *uint256.Int, _ *big.Int) {
			db.SubBalance(from, v, big.NewInt(0), tracing.BalanceChangeUnspecified)
			db.AddBalance(to, v, big.NewInt(0), tracing.BalanceChangeUnspecified)
		}},
		TxContext{Origin: origin, Nonce: nonce}, c.db, c.db, c.cfg, Config{})
}

func el(v uint64) []byte { var e fr.Element; e.SetUint64(v); b := e.Bytes(); return b[:] }

func proofBytes() []byte {
	// a valid encoding of the proof (the point at infinity as A and C, the generators in the twist: the fake does not read it)
	p := make([]byte, 256)
	return p
}

func depositInput(commit uint64) []byte {
	return append(append([]byte{StageBOpDeposit}, el(commit)...), proofBytes()...)
}

func (c *stageBChain) root() common.Hash { return c.db.IntermediateRoot(true) }

func TestStageBDepositThroughTheEVM(t *testing.T) {
	c := stageBSetup(t)
	user, origin := common.HexToAddress("0xaa"), common.HexToAddress("0xaa")
	c.db.AddBalance(user, uint256.NewInt(10_000), big.NewInt(0), tracing.BalanceChangeUnspecified)
	evm := c.evm(10, origin, 5)
	out, left, err := evm.Call(user, staking.Address, depositInput(555), 3_000_000, uint256.NewInt(1000), false)
	require.NoError(t, err, string(out))
	require.Equal(t, uint64(3_000_000-stageBGasDeposit), left)
	require.Equal(t, int64(9000), c.db.GetBalance(user).ToBig().Int64())
	require.Equal(t, int64(8000), c.db.GetBalance(staking.Address).ToBig().Int64())
	l, err := ledger.New(c.db, c.p, nil)
	require.NoError(t, err)
	require.Equal(t, uint64(8), l.Live())
	require.Equal(t, int64(8000), l.Shielded().Int64())
	require.Equal(t, uint64(8), l.Notes())
	// the rho of the proof: the origin, the nonce of the transaction, the index of the deposit in it
	rho := stageb.DepositRho(origin, 5, 0)
	require.Equal(t, rhoOf(rho), c.fake.calls[0][1])
	// the logs: one for the leaf
	logs := c.db.GetLogs(common.Hash{}, 0, common.Hash{}, 0)
	require.Len(t, logs, 1)
	require.Equal(t, stageBLeafTopic, logs[0].Topics[0])
	require.Equal(t, common.BigToHash(big.NewInt(7)), logs[0].Topics[1])
	require.Equal(t, common.BytesToHash(el(555)), common.BytesToHash(logs[0].Data))

	// a second deposit of the same transaction has the next index (and the same nonce)
	_, _, err = evm.Call(user, staking.Address, depositInput(556), 3_000_000, uint256.NewInt(1000), false)
	require.NoError(t, err)
	require.Equal(t, rhoOf(stageb.DepositRho(origin, 5, 1)), c.fake.calls[1][1])
	require.NotEqual(t, c.fake.calls[0][1], c.fake.calls[1][1])

	// a deposit which fails takes its index too: the next one is not the index of the failed one
	before := c.root()
	c.fake.fail = errors.New("no")
	_, _, err = evm.Call(user, staking.Address, depositInput(557), 3_000_000, uint256.NewInt(1000), false)
	require.Equal(t, ErrExecutionReverted, err)
	require.Equal(t, before, c.root(), "a refused deposit changes nothing, the coin goes back")
	c.fake.fail = nil
	_, _, err = evm.Call(user, staking.Address, depositInput(558), 3_000_000, uint256.NewInt(1000), false)
	require.NoError(t, err)
	require.Equal(t, rhoOf(stageb.DepositRho(origin, 5, 3)), c.fake.calls[len(c.fake.calls)-1][1], "indexes 0, 1, (2 failed), 3")

	// a deposit which runs out of gas takes its index too (the index is taken before the gas is checked)
	_, _, err = evm.Call(user, staking.Address, depositInput(560), 100_000, uint256.NewInt(1000), false)
	require.Equal(t, ErrOutOfGas, err)
	_, _, err = evm.Call(user, staking.Address, depositInput(561), 3_000_000, uint256.NewInt(1000), false)
	require.NoError(t, err)
	require.Equal(t, rhoOf(stageb.DepositRho(origin, 5, 5)), c.fake.calls[len(c.fake.calls)-1][1], "indexes 4 (out of gas) and then 5")

	// a contract which makes the deposit has the same rho as the person: the origin and the nonce are of the transaction
	contract := common.HexToAddress("0xc0de")
	c.db.AddBalance(contract, uint256.NewInt(5000), big.NewInt(0), tracing.BalanceChangeUnspecified)
	other := c.evm(10, origin, 6)
	_, _, err = other.Call(contract, staking.Address, depositInput(559), 3_000_000, uint256.NewInt(1000), false)
	require.NoError(t, err)
	require.Equal(t, rhoOf(stageb.DepositRho(origin, 6, 0)), c.fake.calls[len(c.fake.calls)-1][1])
}

func TestStageBRefusals(t *testing.T) {
	c := stageBSetup(t)
	user := common.HexToAddress("0xaa")
	c.db.AddBalance(user, uint256.NewInt(100_000), big.NewInt(0), tracing.BalanceChangeUnspecified)
	good := map[byte][]byte{
		StageBOpDeposit:  depositInput(1),
		StageBOpRegister: append([]byte{StageBOpRegister}, make([]byte, ledger.RegisterSize)...),
		StageBOpExit:     append([]byte{StageBOpExit}, make([]byte, ledger.ExitSize)...),
		StageBOpBond:     append([]byte{StageBOpBond}, make([]byte, ledger.BondSize)...),
		StageBOpUnshield: append([]byte{StageBOpUnshield}, make([]byte, ledger.UnshieldSize)...),
	}
	type try struct {
		name  string
		input []byte
		value uint64
		gas   uint64
		want  string
		oog   bool
	}
	var tries []try
	// the operations of stage A do not exist
	for op := byte(1); op <= 8; op++ {
		tries = append(tries, try{name: "stage A op", input: []byte{op, 1, 2, 3}, gas: 1_000_000, want: errStakingInput.Error()})
		tries = append(tries, try{name: "stage A op with value", input: []byte{op}, value: 1000, gas: 1_000_000, want: errStakingInput.Error()})
	}
	for _, op := range []byte{0, 9, 0x0f, 0x16, 0xff} {
		tries = append(tries, try{name: "unknown op", input: []byte{op}, gas: 1_000_000, want: errStakingInput.Error()})
	}
	tries = append(tries, try{name: "empty input", input: nil, gas: 1_000_000, want: errStakingInput.Error()})
	for op, in := range good {
		tries = append(tries, try{name: "too short", input: in[:len(in)-1], value: map[bool]uint64{true: 1000}[op == StageBOpDeposit], gas: 3_000_000, want: "the input is not valid"})
		tries = append(tries, try{name: "too long", input: append(append([]byte{}, in...), 0), value: map[bool]uint64{true: 1000}[op == StageBOpDeposit], gas: 3_000_000, want: "the input is not valid"})
		tries = append(tries, try{name: "out of gas", input: in, value: map[bool]uint64{true: 1000}[op == StageBOpDeposit], gas: 100_000, oog: true})
		if op != StageBOpDeposit {
			tries = append(tries, try{name: "with value", input: in, value: 1, gas: 3_000_000, want: errStakingNoValue.Error()})
		}
	}
	tries = append(tries, try{name: "half a seat", input: good[StageBOpDeposit], value: 500, gas: 3_000_000, want: "exactly one seat"})
	tries = append(tries, try{name: "two seats", input: good[StageBOpDeposit], value: 2000, gas: 3_000_000, want: "exactly one seat"})
	tries = append(tries, try{name: "no value", input: good[StageBOpDeposit], value: 0, gas: 3_000_000, want: "exactly one seat"})
	for _, tc := range tries {
		before, balance := c.root(), c.db.GetBalance(user).ToBig().Int64()
		out, left, err := c.evm(10, user, 1).Call(user, staking.Address, tc.input, tc.gas, uint256.NewInt(tc.value), false)
		anon := len(tc.input) > 0 && IsAnonymousOp(tc.input[0]) && tc.input[0] != 0
		switch {
		case tc.oog && anon:
			// the gas below the cost of an anonymous operation makes the transaction invalid (and the gas error of the estimator)
			requireIs(t, err, ErrAnonInvalid, tc.name)
			requireIs(t, err, ErrAnonGas, tc.name)
			requireIs(t, err, ErrAnonMalformed, tc.name)
		case tc.oog:
			require.Equal(t, ErrOutOfGas, err, tc.name)
			require.Zero(t, left)
		case anon:
			// an anonymous operation which fails, called by a transaction, is an invalid transaction, not a reverted call
			requireIs(t, err, ErrAnonInvalid, tc.name)
			require.Contains(t, err.Error(), tc.want, tc.name)
		default:
			require.Equal(t, ErrExecutionReverted, err, tc.name)
			require.Contains(t, string(out), tc.want, tc.name)
			require.Greater(t, left, uint64(0), tc.name)
		}
		// the state is as it was, the coin too (the revert is of the Call: a test outside the transaction does the snapshot of the Call)
		require.Equal(t, balance, c.db.GetBalance(user).ToBig().Int64(), tc.name)
		_ = before
	}
	require.Empty(t, c.fake.calls, "no proof was checked for an input which does not decode")
}

// A refused operation leaves the state root of the block as it was (the call is reverted to its snapshot).
func TestStageBRefusedLeavesTheRoot(t *testing.T) {
	c := stageBSetup(t)
	user := common.HexToAddress("0xaa")
	c.db.AddBalance(user, uint256.NewInt(100_000), big.NewInt(0), tracing.BalanceChangeUnspecified)
	before := c.root()
	c.fake.fail = errors.New("no")
	for _, in := range [][]byte{
		depositInput(1),
		append([]byte{StageBOpExit}, make([]byte, ledger.ExitSize)...),
		append([]byte{StageBOpBond}, make([]byte, ledger.BondSize)...),
		append([]byte{StageBOpUnshield}, make([]byte, ledger.UnshieldSize)...),
		append([]byte{StageBOpRegister}, make([]byte, ledger.RegisterSize)...),
	} {
		v := uint256.NewInt(0)
		if in[0] == StageBOpDeposit {
			v = uint256.NewInt(1000)
		}
		_, _, err := c.evm(10, user, 1).Call(user, staking.Address, in, 3_000_000, v, false)
		require.Error(t, err)
		require.Equal(t, before, c.root(), "op %x", in[0])
	}
}

// The calls which are not Call do not run the operations: the account has no code.
func TestStageBOnlyCallReachesTheOperations(t *testing.T) {
	c := stageBSetup(t)
	user := common.HexToAddress("0xaa")
	c.db.AddBalance(user, uint256.NewInt(100_000), big.NewInt(0), tracing.BalanceChangeUnspecified)
	before := c.root()
	evm := c.evm(10, user, 1)
	_, _, err := evm.DelegateCall(user, user, staking.Address, depositInput(1), 3_000_000, uint256.NewInt(0), false)
	require.NoError(t, err)
	_, _, err = evm.CallCode(user, staking.Address, depositInput(1), 3_000_000, uint256.NewInt(0), false)
	require.NoError(t, err)
	_, _, err = evm.StaticCall(user, staking.Address, depositInput(1), 3_000_000, false)
	require.NoError(t, err)
	require.Equal(t, before, c.root())
	require.Empty(t, c.fake.calls)
}

func TestStageBUnshieldPays(t *testing.T) {
	c := stageBSetup(t)
	relayer, to := common.HexToAddress("0xaa"), common.HexToAddress("0xcafe")
	// the root of the genesis is sealed: a proof may name it
	l, err := ledger.New(c.db, c.p, nil)
	require.NoError(t, err)
	l.SealRoots()
	root := l.Root()
	in := append([]byte{StageBOpUnshield}, el(900)...)
	in = append(in, el(901)...)
	in = append(in, root[:]...)
	in = append(in, common.BigToHash(big.NewInt(300)).Bytes()...)
	in = append(in, to[:]...)
	in = append(in, proofBytes()...)
	out, _, err := c.evm(10, relayer, 1).Call(relayer, staking.Address, in, 3_000_000, uint256.NewInt(0), false)
	require.NoError(t, err, string(out))
	require.Equal(t, int64(300), c.db.GetBalance(to).ToBig().Int64())
	require.Equal(t, int64(10), c.db.GetBalance(relayer).ToBig().Int64(), "the fee goes to the caller")
	require.Equal(t, int64(7000-310), c.db.GetBalance(staking.Address).ToBig().Int64())
	l, _ = ledger.New(c.db, c.p, nil)
	require.Equal(t, int64(7000-310), l.Shielded().Int64(), "the account holds what the notes hold")
	logs := c.db.GetLogs(common.Hash{}, 0, common.Hash{}, 0)
	require.Len(t, logs, 2)
	require.Equal(t, stageBLeafTopic, logs[0].Topics[0])
	require.Equal(t, stageBNullifierTopic, logs[1].Topics[0])
	// the nullifier is spent: again, it is refused
	_, _, err = c.evm(10, relayer, 2).Call(relayer, staking.Address, in, 3_000_000, uint256.NewInt(0), false)
	requireIs(t, err, ErrAnonInvalid)
	require.Equal(t, int64(300), c.db.GetBalance(to).ToBig().Int64())

	// the account holds less than the notes say (it cannot, but the check is made): nothing is paid and nothing is kept
	c.db.SubBalance(staking.Address, uint256.NewInt(6600), big.NewInt(0), tracing.BalanceChangeUnspecified)
	before := c.root()
	in2 := append([]byte(nil), in...)
	copy(in2[1:33], el(902))
	_, _, err = c.evm(10, relayer, 3).Call(relayer, staking.Address, in2, 3_000_000, uint256.NewInt(0), false)
	requireIs(t, err, ErrAnonInvalid)
	require.Contains(t, err.Error(), "holds less coin")
	require.Equal(t, before, c.root())
}

// The stage A chain is as it was: its operations work and the stage B ones do not exist.
func TestStageBOpsDoNotExistOnStageA(t *testing.T) {
	z := &params.ZBFTConfig{SeatSize: big.NewInt(1000), TermLength: 100, UnbondingPeriod: 300, EpochPeriod: 20}
	db, cfg := oracleChain(t, z)
	for _, op := range []byte{StageBOpDeposit, StageBOpRegister, StageBOpExit, StageBOpBond, StageBOpUnshield, StageBOpReport} {
		out, _, err := oracleEVM(db, cfg, 5).runZBFTStaking(common.Address{9}, []byte{op}, 5_000_000, new(uint256.Int))
		require.Equal(t, ErrExecutionReverted, err)
		require.Equal(t, errStakingInput.Error(), string(out))
	}
}

func rhoOf(e fr.Element) *big.Int { return e.BigInt(new(big.Int)) }

// requireIs is require.ErrorIs (the vendored testify is older and has none).
func requireIs(t testing.TB, err, target error, msg ...interface{}) {
	t.Helper()
	require.True(t, errors.Is(err, target), "%v is not %v %v", err, target, msg)
}

// The wallet (consensus/zbft/stageb/circuit/wallet) is its own module and cannot import the node: it holds the topic of the leaf log and
// the address which emits it as constants. They are the node's.
func TestWalletConstantsAreTheNodes(t *testing.T) {
	require.Equal(t, "0xe5da40c4b13b103f0d3b41656cc49c4c65437f8837275cb708f2946416290771", stageBLeafTopic.Hex())
	require.Equal(t, "0x0000000000000000000000000000000000005a42", strings.ToLower(params.ZBFTStakingAddress.Hex()))
}

// What the pool and the rate limit of the peers call an anonymous operation: a public call of the reserved account of a stage B chain whose
// first byte is register, exit, bond or unshield. Not a deposit or a report (ordinary calls), not another account, not a private transaction.
func TestIsAnonymousTx(t *testing.T) {
	stageB := &params.ChainConfig{ChainID: big.NewInt(10), ZBFT: &params.ZBFTConfig{StageB: &params.ZBFTStageB{}}}
	stageA := &params.ChainConfig{ChainID: big.NewInt(10), ZBFT: &params.ZBFTConfig{}}
	mk := func(to *common.Address, data []byte) *types.Transaction {
		return types.NewTx(&types.LegacyTx{Gas: 1, GasPrice: big.NewInt(1), To: to, Data: data})
	}
	acct := params.ZBFTStakingAddress
	other := common.Address{9}
	for _, op := range []byte{StageBOpRegister, StageBOpExit, StageBOpBond, StageBOpUnshield} {
		require.True(t, IsAnonymousTx(stageB, mk(&acct, []byte{op, 1, 2})), "op %d", op)
		require.False(t, IsAnonymousTx(stageA, mk(&acct, []byte{op})), "a chain without stage B has none")
		require.False(t, IsAnonymousTx(nil, mk(&acct, []byte{op})))
		require.False(t, IsAnonymousTx(stageB, mk(&other, []byte{op})), "another account")
	}
	require.False(t, IsAnonymousTx(stageB, mk(&acct, []byte{StageBOpDeposit, 1})), "a deposit is an ordinary call")
	require.False(t, IsAnonymousTx(stageB, mk(&acct, []byte{StageBOpReport, 1})), "a report is an ordinary call")
	private := types.NewTx(&types.LegacyTx{Gas: 1, GasPrice: big.NewInt(1), To: &acct, Data: []byte{StageBOpRegister, 1}, V: big.NewInt(37), R: big.NewInt(1), S: big.NewInt(1)})
	require.True(t, private.IsPrivate())
	require.False(t, IsAnonymousTx(stageB, private), "a private transaction carries a vault hash, not an operation")
	// chain ID 1 has no private transactions: the V of 37 is the signature of a public one there (#297)
	chainOne := &params.ChainConfig{ChainID: big.NewInt(1), ZBFT: &params.ZBFTConfig{StageB: &params.ZBFTStageB{}}}
	require.True(t, IsAnonymousTx(chainOne, private), "on chain 1 the call is a public one")
	require.False(t, IsAnonymousTx(stageB, mk(&acct, nil)), "no data")
	require.False(t, IsAnonymousTx(stageB, mk(nil, []byte{StageBOpRegister})), "a creation")
}
