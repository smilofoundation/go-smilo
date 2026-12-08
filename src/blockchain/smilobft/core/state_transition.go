// Copyright 2019 The go-smilo Authors
// Copyright 2014 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package core

import (
	"fmt"
	stdmath "math"
	"math/big"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/params/generated"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"

	"github.com/ethereum/go-ethereum/crypto"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/private"
)

var emptyCodeHash = crypto.Keccak256Hash(nil)

/*
The State Transitioning Model

A state transition is a change made when a transaction is applied to the current world state
The state transitioning model does all the necessary work to work out a valid new state root.

1) Nonce handling
2) Pre pay gas
3) Create a new state object if the recipient is \0*32
4) Value transfer
== If contract creation ==

	4a) Attempt to run transaction data
	4b) If valid, use result as code for the new state object

== end ==
5) Run Script section
6) Derive new state root
*/
type StateTransition struct {
	gp         *GasPool
	msg        Message
	gas        uint64
	gasPrice   *big.Int
	gasFeeCap  *big.Int
	gasTipCap  *big.Int
	initialGas uint64
	value      *big.Int
	data       []byte
	state      vm.StateDB
	evm        *vm.EVM
}

// Message represents a message sent to a contract.
type Message interface {
	From() common.Address
	To() *common.Address

	GasPrice() *big.Int
	GasFeeCap() *big.Int
	GasTipCap() *big.Int
	Gas() uint64
	Value() *big.Int

	Nonce() uint64
	IsFake() bool
	Data() []byte
	AccessList() types.AccessList
}

// PrivateMessage implements a private message
type PrivateMessage interface {
	Message
	IsPrivate() bool
}

// ExecutionResult includes all output after executing given evm
// message no matter the execution itself is successful or not.
type ExecutionResult struct {
	UsedGas    uint64 // Total used gas but include the refunded gas
	Err        error  // Any error encountered during the execution(listed in core/vm/errors.go)
	ReturnData []byte // Returned data from evm(function result or data supplied with revert opcode)
}

// Unwrap returns the internal evm error which allows us for further
// analysis outside.
func (result *ExecutionResult) Unwrap() error {
	return result.Err
}

// Failed returns the indicator whether the execution is successful or not
func (result *ExecutionResult) Failed() bool { return result.Err != nil }

// Return is a helper function to help caller distinguish between revert reason
// and function return. Return returns the data after execution if no error occurs.
func (result *ExecutionResult) Return() []byte {
	if result.Err != nil {
		return nil
	}
	return common.CopyBytes(result.ReturnData)
}

// Revert returns the concrete revert reason if the execution is aborted by `REVERT`
// opcode. Note the reason can be nil if no data supplied with revert opcode.
func (result *ExecutionResult) Revert() []byte {
	if result.Err != vm.ErrExecutionReverted {
		return nil
	}
	return common.CopyBytes(result.ReturnData)
}

// IntrinsicGas computes the 'intrinsic gas' for a message with the given data.
func IntrinsicGas(data []byte, accessList types.AccessList, isContractCreation bool, isHomestead, isEIP2028 bool, isEIP3860 bool) (uint64, error) {
	// Set the starting gas for the raw transaction
	var gas uint64
	if isContractCreation && isHomestead {
		gas = params.TxGasContractCreation
	} else {
		gas = params.TxGas
	}
	// Bump the required gas by the amount of transactional data
	if len(data) > 0 {
		// Zero and non-zero bytes are priced differently
		var nz uint64
		for _, byt := range data {
			if byt != 0 {
				nz++
			}
		}
		// Make sure we don't exceed uint64 for all data combinations
		nonZeroGas := params.TxDataNonZeroGasFrontier
		if isEIP2028 {
			nonZeroGas = params.TxDataNonZeroGasEIP2028
		}
		if (stdmath.MaxUint64-gas)/nonZeroGas < nz {
			return 0, ErrGasUintOverflow
		}
		gas += nz * nonZeroGas

		z := uint64(len(data)) - nz
		if (stdmath.MaxUint64-gas)/params.TxDataZeroGas < z {
			return 0, ErrGasUintOverflow
		}
		gas += z * params.TxDataZeroGas

		if isContractCreation && isEIP3860 {
			lenWords := toWordSize(uint64(len(data)))
			if (stdmath.MaxUint64-gas)/params.InitCodeWordGas < lenWords {
				return 0, ErrGasUintOverflow
			}
			gas += lenWords * params.InitCodeWordGas
		}
	}
	if accessList != nil {
		gas += uint64(len(accessList)) * params.TxAccessListAddressGas
		gas += uint64(accessList.StorageKeys()) * params.TxAccessListStorageKeyGas
	}
	return gas, nil
}

