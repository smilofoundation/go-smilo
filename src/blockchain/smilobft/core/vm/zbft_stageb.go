package vm

import (
	"errors"
	"fmt"
	"math/big"
	"runtime"
	"sync"
	"sync/atomic"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb/ledger"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// The operations of stage B (docs/zbft-stage-b.md) are calls to the reserved account on a chain with a `stage-b` config: the input is
// the operation byte and the fields of consensus/zbft/stageb/ledger (codec.go). On a stage B chain the operations of stage A (0x01 to
// 0x08) do not exist: a chain has stakers or notes, not both.
//
//	0x10 deposit:  the coin of the call is exactly one seat; commitment and proof
//	0x11 register: spend a note, name the key of the next term; the sender is the relayer
//	0x12 exit:     spend a seat note into a value note
//	0x13 bond:     spend a value note into a seat note and a change note
//	0x14 unshield: spend a value note, pay a public amount to a public address
//	0x15 report:   the evidence of an equivocation of a term key (the RLP of staking.Equivocation, as 0x05 of stage A): the key is
//	               guilty with its rate, the sender is paid the fixed report-reward from the pool of the term of the key
//
//	0x16 fault:    a proof of misbehaviour, an accusation or an innocence proof of the rules of the paper (as 0x06 of stage A, without a stake
//	               of the sender: an accusation carries report-bond, which comes back with the reward when the accused does not answer and
//	               goes to the pool of the term when it does). Only on a chain which enforces the rules.
//
// Every one but the deposit and the accusation of a fault takes no coin. The coin that an operation pays (the fee of the relayer, the amount of an unshield) is moved
// after the ledger accepted it, from the reserved account, and only if the account holds it.
//
// The validity rule (docs/zbft-stage-b.md, the carrier): a register, exit, bond or unshield is an anonymous operation, and whatever makes
// it fail when the transaction calls the account directly (call depth 0) makes the TRANSACTION invalid, not a failed transaction: the error is
// ErrAnonInvalid, TransitionDb returns it, a block which holds such a transaction is invalid, the miner leaves it out and the pool refuses it.
// Junk cannot take a place of a block. A contract which calls the operation (depth 1 or more) only gets a revert. A deposit and a report are
// ordinary transactions: they can fail, and have no lane.
const (
	StageBOpDeposit  = 0x10
	StageBOpRegister = 0x11
	StageBOpExit     = 0x12
	StageBOpBond     = 0x13
	StageBOpUnshield = 0x14
	StageBOpReport   = 0x15 // evidence of an equivocation of a term key (the RLP of staking.Equivocation); no coin
	StageBOpFault    = 0x16 // the rules of the paper (slash-rule-bps): the RLP of staking.FaultReport; the value is report-bond for an accusation, else none

	// The gas of the operations is set from the cost of a Groth16 check (about four pairings, 3 ms on the vendored bn256 with 11 inputs:
	// BenchmarkVerifyRegister), plus the writes of the tree (32 compressions and about eight slots) and, for a registration, the proof of
	// possession (a pairing) and the recovery of the seal key. It is priced high on purpose: until the validity rule exists, the gas is the
	// only price of a junk proof. A measurement, not a derivation: the numbers are revised with the lanes.
	stageBGasDeposit  = 1_000_000
	stageBGasRegister = 1_600_000
	stageBGasExit     = 1_300_000
	stageBGasBond     = 1_300_000
	stageBGasUnshield = 1_300_000
	stageBGasReport   = 450_000 // two BLS signatures to verify, a handful of slots (the same as the evidence of stage A)
)

// stageBVerifier gives the verifier of the proofs of a config: its five keys, parsed once. A test of this package replaces it.
var stageBVerifier = func(c *params.ZBFTStageB) (ledger.Verifier, error) {
	k, err := c.VerifyingKeys()
	if err != nil {
		return nil, err
	}
	return k, nil
}

// SetStageBVerifier replaces the verifier of the proofs and gives the function which puts the old one back. It is for the tests of the
// packages which run the rule (the pool, the state processor), which have no keys of a ceremony: a node never calls it.
func SetStageBVerifier(f func(*params.ZBFTStageB) (ledger.Verifier, error)) (restore func()) {
	old := stageBVerifier
	stageBVerifier = f
	return func() { stageBVerifier = old }
}

var (
	stageBLeafTopic      = crypto.Keccak256Hash([]byte("StageBLeaf(uint64,bytes32)"))
	stageBNullifierTopic = crypto.Keccak256Hash([]byte("StageBNullifier(bytes32)"))
	stageBGuiltyTopic    = crypto.Keccak256Hash([]byte("StageBGuilty(address,uint256)"))
	errStageBBalance     = errors.New("staking: the reserved account holds less coin than the operation pays")
	errAnonDepth         = errors.New("staking: an anonymous operation is a transaction to the account, not a call from a contract")

	// ErrAnonInvalid is the error of a transaction which is no valid transaction of a block: an anonymous operation of stage B which fails.
	// The text after it says why. ErrAnonMalformed is the part of it which does not depend on the state (the coin, the gas below the cost of
	// the operation, a calldata which does not decode): a peer which relays one is dropped. ErrAnonGas says the gas of the transaction is below
	// the cost of the operation (eth_estimateGas then raises the gas).
	ErrAnonInvalid   = errors.New("the anonymous operation is not valid")
	ErrAnonMalformed = errors.New("the anonymous operation is malformed")
	ErrAnonGas       = errors.New("the gas of the anonymous operation is below its cost")
)

// IsAnonymousOp says whether the operation byte is one of the four anonymous operations (register, exit, bond, unshield).
func IsAnonymousOp(op byte) bool { return op >= StageBOpRegister && op <= StageBOpUnshield }

// IsAnonymousTx says whether the transaction is an anonymous operation of a stage B chain: a public call of the reserved account whose first
// byte is the operation of a register, exit, bond or unshield. A byte test, no state. The pool and the rate limit of the peers use it, so they
// agree on what an anonymous operation is.
func IsAnonymousTx(config *params.ChainConfig, tx *types.Transaction) bool {
	if config == nil || config.ZBFT == nil || config.ZBFT.StageB == nil || tx.IsPrivateOn(config.ChainID) {
		return false
	}
	to := tx.To()
	return to != nil && *to == params.ZBFTStakingAddress && len(tx.Data()) > 0 && IsAnonymousOp(tx.Data()[0])
}

// StageBGasOf is the gas an operation takes (the cost the transaction must be able to pay), 0 for an unknown operation.
func StageBGasOf(op byte) uint64 {
	switch op {
	case StageBOpDeposit:
		return stageBGasDeposit
	case StageBOpRegister:
		return stageBGasRegister
	case StageBOpExit:
		return stageBGasExit
	case StageBOpBond:
		return stageBGasBond
	case StageBOpUnshield:
		return stageBGasUnshield
	case StageBOpReport:
		return stageBGasReport
	}
	return 0
}

// StageBGasLimitOf is the gas LIMIT to give the transaction of an operation (the four of stage B and the deposit): the gas the operation takes
// (StageBGasOf, what the transaction has left once its intrinsic gas is paid), the 21,000 and the data of the transaction at 68 gas a byte,
// which is the most the data of a plain transaction can cost under any rules (68 a non zero byte before Istanbul, 16 after it, and the
// floor of EIP-7623 at 40); an access list or an authorization list adds to the intrinsic gas of a transaction and is not counted (an
// operation has none). The calldata of an operation has one length, so this is a bound which does not depend on the proof or on the fork
// of the chain. What the transaction does not use comes back. 0 for an operation which is not one of them.
func StageBGasLimitOf(op byte) uint64 {
	var size int
	switch op {
	case StageBOpDeposit:
		size = ledger.DepositSize
	case StageBOpRegister:
		size = ledger.RegisterSize
	case StageBOpExit:
		size = ledger.ExitSize
	case StageBOpBond:
		size = ledger.BondSize
	case StageBOpUnshield:
		size = ledger.UnshieldSize
	default:
		return 0
	}
	return params.TxGas + params.TxDataNonZeroGasFrontier*uint64(1+size) + StageBGasOf(op)
}

// StageBMinBlockGas is the least gas limit of a block which can hold any one anonymous operation: the dearest operation at the gas limit
// which the node tells a wallet to give it (StageBGasLimitOf: its own gas and its intrinsic gas under the dearest rules). A genesis below
// it could never include one, or a wallet which follows the node would build a transaction the block cannot hold.
func StageBMinBlockGas() uint64 {
	var most uint64
	for _, op := range []byte{StageBOpRegister, StageBOpExit, StageBOpBond, StageBOpUnshield} {
		if g := StageBGasLimitOf(op); g > most {
			most = g
		}
	}
	return most
}

// StageBLane is the lane of an anonymous operation.
func StageBLane(op byte) uint8 {
	if op == StageBOpRegister {
		return staking.LaneRegister
	}
	return staking.LaneOther
}

// applyAnonOp runs one of the four anonymous operations on the ledger: decode, the checks and the proof, the writes, and the check that the
// account holds the coin the operation pays. It is the one function which says whether the operation is valid: the execution, the check of the
// pool and nothing else call the ledger for these operations. malformed is true when the calldata does not decode (state independent).
func applyAnonOp(l *ledger.Ledger, db StateDB, op byte, body []byte, caller common.Address, height uint64) (res *ledger.Result, malformed bool, err error) {
	switch op {
	case StageBOpRegister:
		a, err := ledger.DecodeRegister(body)
		if err != nil {
			return nil, true, err
		}
		res, err = l.Register(a, caller, height)
		return finishAnon(db, res, err)
	case StageBOpExit:
		a, err := ledger.DecodeExit(body)
		if err != nil {
			return nil, true, err
		}
		res, err = l.Exit(a, caller)
		return finishAnon(db, res, err)
	case StageBOpBond:
		a, err := ledger.DecodeBond(body)
		if err != nil {
			return nil, true, err
		}
		res, err = l.Bond(a, caller, height)
		return finishAnon(db, res, err)
	case StageBOpUnshield:
		a, err := ledger.DecodeUnshield(body)
		if err != nil {
			return nil, true, err
		}
		res, err = l.Unshield(a, caller)
		return finishAnon(db, res, err)
	}
	return nil, true, errStakingInput
}

func finishAnon(db StateDB, res *ledger.Result, err error) (*ledger.Result, bool, error) {
	if err != nil {
		return nil, false, err
	}
	if err := checkPayouts(db, res); err != nil {
		return nil, false, err
	}
	return res, false, nil
}

// checkPayouts is the check that the account holds at least the sum the operation pays (the surplus is a donation nobody can claim).
func checkPayouts(db StateDB, res *ledger.Result) error {
	total := new(big.Int)
	for _, pay := range res.Payouts {
		total.Add(total, pay.Amount)
	}
	need, overflow := uint256.FromBig(total)
	if overflow || db.GetBalance(staking.Address).Cmp(need) < 0 {
		return errStageBBalance
	}
	return nil
}

// StageBTxShape is the part of the validity of an anonymous operation which does not depend on the state: no coin, gas for the cost of the
// operation (gas is what the transaction has once its intrinsic gas is paid) and a calldata which decodes. Its error wraps ErrAnonInvalid and
// ErrAnonMalformed (and ErrAnonGas for the gas): a peer which relays such a transaction is at fault, whatever the state. It is nil for a
// transaction which is not an anonymous operation of a stage B chain.
func StageBTxShape(config *params.ChainConfig, data []byte, value *big.Int, gas uint64) error {
	if config == nil || config.ZBFT == nil || config.ZBFT.StageB == nil || len(data) == 0 || !IsAnonymousOp(data[0]) {
		return nil
	}
	op, body := data[0], data[1:]
	if value != nil && value.Sign() != 0 {
		return fmt.Errorf("%w: %w: %w", ErrAnonInvalid, ErrAnonMalformed, errStakingNoValue)
	}
	if gas < StageBGasOf(op) {
		return fmt.Errorf("%w: %w: %w: have %d, want %d", ErrAnonInvalid, ErrAnonMalformed, ErrAnonGas, gas, StageBGasOf(op))
	}
	var err error
	switch op {
	case StageBOpRegister:
		_, err = ledger.DecodeRegister(body)
	case StageBOpExit:
		_, err = ledger.DecodeExit(body)
	case StageBOpBond:
		_, err = ledger.DecodeBond(body)
	case StageBOpUnshield:
		_, err = ledger.DecodeUnshield(body)
	}
	if err != nil {
		return fmt.Errorf("%w: %w: %w", ErrAnonInvalid, ErrAnonMalformed, err)
	}
	return nil
}

// VerifyStageBProof verifies the proof of an anonymous operation against the public inputs read from the state db (the head of the chain),
// and keeps the answer in the cache of the verifier: the pool calls it before it takes its lock, on a state of its own, so that the check
// under the lock finds the proof verified. nil for a transaction which is not an anonymous operation. The state is only read.
func VerifyStageBProof(db StateDB, config *params.ChainConfig, from common.Address, data []byte, height uint64) error {
	if config == nil || config.ZBFT == nil || config.ZBFT.StageB == nil || len(data) == 0 || !IsAnonymousOp(data[0]) {
		return nil
	}
	p := staking.ParamsOf(config.ChainID, config.ZBFT)
	keys, err := stageBVerifier(p.StageBConfig)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrAnonInvalid, err)
	}
	l, err := ledger.New(db, p, keys)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrAnonInvalid, err)
	}
	// what costs no pairing first: a spent nullifier or a root the tree does not know is refused by the operation before its proof, so the
	// pool does not pay for a proof it will refuse
	if err := l.Screen(data[0], data[1:]); err != nil {
		return fmt.Errorf("%w: %w", ErrAnonInvalid, err)
	}
	check, err := l.Prepare(data[0], data[1:], from, height)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrAnonInvalid, err)
	}
	if err := check(); err != nil {
		return fmt.Errorf("%w: %w: %w", ErrAnonInvalid, ledger.ErrProof, err)
	}
	return nil
}

