package ethapi

import (
	"context"
	"encoding/json"
	"errors"
	"math/big"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
)

// The tests of eth_simulateV1 run on a backend with one fixed state, made by newSimState.
var (
	simSender   = common.HexToAddress("0xaa00000000000000000000000000000000000001")
	simPoor     = common.HexToAddress("0xaa00000000000000000000000000000000000002")
	simBalance  = common.HexToAddress("0xcc00000000000000000000000000000000000001") // returns its own balance
	simReverter = common.HexToAddress("0xcc00000000000000000000000000000000000002") // reverts
	simCoinbase = common.HexToAddress("0xcc00000000000000000000000000000000000003") // returns COINBASE
	simLogger   = common.HexToAddress("0xcc00000000000000000000000000000000000004") // emits a log
	simBaseFee  = common.HexToAddress("0xcc00000000000000000000000000000000000005") // returns BASEFEE
	simFeeTo    = common.HexToAddress("0xee00000000000000000000000000000000000001")
)

func newSimState() *state.StateDB {
	st, _ := state.New(types.EmptyRootHash, state.NewDatabaseForTesting())
	zero := big.NewInt(0)
	st.SetBalance(simSender, uint256.NewInt(1e18), zero, tracing.BalanceChangeUnspecified)
	st.SetSmiloPay(simSender, big.NewInt(1e18))
	st.SetBalance(simBalance, uint256.NewInt(1000), zero, tracing.BalanceChangeUnspecified)
	st.SetCode(simBalance, common.FromHex("4760005260206000f3"))  // SELFBALANCE, return it
	st.SetCode(simReverter, common.FromHex("60006000fd"))         // REVERT
	st.SetCode(simCoinbase, common.FromHex("4160005260206000f3")) // COINBASE, return it
	st.SetCode(simLogger, common.FromHex("60006000a0"))           // LOG0
	st.SetCode(simBaseFee, common.FromHex("4860005260206000f3"))  // BASEFEE, return it
	return st
}

// simBackendMock is a backend with a base block (number 10, time 50) and a fresh state for every request.
type simBackendMock struct {
	Backend // the methods which the tests do not use (a call of one panics)
	config  *params.ChainConfig
	base    *types.Header
	engine  consensus.Engine
}

func newSimBackendMock(london bool) *simBackendMock {
	config := &params.ChainConfig{
		ChainID:             big.NewInt(42),
		HomesteadBlock:      big.NewInt(0),
		EIP150Block:         big.NewInt(0),
		EIP155Block:         big.NewInt(0),
		EIP158Block:         big.NewInt(0),
		ByzantiumBlock:      big.NewInt(0),
		ConstantinopleBlock: big.NewInt(0),
		PetersburgBlock:     big.NewInt(0),
		IstanbulBlock:       big.NewInt(0),
		BerlinBlock:         big.NewInt(0),
		IsGas:               true,
	}
	base := &types.Header{
		Number:     big.NewInt(10),
		Time:       50,
		Difficulty: big.NewInt(1),
		GasLimit:   30_000_000,
		Extra:      make([]byte, 32),
		Coinbase:   common.HexToAddress("0xdd00000000000000000000000000000000000001"),
	}
	if london {
		config.LondonBlock = big.NewInt(0)
		base.BaseFee = big.NewInt(params.InitialBaseFee)
	}
	return &simBackendMock{config: config, base: base, engine: ethash.NewFaker()}
}

func (b *simBackendMock) ChainConfig() *params.ChainConfig       { return b.config }
func (b *simBackendMock) RPCGasCap() uint64                      { return 50_000_000 }
func (b *simBackendMock) RPCEVMTimeout() time.Duration           { return 10 * time.Second }
func (b *simBackendMock) RPCTxSyncDefaultTimeout() time.Duration { return 20 * time.Second }
func (b *simBackendMock) RPCTxSyncMaxTimeout() time.Duration     { return time.Minute }
func (b *simBackendMock) Engine() consensus.Engine               { return b.engine }
func (b *simBackendMock) GetTd(context.Context, common.Hash) *big.Int {
	return big.NewInt(1)
}
func (b *simBackendMock) CurrentHeader() *types.Header { return b.base }
func (b *simBackendMock) HeaderByNumber(_ context.Context, number rpc.BlockNumber) (*types.Header, error) {
	if uint64(number) == b.base.Number.Uint64() {
		return b.base, nil
	}
	return nil, errors.New("header not found")
}
func (b *simBackendMock) StateAndHeaderByNumberOrHash(context.Context, rpc.BlockNumberOrHash) (vm.SmiloAPIState, *types.Header, error) {
	return newSimState(), b.base, nil
}
func (b *simBackendMock) GetEVM(_ context.Context, msg *core.Message, apiState vm.SmiloAPIState, header *types.Header, vmCfg vm.Config, blockCtx *vm.BlockContext) *vm.EVM {
	st := apiState.(*state.StateDB)
	blockContext := core.NewEVMBlockContext(header, NewChainContext(context.Background(), b), nil)
	if blockCtx != nil {
		blockContext = *blockCtx
	}
	return vm.NewEVM(blockContext, core.NewEVMTxContext(msg), st, st, b.config, vmCfg)
}

func simCall(from, to common.Address, value int64) TransactionArgs {
	v := (*hexutil.Big)(big.NewInt(value))
	return TransactionArgs{From: &from, To: &to, Value: v}
}