// NewStateTransition initialises and returns a new state transition object.
func NewStateTransition(evm *vm.EVM, msg Message, gp *GasPool) *StateTransition {
	return &StateTransition{
		gp:        gp,
		evm:       evm,
		msg:       msg,
		gasPrice:  msg.GasPrice(),
		gasFeeCap: msg.GasFeeCap(),
		gasTipCap: msg.GasTipCap(),
		value:     msg.Value(),
		data:      msg.Data(),
		state:     evm.PublicState(),
	}
}

// ApplyMessage computes the new state by applying the given message
// against the old state within the environment.
//
// ApplyMessage returns the bytes returned by any EVM execution (if it took place),
// the gas used (which includes gas refunds) and an error if it failed. An error always
// indicates a core error meaning that the message would always fail for that particular
// state and would never be accepted within a block.
func ApplyMessage(evm *vm.EVM, msg Message, gp *GasPool) (*ExecutionResult, error) {
	return NewStateTransition(evm, msg, gp).TransitionDb()
}

// to returns the recipient of the message.
func (st *StateTransition) to() common.Address {
	if st.msg == nil || st.msg.To() == nil /* contract creation */ {
		return common.Address{}
	}
	return *st.msg.To()
}

func (st *StateTransition) buyGas() error {
	mgval := new(big.Int).SetUint64(st.msg.Gas())
	mgval = mgval.Mul(mgval, st.gasPrice)
	balanceCheck := mgval
	if st.gasFeeCap != nil {
		balanceCheck = new(big.Int).SetUint64(st.msg.Gas())
		balanceCheck = balanceCheck.Mul(balanceCheck, st.gasFeeCap)
		balanceCheck.Add(balanceCheck, st.value)
	}
	//check if balance > cost for smilopay
	if st.state.GetSmiloPay(st.msg.From(), st.evm.Context.BlockNumber).Cmp(mgval) < 0 {
		return ErrInsufficientSmiloPay
	}
	//check if balance > cost for gas
	if have, want := st.state.GetBalance(st.msg.From()), balanceCheck; have.Cmp(want) < 0 {
		return fmt.Errorf("%w: address %v have %v want %v", ErrInsufficientFunds, st.msg.From().Hex(), have, want)
	}
	//subtract gas
	if err := st.gp.SubGas(st.msg.Gas()); err != nil {
		return err
	}
	st.gas += st.msg.Gas()
	st.initialGas = st.msg.Gas()

	//subtract smilopay
	st.state.SubSmiloPay(st.msg.From(), mgval, st.evm.Context.BlockNumber)
	//subtract balance to pay for gas (deposit)
	st.state.SubBalance(st.msg.From(), mgval, st.evm.Context.BlockNumber)
	return nil
}