// CheckStageBTx says whether a transaction to the reserved account is a valid anonymous operation now, for the pool: the state of the head, the
// height of the block it would be in, the gas it has once its intrinsic gas is paid. nil for a transaction which is not an anonymous
// operation of a stage B chain. It runs the operation on the state and takes the writes back, so the state must not be shared with another
// goroutine while it runs (the pool holds its lock), and it has no tracer. The error wraps ErrAnonInvalid; ErrAnonMalformed too when the
// cause does not depend on the state.
func CheckStageBTx(db StateDB, config *params.ChainConfig, from common.Address, data []byte, value *big.Int, gas, height uint64) error {
	if config == nil || config.ZBFT == nil || config.ZBFT.StageB == nil || len(data) == 0 || !IsAnonymousOp(data[0]) {
		return nil
	}
	if err := StageBTxShape(config, data, value, gas); err != nil {
		return err
	}
	p := staking.ParamsOf(config.ChainID, config.ZBFT)
	op, body := data[0], data[1:]
	if !staking.LaneHasRoom(db, p, StageBLane(op), height) {
		return fmt.Errorf("%w: %w", ErrAnonInvalid, staking.ErrLaneFull)
	}
	keys, err := stageBVerifier(p.StageBConfig)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrAnonInvalid, err)
	}
	snap := db.Snapshot()
	defer db.RevertToSnapshot(snap)
	l, err := ledger.New(db, p, keys)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrAnonInvalid, err)
	}
	if _, malformed, err := applyAnonOp(l, db, op, body, from, height); err != nil {
		if malformed {
			return fmt.Errorf("%w: %w: %w", ErrAnonInvalid, ErrAnonMalformed, err)
		}
		return fmt.Errorf("%w: %w", ErrAnonInvalid, err)
	}
	return nil
}

