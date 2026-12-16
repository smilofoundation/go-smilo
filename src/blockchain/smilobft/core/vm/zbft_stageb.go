package vm

import (
	"errors"
	"math/big"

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
// Every one but the deposit takes no coin. The coin that an operation pays (the fee of the relayer, the amount of an unshield) is moved
// after the ledger accepted it, from the reserved account, and only if the account holds it.
//
// Until the validity rule of the carrier is built (a later part of task 8 of issue 252) an operation is an ordinary transaction which can
// fail: a flood of junk proofs is not stopped, and a stage B chain is not for a public network.
const (
	StageBOpDeposit  = 0x10
	StageBOpRegister = 0x11
	StageBOpExit     = 0x12
	StageBOpBond     = 0x13
	StageBOpUnshield = 0x14
	StageBOpReport   = 0x15 // evidence of an equivocation of a term key (the RLP of staking.Equivocation); no coin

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

var (
	stageBLeafTopic      = crypto.Keccak256Hash([]byte("StageBLeaf(uint64,bytes32)"))
	stageBNullifierTopic = crypto.Keccak256Hash([]byte("StageBNullifier(bytes32)"))
	stageBGuiltyTopic    = crypto.Keccak256Hash([]byte("StageBGuilty(address,uint256)"))
	errStageBBalance     = errors.New("staking: the reserved account holds less coin than the operation pays")
)

// runZBFTStageB is the call of the reserved account on a stage B chain. The coin of the call has been moved to the account already; an
// error reverts the call (the coin goes back with it).
func (evm *EVM) runZBFTStageB(caller common.Address, input []byte, gas uint64, value *uint256.Int, p *staking.Params) ([]byte, uint64, error) {
	op, body := input[0], input[1:]
	// the index of a deposit in the transaction is taken first, before the gas, the keys or anything else can fail: an index is never
	// used twice, whatever a reverted call before did (the counter is not journaled)
	var depositIndex uint64
	if op == StageBOpDeposit {
		depositIndex = evm.TxContext.Deposits
		evm.TxContext.Deposits++
	}
	var cost uint64
	switch op {
	case StageBOpDeposit:
		cost = stageBGasDeposit
	case StageBOpRegister:
		cost = stageBGasRegister
	case StageBOpExit:
		cost = stageBGasExit
	case StageBOpBond:
		cost = stageBGasBond
	case StageBOpUnshield:
		cost = stageBGasUnshield
	case StageBOpReport:
		cost = stageBGasReport
	default:
		return revertWith(gas, errStakingInput)
	}
	if gas < cost {
		return nil, 0, ErrOutOfGas
	}
	gas -= cost
	if op != StageBOpDeposit && !value.IsZero() {
		return revertWith(gas, errStakingNoValue)
	}
	keys, err := stageBVerifier(p.StageBConfig)
	if err != nil {
		return revertWith(gas, err)
	}
	db := evm.StateDB
	l, err := ledger.New(db, p, keys)
	if err != nil {
		return revertWith(gas, err)
	}
	height := evm.Context.BlockNumber.Uint64()
	var res *ledger.Result
	switch op {
	case StageBOpDeposit:
		index := depositIndex
		a, err := ledger.DecodeDeposit(body)
		if err != nil {
			return revertWith(gas, err)
		}
		res, err = l.Deposit(a, value.ToBig(), evm.TxContext.Origin, evm.TxContext.Nonce, index, height)
		if err != nil {
			return revertWith(gas, err)
		}
	case StageBOpRegister:
		a, err := ledger.DecodeRegister(body)
		if err != nil {
			return revertWith(gas, err)
		}
		if res, err = l.Register(a, caller, height); err != nil {
			return revertWith(gas, err)
		}
	case StageBOpExit:
		a, err := ledger.DecodeExit(body)
		if err != nil {
			return revertWith(gas, err)
		}
		if res, err = l.Exit(a, caller); err != nil {
			return revertWith(gas, err)
		}
	case StageBOpBond:
		a, err := ledger.DecodeBond(body)
		if err != nil {
			return revertWith(gas, err)
		}
		if res, err = l.Bond(a, caller, height); err != nil {
			return revertWith(gas, err)
		}
	case StageBOpUnshield:
		a, err := ledger.DecodeUnshield(body)
		if err != nil {
			return revertWith(gas, err)
		}
		if res, err = l.Unshield(a, caller); err != nil {
			return revertWith(gas, err)
		}
	case StageBOpReport:
		if res, err = l.Report(caller, body, height); err != nil {
			return revertWith(gas, err)
		}
	}
	// the coin which the operation pays: the account holds at least the sum (the surplus is a donation nobody can claim)
	total := new(big.Int)
	for _, pay := range res.Payouts {
		total.Add(total, pay.Amount)
	}
	need, overflow := uint256.FromBig(total)
	if overflow || db.GetBalance(staking.Address).Cmp(need) < 0 {
		return revertWith(gas, errStageBBalance)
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