func (st *StateTransition) preCheck() error {
	// Only check transactions that are not fake
	if !st.msg.IsFake() {
		// Make sure this transaction's nonce is correct.
		stNonce := st.state.GetNonce(st.msg.From())
		if msgNonce := st.msg.Nonce(); stNonce < msgNonce {
			return fmt.Errorf("%w: address %v, tx: %d state: %d", ErrNonceTooHigh,
				st.msg.From().Hex(), msgNonce, stNonce)
		} else if stNonce > msgNonce {
			return fmt.Errorf("%w: address %v, tx: %d state: %d", ErrNonceTooLow,
				st.msg.From().Hex(), msgNonce, stNonce)
		} else if stNonce+1 < stNonce {
			return fmt.Errorf("%w: address %v, nonce: %d", ErrNonceMax,
				st.msg.From().Hex(), stNonce)
		}
		// Make sure the sender is an EOA
		if codeHash := st.state.GetCodeHash(st.msg.From()); codeHash != emptyCodeHash && codeHash != (common.Hash{}) {
			return fmt.Errorf("%w: address %v, codehash: %s", ErrSenderNoEOA,
				st.msg.From().Hex(), codeHash)
		}
	}
	// Make sure that transaction gasFeeCap is greater than the baseFee (post london)
	if st.evm.ChainConfig().IsLondon(st.evm.Context.BlockNumber) {
		// Skip the checks if gas fields are zero and baseFee was explicitly disabled (eth_call)
		if !st.evm.Config.NoBaseFee || st.gasFeeCap.BitLen() > 0 || st.gasTipCap.BitLen() > 0 {
			if l := st.gasFeeCap.BitLen(); l > 256 {
				return fmt.Errorf("%w: address %v, maxFeePerGas bit length: %d", ErrFeeCapVeryHigh,
					st.msg.From().Hex(), l)
			}
			if l := st.gasTipCap.BitLen(); l > 256 {
				return fmt.Errorf("%w: address %v, maxPriorityFeePerGas bit length: %d", ErrTipVeryHigh,
					st.msg.From().Hex(), l)
			}
			if st.gasFeeCap.Cmp(st.gasTipCap) < 0 {
				return fmt.Errorf("%w: address %v, maxPriorityFeePerGas: %s, maxFeePerGas: %s", ErrTipAboveFeeCap,
					st.msg.From().Hex(), st.gasTipCap, st.gasFeeCap)
			}
			// This will panic if baseFee is nil, but basefee presence is verified
			// as part of header validation.
			if st.gasFeeCap.Cmp(st.evm.Context.BaseFee) < 0 {
				return fmt.Errorf("%w: address %v, maxFeePerGas: %s baseFee: %s", ErrFeeCapTooLow,
					st.msg.From().Hex(), st.gasFeeCap, st.evm.Context.BaseFee)
			}
		}
	}
	return st.buyGas()
}

// isReimbursable tells if the message is a call whose fee a successful execution gives back: the vote function of the
// oracle contract, and the functions of the accountability contract which report a fault (Autonity 1.1.1 added the
// latter to the votes of the oracle). Upstream lets a contract creation pass the test of the recipient (a creation
// whose code starts with a selector counts); here a creation is never reimbursable.
func isReimbursable(msg Message) bool {
	if msg.To() == nil {
		return false
	}
	switch *msg.To() {
	case params.OracleContractAddress:
		method, err := generated.OracleAbi.MethodById(msg.Data())
		return err == nil && method.Name == "vote"
	case params.AccountabilityContractAddress:
		method, err := generated.AccountabilityAbi.MethodById(msg.Data())
		if err != nil {
			return false
		}
		return method.Name == "handleMisbehaviour" || method.Name == "handleInnocenceProof" || method.Name == "handleAccusation"
	}
	return false
}