// runZBFTStageB is the call of the reserved account on a stage B chain. The coin of the call has been moved to the account already; an
// error reverts the call (the coin goes back with it). At call depth 0 an anonymous operation which fails is not a reverted call but an invalid
// transaction (ErrAnonInvalid).
func (evm *EVM) runZBFTStageB(caller common.Address, input []byte, gas uint64, value *uint256.Int, p *staking.Params) ([]byte, uint64, error) {
	op, body := input[0], input[1:]
	anon := IsAnonymousOp(op)
	// a contract cannot call an anonymous operation (the conditions of the operation are those of a transaction); at depth 0 the call is the
	// transaction itself (evm.depth is raised by the interpreter, so it is 0 in the call of a transaction and 1 or more in any contract frame;
	// CALLCODE, DELEGATECALL and STATICCALL do not reach the account)
	if anon && evm.depth != 0 {
		return revertWith(gas, errAnonDepth)
	}
	top := anon // depth 0
	if op == StageBOpFault {
		return evm.runZBFTStageBFault(caller, body, gas, value, p)
	}
	fail := func(gas uint64, err error) ([]byte, uint64, error) {
		if top {
			return nil, 0, fmt.Errorf("%w: %w", ErrAnonInvalid, err)
		}
		return revertWith(gas, err)
	}
	// the index of a deposit in the transaction is taken first, before the gas, the keys or anything else can fail: an index is never
	// used twice, whatever a reverted call before did (the counter is not journaled)
	var depositIndex uint64
	if op == StageBOpDeposit {
		depositIndex = evm.TxContext.Deposits
		evm.TxContext.Deposits++
	}
	cost := StageBGasOf(op)
	if cost == 0 {
		return revertWith(gas, errStakingInput)
	}
	if gas < cost {
		if top {
			return nil, 0, fmt.Errorf("%w: %w: %w: have %d, want %d", ErrAnonInvalid, ErrAnonMalformed, ErrAnonGas, gas, cost)
		}
		return nil, 0, ErrOutOfGas
	}
	gas -= cost
	if op != StageBOpDeposit && !value.IsZero() {
		if top {
			return nil, 0, fmt.Errorf("%w: %w: %w", ErrAnonInvalid, ErrAnonMalformed, errStakingNoValue)
		}
		return revertWith(gas, errStakingNoValue)
	}
	height := evm.Context.BlockNumber.Uint64()
	// the lane of the block has a place (a simulation at the height of the head would see the lane of that block: not checked for it)
	lane := StageBLane(op)
	if top && !evm.TxContext.Simulated && !staking.LaneHasRoom(evm.StateDB, p, lane, height) {
		return fail(gas, staking.ErrLaneFull)
	}
	keys, err := stageBVerifier(p.StageBConfig)
	if err != nil {
		return fail(gas, err)
	}
	db := evm.StateDB
	l, err := ledger.New(db, p, keys)
	if err != nil {
		return fail(gas, err)
	}
	var res *ledger.Result
	if anon {
		var malformed bool
		if res, malformed, err = applyAnonOp(l, db, op, body, caller, height); err != nil {
			if malformed {
				return nil, 0, fmt.Errorf("%w: %w: %w", ErrAnonInvalid, ErrAnonMalformed, err)
			}
			return fail(gas, err)
		}
		if top && !evm.TxContext.Simulated {
			if err := staking.LaneTake(db, p, lane, height); err != nil {
				return fail(gas, err)
			}
		}
	} else {
		switch op {
		case StageBOpDeposit:
			a, err := ledger.DecodeDeposit(body)
			if err != nil {
				return revertWith(gas, err)
			}
			res, err = l.Deposit(a, value.ToBig(), evm.TxContext.Origin, evm.TxContext.Nonce, depositIndex, height)
			if err != nil {
				return revertWith(gas, err)
			}
		case StageBOpReport:
			if res, err = l.Report(caller, body, height); err != nil {
				return revertWith(gas, err)
			}
		}
		if err := checkPayouts(db, res); err != nil {
			return revertWith(gas, err)
		}
	}
	for _, pay := range res.Payouts {
		amount, _ := uint256.FromBig(pay.Amount)
		evm.Context.Transfer(db, staking.Address, pay.To, amount, evm.Context.BlockNumber)
	}
	for _, lf := range res.Leaves {
		db.AddLog(&types.Log{Address: params.ZBFTStakingAddress, Topics: []common.Hash{stageBLeafTopic, common.BigToHash(new(big.Int).SetUint64(lf.Index))},
			Data: lf.Commit.Bytes(), BlockNumber: evm.Context.BlockNumber.Uint64()})
	}
	for _, nf := range res.Nullifiers {
		db.AddLog(&types.Log{Address: params.ZBFTStakingAddress, Topics: []common.Hash{stageBNullifierTopic}, Data: nf.Bytes(),
			BlockNumber: evm.Context.BlockNumber.Uint64()})
	}
	for _, g := range res.Guilty {
		db.AddLog(&types.Log{Address: params.ZBFTStakingAddress, Topics: []common.Hash{stageBGuiltyTopic, common.BytesToHash(g.Seal.Bytes())},
			Data: common.BigToHash(new(big.Int).SetUint64(g.Rate)).Bytes(), BlockNumber: evm.Context.BlockNumber.Uint64()})
	}
	return nil, gas, nil
}