// simCallGas is simCall with a fixed gas limit, so that two calls which differ in the sender only are equal
// transactions.
func simCallGas(from, to common.Address, value int64) TransactionArgs {
	args := simCall(from, to, value)
	gas := hexutil.Uint64(100_000)
	args.Gas = &gas
	return args
}

func simulate(t *testing.T, b *simBackendMock, opts simOpts) ([]map[string]interface{}, error) {
	t.Helper()
	res, err := NewBlockChainAPI(b).SimulateV1(context.Background(), opts, nil)
	if err != nil {
		return nil, err
	}
	// the tests read the blocks as the marshaling makes them (see simBlockResult.MarshalJSON)
	blocks := make([]map[string]interface{}, len(res))
	for i, r := range res {
		blocks[i] = RPCMarshalBlock(r.Block, true, r.fullTx, r.chainConfig)
		blocks[i]["calls"] = r.Calls
	}
	return blocks, nil
}

func callResults(t *testing.T, block map[string]interface{}) []simCallResult {
	t.Helper()
	calls, ok := block["calls"].([]simCallResult)
	if !ok {
		t.Fatalf("calls of the block have type %T", block["calls"])
	}
	return calls
}

func word(n int64) hexutil.Bytes { return common.BigToHash(big.NewInt(n)).Bytes() }