// TransitionDb will transition the state by applying the current message and
// returning the evm execution result with following fields.
//
//   - used gas:
//     total gas used (including gas being refunded)
//   - returndata:
//     the returned data from evm
//   - concrete execution error:
//     various **EVM** error which aborts the execution,
//     e.g. ErrOutOfGas, ErrExecutionReverted
//
// However if any consensus issue encountered, return the error directly with
// nil evm execution result.
//
// Quorum:
//  1. Intrinsic gas is calculated based on the encrypted payload hash
//     and NOT the actual private payload
//  2. For private transactions, we only deduct intrinsic gas from the gas pool
//     regardless the current node is party to the transaction or not
func (st *StateTransition) TransitionDb() (*ExecutionResult, error) {
	// First check this message satisfies all consensus rules before
	// applying the message. The rules include these clauses
	//
	// 1. the nonce of the message caller is correct
	// 2. caller has enough balance to cover transaction fee(gaslimit * gasprice)
	// 3. the amount of gas required is available in the block
	// 4. the purchased gas is enough to cover intrinsic usage
	// 5. there is no overflow when calculating intrinsic gas
	// 6. caller has enough balance to cover asset transfer for **topmost** call

	// Check clauses 1-3, buy gas if everything is correct
	var err error
	if err = st.preCheck(); err != nil {
		return nil, err
	}
	if st.evm.Config.Debug {
		st.evm.Config.Tracer.CaptureTxStart(st.initialGas)
		defer func() {
			st.evm.Config.Tracer.CaptureTxEnd(st.gas)
		}()
	}

	msg := st.msg
	sender := vm.AccountRef(msg.From())
	homestead := st.evm.ChainConfig().IsHomestead(st.evm.Context.BlockNumber)
	istanbul := st.evm.ChainConfig().IsIstanbul(st.evm.Context.BlockNumber)
	shanghai := st.evm.ChainConfig().IsShanghai(st.evm.Context.BlockTime())

	contractCreation := msg.To() == nil
	isSmilo := st.evm.ChainConfig().IsSmilo
	isGas := st.evm.ChainConfig().IsGas
	isGasRefunded := st.evm.ChainConfig().IsGasRefunded

	var data []byte
	isPrivate := false
	publicState := st.state
	if msg, ok := msg.(PrivateMessage); ok && isSmilo && msg.IsPrivate() {
		if private.VaultInstance == nil {
			log.Error("&*&*&*&*& state_transition TransitionDb, Got Vault message but Vault is offline. Please report to SystemAdmin. ", "st.data", cmn.Bytes2Hex(st.data), "contractCreation", contractCreation, "isPrivate", isPrivate, "st.gasUsed", st.gasUsed(), "st.gasPrice", st.gasPrice, "sender.Address", sender.Address())
			publicState.SetNonce(sender.Address(), publicState.GetNonce(sender.Address())+1)
			return &ExecutionResult{}, nil
		} else {
			isPrivate = true
			data, err = private.VaultInstance.Get(st.data)
			// Increment the public account nonce if:
			// 1. Tx is private and *not* a participant of the group and either call or create
			// 2. Tx is private we are part of the group and is a call
			if err != nil || !contractCreation {
				publicState.SetNonce(sender.Address(), publicState.GetNonce(sender.Address())+1)
			}

			if err != nil {
				log.Error("&*&*&*&*& state_transition TransitionDb, Got Vault message but Vault failed. Please report to SystemAdmin. ", "st.data", cmn.Bytes2Hex(st.data), "contractCreation", contractCreation, "isPrivate", isPrivate, "st.gasUsed", st.gasUsed(), "st.gasPrice", st.gasPrice, "sender.Address", sender.Address())
				return &ExecutionResult{}, nil
			}
		}
	} else {
		data = st.data
	}

	// Pay intrinsic gas. For a private contract this is done using the public hash passed in,
	// not the private data retrieved above. This is because we need any (participant) validator
	// node to get the same result as a (non-participant) minter node, to avoid out-of-gas issues.
	// Check clauses 4-5, subtract intrinsic gas if everything is correct
	gas, err := IntrinsicGas(st.data, st.msg.AccessList(), contractCreation, homestead, istanbul, shanghai)
	if err != nil {
		return nil, err
	}
	if st.gas < gas {
		return nil, fmt.Errorf("%w: have %d, want %d", ErrIntrinsicGas, st.gas, gas)
	}
	st.gas -= gas

	// Check whether the init code size has been exceeded.
	if shanghai && contractCreation && len(st.data) > params.MaxInitCodeSize {
		return nil, fmt.Errorf("%w: code size %v limit %v", ErrMaxInitCodeSizeExceeded, len(st.data), params.MaxInitCodeSize)
	}

	// Check clause 6
	if msg.Value().Sign() > 0 && !st.evm.Context.CanTransfer(st.state, msg.From(), msg.Value()) {
		return nil, fmt.Errorf("%w: address %v", ErrInsufficientFundsForTransfer, msg.From().Hex())
	}

	// Set up the initial access list (post-Berlin) and the warm coinbase (Shanghai).
	rules := st.evm.ChainConfig().Rules(st.evm.Context.BlockNumber, st.evm.Context.Random != nil, st.evm.Context.BlockTime())
	st.state.Prepare(rules, msg.From(), st.evm.Context.Coinbase, msg.To(), vm.ActivePrecompiles(rules), msg.AccessList())
	var (
		leftoverGas uint64
		evm         = st.evm
		ret         []byte
		vmerr       error // vm errors do not effect consensus and are therefore not assigned to err
	)
	if contractCreation {
		ret, _, leftoverGas, vmerr = evm.Create(sender, data, st.gas, st.value, isPrivate)
	} else {
		// Increment the account nonce only if the transaction isn't private.
		// If the transaction is private it has already been incremented on
		// the public state.
		if !isPrivate {
			publicState.SetNonce(msg.From(), publicState.GetNonce(sender.Address())+1)
		}
		var to common.Address
		if isSmilo {
			to = *st.msg.To()
		} else {
			to = st.to()
		}
		//if input is empty for the smart contract call, return
		if len(data) == 0 && isPrivate {
			if isSmilo && isGas {
				st.refundGasSmiloVersion()
			} else {
				st.refundGas(st.refundQuotient())
				st.state.AddBalance(st.evm.Context.Coinbase, new(big.Int).Mul(new(big.Int).SetUint64(st.gasUsed()), st.effectiveTip()), st.evm.Context.BlockNumber)
			}
			return &ExecutionResult{}, nil
		}

		log.Debug("############### state_transition, will execute evm.Call, ", "isPrivate", isPrivate)
		ret, leftoverGas, vmerr = evm.Call(sender, to, data, st.gas, st.value, isPrivate)
	}
	if vmerr != nil {
		log.Info("VM returned with error", "err", vmerr)
		// The only possible consensus-error would be if there wasn't
		// sufficient balance to make the transfer happen. The first
		// balance transfer may never fail.
		if vmerr == vm.ErrInsufficientBalance {
			return nil, vmerr
		}
	} else {
		log.Debug("############### state_transition, VM returned with NO error after executing evm, ", "contractCreation", contractCreation, "isPrivate", isPrivate, "leftoverGas", leftoverGas, "len(ret)", len(ret), "st.gasUsed()", st.gasUsed(), "st.gasPrice", st.gasPrice)
	}

	if !isPrivate && st.evm.ChainConfig().AutonityContractConfig != nil && (st.evm.ChainConfig().Istanbul != nil || st.evm.ChainConfig().SportDAO != nil || st.evm.ChainConfig().Tendermint != nil) {

		// Charge what the execution used, not only the intrinsic gas. Blocks produced
		// before this on Istanbul or SportDAO chains don't replay to the same state.
		st.gas = leftoverGas
		st.refundGas(st.refundQuotient())
		// Autonity 0.6.0 (Tendermint) has a fixed contract address, the older
		// versions derive it from the configured deployer.
		addr := params.AutonityContractAddress
		if st.evm.ChainConfig().Tendermint == nil {
			var innerErr error
			addr, innerErr = st.evm.ChainConfig().AutonityContractConfig.GetContractAddress()
			if innerErr != nil {
				return nil, innerErr
			}
		}
		fee := new(big.Int).Mul(new(big.Int).SetUint64(st.gasUsed()), st.gasPrice)
		if st.evm.ChainConfig().Tendermint != nil && vmerr == nil && isReimbursable(st.msg) {
			// A successful vote of a validator to the oracle contract, or a report of a fault to the accountability contract, is free: what it paid for the gas
			// it used, in coin and in SmiloPay, goes back to the sender and not to the Autonity contract.
			st.state.AddBalance(st.msg.From(), fee, st.evm.Context.BlockNumber)
			if fee.Sign() > 0 {
				st.state.AddSmiloPay(st.msg.From(), fee)
			}
		} else {
			st.state.AddBalance(addr, fee, st.evm.Context.BlockNumber)
		}

		return &ExecutionResult{UsedGas: st.gasUsed(), Err: vmerr, ReturnData: ret}, nil
	} else {

		// Pay gas used during contract creation or execution (st.gas tracks remaining gas)
		// However, if private contract then we don't want to do this else we can get
		// a mismatch between a (non-participant) minter and (participant) validator,
		// which can cause a 'BAD BLOCK' crash.
		if !isPrivate {
			st.gas = leftoverGas
		}

		//give back gas if no err on EVM && IsSmilo=true,IsGas=true,IsGasRefund=true
		if vmerr == nil && isSmilo && isGas && isGasRefunded {
			log.Debug("############### state_transition, give back gas if no err on EVM after executing evm.Call, isSmilo && isGas && isGasRefunded", "contractCreation", contractCreation, "isPrivate", isPrivate, "leftoverGas", leftoverGas, "len(ret)", len(ret), "st.gasUsed()", st.gasUsed(), "st.gasPrice", st.gasPrice)
			st.refundGasSmiloVersion()
			// miners do not get reward in gas for transactions on smilo
			//st.state.AddBalance(st.evm.Context.Coinbase, new(big.Int).Mul(new(big.Int).SetUint64(st.gasUsed()), st.effectiveTip()), st.evm.Context.BlockNumber)
			//running normal node should do the default
		} else {
			log.Debug("############### state_transition, refund gas left if err on EVM after executing evm.Call, ", "contractCreation", contractCreation, "isPrivate", isPrivate, "leftoverGas", leftoverGas, "len(ret)", len(ret), "st.gasUsed()", st.gasUsed(), "st.gasPrice", st.gasPrice)
			st.refundGas(st.refundQuotient())
			st.state.AddBalance(st.evm.Context.Coinbase, new(big.Int).Mul(new(big.Int).SetUint64(st.gasUsed()), st.effectiveTip()), st.evm.Context.BlockNumber)
		}

		if isPrivate {
			return &ExecutionResult{UsedGas: 0, Err: vmerr, ReturnData: ret}, nil
		}
		return &ExecutionResult{UsedGas: st.gasUsed(), Err: vmerr, ReturnData: ret}, nil
	}
}