// PreverifyStageB verifies the proofs of the anonymous operations of a block in parallel before the block is executed, so that the execution
// of each transaction finds its proof in the cache of the verifier (a block of 32 operations at 3 to 6 ms each is 100 to 190 ms in sequence,
// and a node checks the blocks of every proposal it sees). The public inputs are read one by one from the state at the start of the block
// (they do not change inside a block, see ledger.Prepare) and only the checks of the proofs, which read no state, run on other goroutines.
// It is a speed-up and nothing else: a transaction which cannot be prepared, or whose proof fails here, is left to the execution, which says
// what is wrong; the state is read, never written. At most the places of the lanes are verified (32 with the defaults), whatever the block
// holds. The senders are those of the transactions, in the order of the block.
func PreverifyStageB(db StateDB, config *params.ChainConfig, height uint64, froms []common.Address, datas [][]byte) int {
	if config == nil || config.ZBFT == nil || config.ZBFT.StageB == nil {
		return 0
	}
	p := staking.ParamsOf(config.ChainID, config.ZBFT)
	var checks []func() error
	var l *ledger.Ledger
	var taken [2]uint64
	for i, data := range datas {
		if len(data) == 0 || !IsAnonymousOp(data[0]) {
			continue
		}
		// only as many as the lanes hold: the operations after them are invalid whatever their proofs are (the lane is full), and a
		// proposer must not be able to make every validator verify the proofs of thousands of junk transactions before the block is refused
		lane := StageBLane(data[0])
		if taken[lane] >= staking.LaneCap(p, lane) {
			continue
		}
		taken[lane]++
		if l == nil {
			keys, err := stageBVerifier(p.StageBConfig)
			if err != nil {
				return 0
			}
			if l, err = ledger.New(db, p, keys); err != nil {
				return 0
			}
		}
		check, err := l.Prepare(data[0], data[1:], froms[i], height)
		if err != nil {
			continue
		}
		checks = append(checks, check)
	}
	if len(checks) == 0 {
		return 0
	}
	workers := runtime.GOMAXPROCS(0)
	if workers > len(checks) {
		workers = len(checks)
	}
	var wg sync.WaitGroup
	var next atomic.Int64
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				i := int(next.Add(1)) - 1
				if i >= len(checks) {
					return
				}
				_ = checks[i]() // a failure is not kept by the cache and is found again by the execution
			}
		}()
	}
	wg.Wait()
	return len(checks)
}