// Two blocks with one call each: the second block sees the state which the first made, the blocks follow the base
// block, and the result has the fields of a block.
func TestSimulateV1TwoBlocks(t *testing.T) {
	res, err := simulate(t, newSimBackendMock(false), simOpts{BlockStateCalls: []simBlock{
		{Calls: []TransactionArgs{simCall(simSender, simBalance, 100)}},
		{Calls: []TransactionArgs{simCall(simSender, simBalance, 50)}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 {
		t.Fatalf("have %d blocks, want 2", len(res))
	}
	for i, want := range []struct {
		number, time uint64
		balance      int64
	}{{11, 62, 1100}, {12, 74, 1150}} {
		if have := res[i]["number"].(*hexutil.Big).ToInt().Uint64(); have != want.number {
			t.Errorf("block %d: number %d, want %d", i, have, want.number)
		}
		if have := uint64(res[i]["timestamp"].(hexutil.Uint64)); have != want.time {
			t.Errorf("block %d: time %d, want %d", i, have, want.time)
		}
		calls := callResults(t, res[i])
		if len(calls) != 1 || calls[0].Status != 1 || calls[0].Error != nil {
			t.Fatalf("block %d: calls %+v", i, calls)
		}
		if have := new(big.Int).SetBytes(calls[0].ReturnValue); have.Int64() != want.balance {
			t.Errorf("block %d: returned balance %v, want %d", i, have, want.balance)
		}
	}
	// the second block has the first one as its parent
	if res[1]["parentHash"] != res[0]["hash"] {
		t.Errorf("parent hash of block 2 %v, hash of block 1 %v", res[1]["parentHash"], res[0]["hash"])
	}
	// the whole result is encodable
	if _, err := json.Marshal(res); err != nil {
		t.Fatal(err)
	}
}

// With full transactions the result has the sender of each call as "from": a transaction object keeps only the
// signature (go-ethereum 1.15.11, #31480).
func TestSimulateV1TxSender(t *testing.T) {
	res, err := NewBlockChainAPI(newSimBackendMock(false)).SimulateV1(context.Background(), simOpts{
		ReturnFullTransactions: true,
		BlockStateCalls: []simBlock{
			{Calls: []TransactionArgs{simCall(simSender, simBalance, 1), simCall(simPoor, simBalance, 0), simCall(simSender, simBalance, 2)}},
			{Calls: []TransactionArgs{simCall(simPoor, simBalance, 0)}},
			// Two calls which differ only in the sender have the same transaction hash.
			{Calls: []TransactionArgs{simCallGas(simSender, simBalance, 0), simCallGas(simPoor, simBalance, 0)}},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	var summary []struct {
		Transactions []struct {
			From common.Address `json:"from"`
			Hash common.Hash    `json:"hash"`
		} `json:"transactions"`
	}
	if err := json.Unmarshal(enc, &summary); err != nil {
		t.Fatal(err)
	}
	if len(summary) == 3 && len(summary[2].Transactions) == 2 && summary[2].Transactions[0].Hash != summary[2].Transactions[1].Hash {
		t.Fatal("the last two calls were meant to have equal transaction hashes")
	}
	want := [][]common.Address{{simSender, simPoor, simSender}, {simPoor}, {simSender, simPoor}}
	if len(summary) != len(want) {
		t.Fatalf("have %d blocks, want %d", len(summary), len(want))
	}
	for i := range want {
		if len(summary[i].Transactions) != len(want[i]) {
			t.Fatalf("block %d: have %d transactions, want %d", i, len(summary[i].Transactions), len(want[i]))
		}
		for j, from := range want[i] {
			if summary[i].Transactions[j].From != from {
				t.Errorf("block %d transaction %d: from %v, want %v", i, j, summary[i].Transactions[j].From, from)
			}
		}
	}
}

// A call in a block gets the same gas as the same call of eth_call: both run the state transition of the node.
func TestSimulateV1GasMatchesCall(t *testing.T) {
	b := newSimBackendMock(false)
	args := simCall(simSender, simBalance, 7)
	res, err := simulate(t, b, simOpts{BlockStateCalls: []simBlock{{Calls: []TransactionArgs{args}}}})
	if err != nil {
		t.Fatal(err)
	}
	rpcNum := rpc.BlockNumberOrHashWithNumber(rpc.LatestBlockNumber)
	want, err := DoCall(context.Background(), b, args, rpcNum, nil, nil, vm.Config{}, time.Second, b.RPCGasCap())
	if err != nil {
		t.Fatal(err)
	}
	if have := uint64(callResults(t, res[0])[0].GasUsed); have != want.UsedGas || have == 0 {
		t.Errorf("simulated gas %d, eth_call gas %d", have, want.UsedGas)
	}
	if have := uint64(res[0]["gasUsed"].(hexutil.Uint64)); have != want.UsedGas {
		t.Errorf("gas used of the block %d, eth_call gas %d", have, want.UsedGas)
	}
}

// State overrides are applied before the block, and they stay for the next blocks.
func TestSimulateV1StateOverride(t *testing.T) {
	balance := (*hexutil.Big)(big.NewInt(5000))
	res, err := simulate(t, newSimBackendMock(false), simOpts{BlockStateCalls: []simBlock{
		{
			StateOverrides: &StateOverride{simBalance: OverrideAccount{Balance: balance}},
			Calls:          []TransactionArgs{simCall(simSender, simBalance, 1)},
		},
		{Calls: []TransactionArgs{simCall(simSender, simBalance, 1)}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []int64{5001, 5002} {
		if have := new(big.Int).SetBytes(callResults(t, res[i])[0].ReturnValue); have.Int64() != want {
			t.Errorf("block %d: returned balance %v, want %d", i, have, want)
		}
	}
}

// A precompile can be moved to another address by a state override (movePrecompileToAddress): the old address is
// then empty, the new one runs the precompile.
func TestSimulateV1MovePrecompile(t *testing.T) {
	var (
		identity = common.BytesToAddress([]byte{4})
		moved    = common.HexToAddress("0xdd00000000000000000000000000000000000100")
		data     = hexutil.Bytes{1, 2, 3}
	)
	call := func(to common.Address) TransactionArgs {
		args := simCall(simSender, to, 0)
		args.Data = &data
		return args
	}
	res, err := simulate(t, newSimBackendMock(false), simOpts{BlockStateCalls: []simBlock{{
		StateOverrides: &StateOverride{identity: OverrideAccount{MovePrecompileTo: &moved}},
		Calls:          []TransactionArgs{call(identity), call(moved)},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	calls := callResults(t, res[0])
	if len(calls[0].ReturnValue) != 0 {
		t.Errorf("the old address returned %x, want nothing", []byte(calls[0].ReturnValue))
	}
	if string(calls[1].ReturnValue) != string(data) {
		t.Errorf("the new address returned %x, want %x", []byte(calls[1].ReturnValue), []byte(data))
	}
	// a state override can not move what is not a precompile
	_, err = simulate(t, newSimBackendMock(false), simOpts{BlockStateCalls: []simBlock{{
		StateOverrides: &StateOverride{simSender: OverrideAccount{MovePrecompileTo: &moved}},
	}}})
	if err == nil || !strings.Contains(err.Error(), "is not a precompile") {
		t.Errorf("moving an account which is no precompile: error %v", err)
	}
}

// The gas estimation takes the state overrides, a precompile moved by one included: the call of the new address
// runs the precompile, and costs its gas (go-ethereum 1.16.3: a move was an error of the estimation before).
func TestEstimateGasMovePrecompile(t *testing.T) {
	var (
		identity = common.BytesToAddress([]byte{4})
		moved    = common.HexToAddress("0xdd00000000000000000000000000000000000100")
		data     = hexutil.Bytes{1, 2, 3}
		args     = simCall(simSender, moved, 0)
	)
	gas := hexutil.Uint64(1_000_000)
	args.Data, args.Gas = &data, &gas
	api := NewBlockChainAPI(newSimBackendMock(false))
	latest := rpc.BlockNumberOrHashWithNumber(rpc.LatestBlockNumber)

	plain, err := DoEstimateGas(context.Background(), api.b, args, latest, nil, 0)
	if err != nil {
		t.Fatalf("estimation without a move: %v", err)
	}
	withMove, err := DoEstimateGas(context.Background(), api.b, args, latest, &StateOverride{identity: OverrideAccount{MovePrecompileTo: &moved}}, 0)
	if err != nil {
		t.Fatalf("estimation with a move: %v", err)
	}
	// the identity precompile costs 15 gas and 3 gas for each word of the input
	if want := uint64(plain) + 15 + 3; uint64(withMove) != want {
		t.Errorf("estimation with the moved precompile: have %d, want %d (%d without the move)", withMove, want, plain)
	}
	// what is no precompile can not be moved
	if _, err := DoEstimateGas(context.Background(), api.b, args, latest, &StateOverride{simSender: OverrideAccount{MovePrecompileTo: &moved}}, 0); err == nil || !strings.Contains(err.Error(), "is not a precompile") {
		t.Errorf("moving an account which is no precompile: error %v", err)
	}
}

// A call which reverts has a status of 0 and the error of the revert, the other calls of the block run.
func TestSimulateV1Revert(t *testing.T) {
	res, err := simulate(t, newSimBackendMock(false), simOpts{BlockStateCalls: []simBlock{{
		Calls: []TransactionArgs{simCall(simSender, simReverter, 0), simCall(simSender, simBalance, 0)},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	calls := callResults(t, res[0])
	if calls[0].Status != 0 || calls[0].Error == nil || calls[0].Error.Code != 3 {
		t.Errorf("revert call: %+v", calls[0])
	}
	if calls[1].Status != 1 || calls[1].Error != nil {
		t.Errorf("call after the revert: %+v", calls[1])
	}
}

// Errors of the request are errors of the method, with the codes of the specification.
func TestSimulateV1Errors(t *testing.T) {
	nonce := hexutil.Uint64(5)
	badNonce := simCall(simSender, simBalance, 0)
	badNonce.Nonce = &nonce
	eleven := (*hexutil.Big)(big.NewInt(11))
	four := (*hexutil.Big)(big.NewInt(4))

	for name, test := range map[string]struct {
		opts simOpts
		code int
	}{
		"no blocks":            {simOpts{}, errCodeInvalidParams},
		"nonce too high":       {simOpts{Validation: true, BlockStateCalls: []simBlock{{Calls: []TransactionArgs{badNonce}}}}, errCodeNonceTooHigh},
		"block number too low": {simOpts{BlockStateCalls: []simBlock{{BlockOverrides: &BlockOverrides{Number: four}}}}, errCodeBlockNumberInvalid},
		"blocks out of order": {simOpts{BlockStateCalls: []simBlock{
			{BlockOverrides: &BlockOverrides{Number: eleven}}, {BlockOverrides: &BlockOverrides{Number: eleven}}}}, errCodeBlockNumberInvalid},
		"too many blocks": {simOpts{BlockStateCalls: []simBlock{{BlockOverrides: &BlockOverrides{Number: (*hexutil.Big)(big.NewInt(10 + maxSimulateBlocks + 1))}}}}, errCodeClientLimitExceeded},
	} {
		_, err := simulate(t, newSimBackendMock(false), test.opts)
		var coded interface{ ErrorCode() int }
		if !errors.As(err, &coded) {
			t.Errorf("%s: error %v has no code", name, err)
			continue
		}
		if coded.ErrorCode() != test.code {
			t.Errorf("%s: error code %d (%v), want %d", name, coded.ErrorCode(), err, test.code)
		}
	}
	// without validation the nonce of the call is not checked against the state
	if _, err := simulate(t, newSimBackendMock(false), simOpts{BlockStateCalls: []simBlock{{Calls: []TransactionArgs{badNonce}}}}); err != nil {
		t.Errorf("a call with another nonce without validation: %v", err)
	}
}

// A call from a sender with the nonce 2^64-1 fails in both validation modes (EIP-2681): without validation the
// nonce would wrap.
func TestSimulateV1NonceLimit(t *testing.T) {
	maxNonce := hexutil.Uint64(^uint64(0))
	for _, validate := range []bool{false, true} {
		_, err := simulate(t, newSimBackendMock(false), simOpts{Validation: validate, BlockStateCalls: []simBlock{{
			StateOverrides: &StateOverride{simSender: OverrideAccount{Nonce: &maxNonce}},
			Calls:          []TransactionArgs{simCall(simSender, simBalance, 0)},
		}}})
		if err == nil || !strings.Contains(err.Error(), core.ErrNonceMax.Error()) {
			t.Errorf("validation=%v: error %v, want %v", validate, err, core.ErrNonceMax)
		}
	}
}

// Logs which are dropped because their call or call frame failed do not use a log index, so the indices match
// the ones in receipts.
func TestSimulateV1LogIndex(t *testing.T) {
	var (
		emitter = common.HexToAddress("0xc0de000000000000000000000000000000000002")
		outer   = common.HexToAddress("0xc0de000000000000000000000000000000000003")
		invalid = common.HexToAddress("0xc0de000000000000000000000000000000000004")
		// PUSH1 0 PUSH1 0 LOG0 STOP
		emitterCode = hexutil.Bytes(common.FromHex("60006000a000"))
		// LOG0, CALL(gas, reverter, 0, 0, 0, 0, 0) POP, LOG0, STOP
		outerCode = hexutil.Bytes(common.FromHex("60006000a060006000600060006000" + "73" + strings.TrimPrefix(simReverter.Hex(), "0x") + "5af150" + "60006000a000"))
		// PUSH1 0 PUSH1 0 LOG0 INVALID
		invalidCode = hexutil.Bytes(common.FromHex("60006000a0fe"))
		// INVALID uses all the gas of its call.
		invalidGas = hexutil.Uint64(100_000)
		failing    = simCall(simSender, invalid, 0)
	)
	failing.Gas = &invalidGas
	for name, test := range map[string]struct {
		calls []TransactionArgs
		want  []uint
	}{
		"failed call before a successful one": {[]TransactionArgs{simCall(simSender, simReverter, 0), simCall(simSender, emitter, 0)}, []uint{0}},
		"failed call without revert":          {[]TransactionArgs{failing, simCall(simSender, emitter, 0)}, []uint{0}},
		"reverted inner frame":                {[]TransactionArgs{simCall(simSender, outer, 0)}, []uint{0, 1}},
		"indices continue across calls": {[]TransactionArgs{simCall(simSender, emitter, 0), simCall(simSender, simReverter, 0),
			simCall(simSender, emitter, 0)}, []uint{0, 1}},
	} {
		res, err := simulate(t, newSimBackendMock(false), simOpts{BlockStateCalls: []simBlock{{
			StateOverrides: &StateOverride{
				emitter: OverrideAccount{Code: &emitterCode},
				outer:   OverrideAccount{Code: &outerCode},
				invalid: OverrideAccount{Code: &invalidCode},
			},
			Calls: test.calls,
		}}})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var have []uint
		for _, call := range callResults(t, res[0]) {
			for _, log := range call.Logs {
				have = append(have, log.Index)
			}
		}
		if !reflect.DeepEqual(have, test.want) {
			t.Errorf("%s: log indices %v, want %v", name, have, test.want)
		}
	}
}

// The receipt of a call holds only the logs of that call when an earlier call has the same transaction hash
// (simulated transactions are unsigned, the hash does not cover the sender). Both runs must give the same
// receipts root: the second has a different gas limit in the last call, so no hash is equal, and the same gas used.
func TestSimulateV1ReceiptsEqualHash(t *testing.T) {
	run := func(lastGas uint64) map[string]interface{} {
		last := simCallGas(simSender, simLogger, 0)
		gas := hexutil.Uint64(lastGas)
		last.Gas = &gas
		res, err := simulate(t, newSimBackendMock(false), simOpts{BlockStateCalls: []simBlock{{
			Calls: []TransactionArgs{simCallGas(simPoor, simLogger, 0), last},
		}}})
		if err != nil {
			t.Fatal(err)
		}
		return res[0]
	}
	equal, control := run(100_000), run(100_001)
	if have, want := equal["receiptsRoot"], control["receiptsRoot"]; have != want {
		t.Errorf("receipts root %v, want %v", have, want)
	}
	if have, want := equal["logsBloom"], control["logsBloom"]; !reflect.DeepEqual(have, want) {
		t.Errorf("logs bloom %v, want %v", have, want)
	}
}

// A difficulty override is refused when the base header has no difficulty (post-merge): it would be a no-op there.
func TestSimulateV1DifficultyOverride(t *testing.T) {
	opts := simOpts{BlockStateCalls: []simBlock{{BlockOverrides: &BlockOverrides{Difficulty: (*hexutil.Big)(big.NewInt(7))}}}}

	res, err := simulate(t, newSimBackendMock(false), opts)
	if err != nil {
		t.Fatal(err)
	}
	if have := res[0]["difficulty"].(*hexutil.Big); have.ToInt().Int64() != 7 {
		t.Errorf("difficulty %v, want 7", have)
	}
	b := newSimBackendMock(false)
	b.base.Difficulty = new(big.Int)
	_, err = simulate(t, b, opts)
	var invalid *invalidParamsError
	if !errors.As(err, &invalid) {
		t.Errorf("post-merge base: error %v, want invalid params", err)
	}
}

// A private transaction is refused: the simulation runs on the public state only. The refusal is before anything
// runs, wherever in the request the call is.
func TestSimulateV1RefusesPrivate(t *testing.T) {
	privateFor := simCall(simSender, simBalance, 0)
	privateFor.PrivateFor = []string{"key"}
	privateFrom := simCall(simSender, simBalance, 0)
	privateFrom.PrivateFrom = "key"
	restriction := simCall(simSender, simBalance, 0)
	restriction.PrivateTxType = "restricted"

	for name, args := range map[string]TransactionArgs{"privateFor": privateFor, "privateFrom": privateFrom, "restriction": restriction} {
		_, err := simulate(t, newSimBackendMock(false), simOpts{BlockStateCalls: []simBlock{
			{Calls: []TransactionArgs{simCall(simSender, simBalance, 1)}},
			{Calls: []TransactionArgs{simCall(simSender, simBalance, 1), args}},
		}})
		var invalid *invalidParamsError
		if !errors.As(err, &invalid) || !strings.Contains(err.Error(), "public transactions only") {
			t.Errorf("%s: error %v", name, err)
		}
	}
}

// The block overrides of go-ethereum 1.14.10 (feeRecipient, prevRandao, baseFeePerGas) and the names of earlier
// releases (coinbase, random, baseFee) both work, in eth_call and eth_simulateV1.
func TestBlockOverrideNames(t *testing.T) {
	for name, test := range map[string]struct {
		json    string
		wantErr bool
	}{
		"new names":     {`{"feeRecipient":"0xee00000000000000000000000000000000000001","prevRandao":"0x0000000000000000000000000000000000000000000000000000000000000001","baseFeePerGas":"0x7"}`, false},
		"old names":     {`{"coinbase":"0xee00000000000000000000000000000000000001","random":"0x0000000000000000000000000000000000000000000000000000000000000001","baseFee":"0x7"}`, false},
		"both coinbase": {`{"feeRecipient":"0xee00000000000000000000000000000000000001","coinbase":"0xee00000000000000000000000000000000000001"}`, true},
		"both random":   {`{"prevRandao":"0x0000000000000000000000000000000000000000000000000000000000000001","random":"0x0000000000000000000000000000000000000000000000000000000000000001"}`, true},
		"both basefee":  {`{"baseFeePerGas":"0x7","baseFee":"0x7"}`, true},
	} {
		var o BlockOverrides
		err := json.Unmarshal([]byte(test.json), &o)
		if (err != nil) != test.wantErr {
			t.Errorf("%s: error %v, want error %v", name, err, test.wantErr)
			continue
		}
		if test.wantErr {
			continue
		}
		if o.FeeRecipient == nil || *o.FeeRecipient != simFeeTo {
			t.Errorf("%s: fee recipient %v", name, o.FeeRecipient)
		}
		if o.PrevRandao == nil || *o.PrevRandao != common.BigToHash(big.NewInt(1)) {
			t.Errorf("%s: prev randao %v", name, o.PrevRandao)
		}
		if o.BaseFeePerGas == nil || o.BaseFeePerGas.ToInt().Int64() != 7 {
			t.Errorf("%s: base fee %v", name, o.BaseFeePerGas)
		}
	}
	// the fields which did not change their names
	var o BlockOverrides
	if err := json.Unmarshal([]byte(`{"number":"0x5","difficulty":"0x6","time":"0x7","gasLimit":"0x8","blobBaseFee":"0x9"}`), &o); err != nil {
		t.Fatal(err)
	}
	if o.Number.ToInt().Int64() != 5 || o.Difficulty.ToInt().Int64() != 6 || uint64(*o.Time) != 7 || uint64(*o.GasLimit) != 8 || o.BlobBaseFee.ToInt().Int64() != 9 {
		t.Errorf("overrides %+v", o)
	}

	// eth_call with each of the names gives the contract the fee recipient
	b := newSimBackendMock(false)
	api := NewBlockChainAPI(b)
	for _, raw := range []string{`{"feeRecipient":"0xee00000000000000000000000000000000000001"}`, `{"coinbase":"0xee00000000000000000000000000000000000001"}`} {
		var o BlockOverrides
		if err := json.Unmarshal([]byte(raw), &o); err != nil {
			t.Fatal(err)
		}
		out, err := api.Call(context.Background(), simCall(simSender, simCoinbase, 0), nil, nil, &o)
		if err != nil {
			t.Fatal(err)
		}
		if have := common.BytesToAddress(out); have != simFeeTo {
			t.Errorf("%s: COINBASE %v, want %v", raw, have, simFeeTo)
		}
	}
	// and so does eth_simulateV1
	res, err := simulate(t, b, simOpts{BlockStateCalls: []simBlock{{
		BlockOverrides: &BlockOverrides{FeeRecipient: &simFeeTo},
		Calls:          []TransactionArgs{simCall(simSender, simCoinbase, 0)},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if have := common.BytesToAddress(callResults(t, res[0])[0].ReturnValue); have != simFeeTo {
		t.Errorf("simulated COINBASE %v, want %v", have, simFeeTo)
	}
	if have := res[0]["miner"]; have != simFeeTo {
		t.Errorf("miner of the simulated block %v, want %v", have, simFeeTo)
	}
}

// The simulated gas price: without validation a call is free (base fee 0, gas price 0, as in eth_call) and needs no
// SmiloPay; a call which has a gas price pays it in SmiloPay, as a transaction does, with or without validation.
func TestSimulateV1SmiloPay(t *testing.T) {
	paid := func(from common.Address) TransactionArgs {
		args := simCall(from, simBalance, 0)
		args.GasPrice = (*hexutil.Big)(big.NewInt(1))
		return args
	}
	b := newSimBackendMock(false)
	// a sender without SmiloPay and coin runs a free call
	if _, err := simulate(t, b, simOpts{BlockStateCalls: []simBlock{{Calls: []TransactionArgs{simCall(simPoor, simBalance, 0)}}}}); err != nil {
		t.Fatalf("free call of a poor sender: %v", err)
	}
	for _, validation := range []bool{false, true} {
		// with a gas price a poor sender can not pay
		_, err := simulate(t, b, simOpts{Validation: validation, BlockStateCalls: []simBlock{{Calls: []TransactionArgs{paid(simPoor)}}}})
		var coded interface{ ErrorCode() int }
		if !errors.As(err, &coded) || coded.ErrorCode() != errCodeInsufficientFunds || !strings.Contains(err.Error(), "SmiloPay") {
			t.Errorf("validation %v: poor sender with a gas price: error %v", validation, err)
		}
		// a sender with SmiloPay and coin can, and the call is as the same one of eth_call
		res, err := simulate(t, b, simOpts{Validation: validation, BlockStateCalls: []simBlock{{Calls: []TransactionArgs{paid(simSender)}}}})
		if err != nil {
			t.Errorf("validation %v: sender with SmiloPay: %v", validation, err)
			continue
		}
		rpcNum := rpc.BlockNumberOrHashWithNumber(rpc.LatestBlockNumber)
		want, err := DoCall(context.Background(), b, paid(simSender), rpcNum, nil, nil, vm.Config{}, time.Second, b.RPCGasCap())
		if err != nil {
			t.Fatal(err)
		}
		if have := uint64(callResults(t, res[0])[0].GasUsed); have != want.UsedGas {
			t.Errorf("validation %v: simulated gas %d, eth_call gas %d", validation, have, want.UsedGas)
		}
	}
}

// Before London a simulated block has no base fee. After London it has none without validation (it would break the
// EVM when the gas price is lower), unless the block overrides it, and the base fee of the protocol with validation.
func TestSimulateV1BaseFee(t *testing.T) {
	baseFee := func(res []map[string]interface{}) *big.Int {
		if v, ok := res[0]["baseFeePerGas"].(*hexutil.Big); ok {
			return v.ToInt()
		}
		return nil
	}
	// a call which pays: a validated call has to have a fee cap over the base fee
	call := simCall(simSender, simBaseFee, 0)
	call.MaxFeePerGas = (*hexutil.Big)(big.NewInt(2 * params.InitialBaseFee))
	call.Gas = newUint64(100_000) // the SmiloPay of the sender pays for it
	opts := func(validation bool, override *hexutil.Big) simOpts {
		return simOpts{Validation: validation, BlockStateCalls: []simBlock{{
			BlockOverrides: &BlockOverrides{BaseFeePerGas: override},
			Calls:          []TransactionArgs{call},
		}}}
	}
	// no London: no base fee. A call with a fee cap is refused there (go-ethereum 1.17.9: the fee fields of
	// EIP-1559 are not valid before London), so this call has none.
	legacy := simOpts{BlockStateCalls: []simBlock{{Calls: []TransactionArgs{simCall(simSender, simBaseFee, 0)}}}}
	if _, err := simulate(t, newSimBackendMock(false), opts(false, nil)); err == nil {
		t.Error("a call with maxFeePerGas before London is accepted")
	}
	res, err := simulate(t, newSimBackendMock(false), legacy)
	if err != nil {
		t.Fatal(err)
	}
	if v := baseFee(res); v != nil {
		t.Errorf("base fee before London: %v", v)
	}
	london := newSimBackendMock(true)
	res, err = simulate(t, london, opts(false, nil))
	if err != nil {
		t.Fatal(err)
	}
	if v := baseFee(res); v == nil || v.Sign() != 0 {
		t.Errorf("base fee without validation: %v, want 0", v)
	}
	// the base fee of the protocol follows the parent, which used no gas: it falls by an eighth
	res, err = simulate(t, london, opts(true, nil))
	if err != nil {
		t.Fatal(err)
	}
	want := new(big.Int).Sub(big.NewInt(params.InitialBaseFee), big.NewInt(params.InitialBaseFee/8))
	if v := baseFee(res); v == nil || v.Cmp(want) != 0 {
		t.Errorf("base fee with validation: %v, want %v", v, want)
	}
	// an override wins, and the call sees it
	res, err = simulate(t, london, opts(false, (*hexutil.Big)(big.NewInt(77))))
	if err != nil {
		t.Fatal(err)
	}
	if v := baseFee(res); v == nil || v.Int64() != 77 {
		t.Errorf("overridden base fee: %v, want 77", v)
	}
	if have := new(big.Int).SetBytes(callResults(t, res[0])[0].ReturnValue); have.Int64() != 77 {
		t.Errorf("BASEFEE seen by the call: %v, want 77", have)
	}
}

// Logs of a call are in the result, and so are the transfers of coin when they are asked for.
func TestSimulateV1LogsAndTransfers(t *testing.T) {
	res, err := simulate(t, newSimBackendMock(false), simOpts{TraceTransfers: true, BlockStateCalls: []simBlock{{
		Calls: []TransactionArgs{simCall(simSender, simLogger, 0), simCall(simSender, simBalance, 9)},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	calls := callResults(t, res[0])
	if len(calls[0].Logs) != 1 || calls[0].Logs[0].Address != simLogger {
		t.Fatalf("logs of the logger call: %+v", calls[0].Logs)
	}
	if calls[0].Logs[0].BlockHash != res[0]["hash"] {
		t.Errorf("block hash of the log %v, hash of the block %v", calls[0].Logs[0].BlockHash, res[0]["hash"])
	}
	if len(calls[1].Logs) != 1 || calls[1].Logs[0].Address != transferAddress || calls[1].Logs[0].Topics[0] != transferTopic {
		t.Fatalf("logs of the transfer call: %+v", calls[1].Logs)
	}
	if got := new(big.Int).SetBytes(calls[1].Logs[0].Data); got.Int64() != 9 {
		t.Errorf("transfer of %v, want 9", got)
	}
	// no transfers when they are not asked for
	res, err = simulate(t, newSimBackendMock(false), simOpts{BlockStateCalls: []simBlock{{Calls: []TransactionArgs{simCall(simSender, simBalance, 9)}}}})
	if err != nil {
		t.Fatal(err)
	}
	if logs := callResults(t, res[0])[0].Logs; len(logs) != 0 {
		t.Errorf("transfer logs without traceTransfers: %+v", logs)
	}
}

// The withdrawals override of a simulated block credits the balances (in gwei) as the engine of the chain does, and
// the block carries the withdrawals; a block without the override has none.
func TestSimulateV1Withdrawals(t *testing.T) {
	b := newSimBackendMock(true)
	zero := uint64(0)
	b.config.ShanghaiTime = &zero
	b.base.Time = 50
	b.base.WithdrawalsHash = &types.EmptyWithdrawalsHash
	res, err := simulate(t, b, simOpts{BlockStateCalls: []simBlock{
		{BlockOverrides: &BlockOverrides{Withdrawals: &types.Withdrawals{{Index: 1, Validator: 2, Address: simBalance, Amount: 5}}}},
		{Calls: []TransactionArgs{simCall(simSender, simBalance, 0)}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if ws, ok := res[0]["withdrawals"].(types.Withdrawals); !ok || len(ws) != 1 || ws[0].Amount != 5 {
		t.Fatalf("withdrawals of the first block: %v", res[0]["withdrawals"])
	}
	if ws, ok := res[1]["withdrawals"].(types.Withdrawals); !ok || len(ws) != 0 {
		t.Fatalf("withdrawals of the second block: %v", res[1]["withdrawals"])
	}
	calls := callResults(t, res[1])
	if len(calls) != 1 || calls[0].Status != 1 {
		t.Fatalf("calls %+v", calls)
	}
	if have, want := new(big.Int).SetBytes(calls[0].ReturnValue), big.NewInt(1000+5*params.GWei); have.Cmp(want) != 0 {
		t.Errorf("balance after the withdrawal %v, want %v", have, want)
	}
	// the beacon root of a Cancun block can be given
	c := newSimBackendMock(true)
	c.config.ShanghaiTime, c.config.CancunTime = &zero, &zero
	c.base.WithdrawalsHash = &types.EmptyWithdrawalsHash
	root := common.Hash{0xbe, 0xac}
	if _, err := simulate(t, c, simOpts{BlockStateCalls: []simBlock{{BlockOverrides: &BlockOverrides{BeaconRoot: &root}}}}); err != nil {
		t.Fatal(err)
	}
}

// configBackendMock adds the genesis header and the head to the simulation backend, which eth_config needs.
type configBackendMock struct {
	*simBackendMock
	genesis *types.Header
}

func (b *configBackendMock) HeaderByNumber(ctx context.Context, number rpc.BlockNumber) (*types.Header, error) {
	if number == 0 {
		return b.genesis, nil
	}
	return b.simBackendMock.HeaderByNumber(ctx, number)
}

// eth_config (EIP-7910, go-ethereum 1.16.3) gives the fork which is active, the next one and the last one.
func TestEthConfig(t *testing.T) {
	mock := newSimBackendMock(true)
	cancun, prague := uint64(40), uint64(100)
	shanghai := uint64(0)
	mock.config.ShanghaiTime = &shanghai
	mock.config.CancunTime = &cancun
	mock.config.PragueTime = &prague
	mock.base.Time = 50 // Cancun is active, Prague is the next fork
	b := &configBackendMock{simBackendMock: mock, genesis: &types.Header{Number: big.NewInt(0), Difficulty: big.NewInt(1), Extra: []byte{}}}

	resp, err := NewBlockChainAPI(b).Config(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if resp.Current == nil || resp.Next == nil || resp.Last == nil {
		t.Fatalf("current %v, next %v, last %v: all three must be set", resp.Current, resp.Next, resp.Last)
	}
	if resp.Current.ActivationTime != cancun || resp.Next.ActivationTime != prague || resp.Last.ActivationTime != prague {
		t.Errorf("activation times %d %d %d, want %d %d %d", resp.Current.ActivationTime, resp.Next.ActivationTime, resp.Last.ActivationTime, cancun, prague, prague)
	}
	if resp.Current.ChainId.ToInt().Int64() != 42 {
		t.Errorf("chain id %v", resp.Current.ChainId)
	}
	if bs := resp.Current.BlobSchedule; bs == nil || bs.Max != params.DefaultCancunBlobConfig.Max {
		t.Errorf("blob schedule of Cancun: %+v", bs)
	}
	if bs := resp.Next.BlobSchedule; bs == nil || bs.Max != params.DefaultPragueBlobConfig.Max {
		t.Errorf("blob schedule of Prague: %+v", bs)
	}
	if len(resp.Current.ForkId) != 4 || len(resp.Next.ForkId) != 4 || string(resp.Current.ForkId) == string(resp.Next.ForkId) {
		t.Errorf("fork ids %x %x", []byte(resp.Current.ForkId), []byte(resp.Next.ForkId))
	}
	// Cancun adds the point evaluation precompile, Prague the BLS12-381 ones
	if _, ok := resp.Current.Precompiles["KZG_POINT_EVALUATION"]; !ok {
		t.Errorf("precompiles of Cancun: %v", resp.Current.Precompiles)
	}
	if _, ok := resp.Current.Precompiles["BLS12_G1ADD"]; ok {
		t.Errorf("precompiles of Cancun have the BLS12-381 ones: %v", resp.Current.Precompiles)
	}
	if got := resp.Next.Precompiles["BLS12_G1ADD"]; got != common.BytesToAddress([]byte{0x0b}) {
		t.Errorf("precompiles of Prague: %v", resp.Next.Precompiles)
	}
	if _, ok := resp.Current.SystemContracts["BEACON_ROOTS_ADDRESS"]; !ok || len(resp.Current.SystemContracts) != 1 {
		t.Errorf("system contracts of Cancun: %v", resp.Current.SystemContracts)
	}
	if got := resp.Next.SystemContracts["HISTORY_STORAGE_ADDRESS"]; got != params.HistoryStorageAddress {
		t.Errorf("system contracts of Prague: %v", resp.Next.SystemContracts)
	}

	// With Prague active, there is no next fork and so no last one
	mock.base.Time = 120
	resp, err = NewBlockChainAPI(b).Config(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if resp.Current == nil || resp.Current.ActivationTime != prague || resp.Next != nil || resp.Last != nil {
		t.Errorf("with the last fork active: current %+v, next %v, last %v", resp.Current, resp.Next, resp.Last)
	}
}