// refundQuotient is the cap of the gas refund: gas used divided by 2, and by 5 since EIP-3529
// (London, which no network of go-smilo has).
func (st *StateTransition) refundQuotient() uint64 {
	if st.evm.ChainConfig().IsLondon(st.evm.Context.BlockNumber) {
		return params.RefundQuotientEIP3529
	}
	return params.RefundQuotient
}

// effectiveTip is what the block producer gets for each gas used: the gas price, and since
// EIP-1559 (London) the part of it which is not the base fee. Only the coin which goes to the block
// producer follows it: the share of the Autonity contract and SmiloPay are not designed for the
// base fee (docs/fees.md), and London is off in every network of go-smilo.
func (st *StateTransition) effectiveTip() *big.Int {
	if st.evm.ChainConfig().IsLondon(st.evm.Context.BlockNumber) {
		if st.evm.Config.NoBaseFee && st.gasFeeCap.Sign() == 0 && st.gasTipCap.Sign() == 0 {
			// A simulated call (NoBaseFee) with no fee fields pays nothing: the base fee would make the
			// tip negative and take coin from the block producer (go-ethereum 1.10.21, #25214).
			return new(big.Int)
		}
		return cmn.BigMin(st.gasTipCap, new(big.Int).Sub(st.gasFeeCap, st.evm.Context.BaseFee))
	}
	return st.gasPrice
}