// runZBFTStageBFault is operation 0x16: an ordinary call (it can fail and has no lane), whose gas is the one of a proof of the rules by
// its size and its committee (staking.FaultGas, as for 0x06 of stage A: StageBGasOf has none for it). The coin of the call, the bond of an
// accusation, is in the account; an error reverts the call and the coin goes back with it. What the reporter of a proof is paid from the
// pool is moved here, from the account, which holds the pools.
func (evm *EVM) runZBFTStageBFault(caller common.Address, body []byte, gas uint64, value *uint256.Int, p *staking.Params) ([]byte, uint64, error) {
	if !p.FaultsOn() {
		return revertWith(gas, errStakingInput) // the operation does not exist on a chain which does not enforce the rules
	}
	rep, err := staking.DecodeFaultReport(body)
	if err != nil {
		return revertWith(gas, err)
	}
	// the decoding and the state checks are paid first; the rest of the gas of the proof is taken when they pass and the signatures are to be
	// verified (a report which a state check refuses, as every node but one sends the same accusation, costs the checks and not the pairings)
	if gas < staking.FaultGasChecks {
		return nil, 0, ErrOutOfGas
	}
	gas -= staking.FaultGasChecks
	spend := func(n uint64) bool {
		if gas < n {
			return false
		}
		gas -= n
		return true
	}
	var getHash func(uint64) common.Hash
	if evm.Context.GetHash != nil {
		getHash = evm.Context.GetHash
	}
	db := evm.StateDB
	res, err := staking.ReportFaultB(db, p, caller, value.ToBig(), rep, evm.Context.BlockNumber.Uint64(), getHash, spend)
	if errors.Is(err, staking.ErrFaultGas) {
		return nil, 0, ErrOutOfGas
	}
	if err != nil {
		return revertWith(gas, err)
	}
	if res.Reward.Sign() > 0 {
		amount, _ := uint256.FromBig(res.Reward)
		if db.GetBalance(staking.Address).Lt(amount) {
			return revertWith(gas, errStageBBalance)
		}
		evm.Context.Transfer(db, staking.Address, caller, amount, evm.Context.BlockNumber)
	}
	if res.Guilty {
		db.AddLog(&types.Log{Address: params.ZBFTStakingAddress, Topics: []common.Hash{stageBGuiltyTopic, common.BytesToHash(res.Seal.Bytes())},
			Data: common.BigToHash(new(big.Int).SetUint64(res.Rate)).Bytes(), BlockNumber: evm.Context.BlockNumber.Uint64()})
	}
	return nil, gas, nil
}