func (st *StateTransition) refundGas(refundQuotient uint64) {
	// Apply refund counter, capped to a refund quotient
	refund := st.gasUsed() / refundQuotient
	if refund > st.state.GetRefund() {
		refund = st.state.GetRefund()
	}
	st.gas += refund

	// Return ETH for remaining gas, exchanged at the original rate.
	remaining := new(big.Int).Mul(new(big.Int).SetUint64(st.gas), st.gasPrice)

	//refund gas, only what was not used for the transaction, if any
	st.state.AddBalance(st.msg.From(), remaining, st.evm.Context.BlockNumber)
	st.refundSmiloPay()

	// Also return remaining gas to the block gas counter so it is
	// available for the next transaction.
	st.gp.AddGas(st.gas)
}

// TODO: smilopay
func (st *StateTransition) refundGasSmiloVersion() {
	//refund := st.gasUsed()
	// if GetRefund > gasUsed, then refund what is on GetRefund (GetRefund is used for contract suicide params.SuicideRefundGas)
	// TODO: I'm not sure, if you do not pay smilo to deploy but get smilo back on suicide calls, you could earn smilo by doing this many times ?
	//if st.state.GetRefund() > refund {
	//	refund = st.state.GetRefund()
	//}

	// Gas is free here: return the whole deposit, also the part for unused gas.
	// Return ETH for deposited gas, exchanged at the original rate.
	deposit := new(big.Int).Mul(new(big.Int).SetUint64(st.initialGas), st.gasPrice)
	//refund deposit gas
	st.state.AddBalance(st.msg.From(), deposit, st.evm.Context.BlockNumber)

	//calculate gas that was not used and return to GasPool
	refund := st.gasUsed() / st.refundQuotient()
	if refund > st.state.GetRefund() {
		refund = st.state.GetRefund()
	}
	st.gas += refund
	st.refundSmiloPay()
	// Also return remaining gas to the block gas counter so it is
	// available for the next transaction.
	st.gp.AddGas(st.gas)
}

func (st *StateTransition) refundSmiloPay() {
	// buyGas takes SmiloPay for the whole gas limit: give back the part for the
	// gas which was not used.
	unused := new(big.Int).Mul(new(big.Int).SetUint64(st.gas), st.gasPrice)
	if unused.Sign() > 0 {
		st.state.AddSmiloPay(st.msg.From(), unused)
	}
}

// gasUsed returns the amount of gas used up by the state transition.
func (st *StateTransition) gasUsed() uint64 {
	return st.initialGas - st.gas
}

// toWordSize returns the ceiled word size required for init code payment calculation.
func toWordSize(size uint64) uint64 {
	if size > stdmath.MaxUint64-31 {
		return stdmath.MaxUint64/32 + 1
	}

	return (size + 31) / 32
}
