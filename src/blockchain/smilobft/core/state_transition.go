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
	"bytes"
	"errors"
	"fmt"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	stdmath "math"
	"math/big"

	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/params/generated"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/crypto/kzg4844"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/private"
)

// ExecutionResult includes all output after executing given evm
// message no matter the execution itself is successful or not.
type ExecutionResult struct {
	UsedGas     uint64 // Total used gas, not including the refunded gas
	MaxUsedGas  uint64 // Maximum gas consumed during execution, excluding gas refunds (go-ethereum 1.15.11)
	RefundedGas uint64 // Total gas refunded after execution
	Err         error  // Any error encountered during the execution(listed in core/vm/errors.go)
	ReturnData  []byte // Returned data from evm(function result or data supplied with revert opcode)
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
func IntrinsicGas(data []byte, accessList types.AccessList, authList []types.SetCodeAuthorization, isContractCreation bool, isHomestead, isEIP2028, isEIP3860 bool) (uint64, error) {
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
	if authList != nil {
		gas += uint64(len(authList)) * params.CallNewAccountGas
	}
	return gas, nil
}

// FloorDataGas computes the minimum gas required for a transaction based on its data tokens (EIP-7623).
func FloorDataGas(data []byte) (uint64, error) {
	var (
		z      = uint64(bytes.Count(data, []byte{0}))
		nz     = uint64(len(data)) - z
		tokens = nz*params.TxTokenPerNonZeroByte + z
	)
	// Check for overflow
	if (stdmath.MaxUint64-params.TxGas)/params.TxCostFloorPerToken < tokens {
		return 0, ErrGasUintOverflow
	}
	// Minimum gas required for a transaction based on its data tokens (EIP-7623).
	return params.TxGas + tokens*params.TxCostFloorPerToken, nil
}

// A Message contains the data derived from a single transaction that is relevant to state
// processing.
type Message struct {
	To            *common.Address
	From          common.Address
	Nonce         uint64
	Value         *big.Int
	GasLimit      uint64
	GasPrice      *big.Int
	GasFeeCap     *big.Int
	GasTipCap     *big.Int
	Data          []byte
	AccessList    types.AccessList
	BlobGasFeeCap *big.Int
	BlobHashes    []common.Hash

	// SetCodeAuthorizations is the authorization list of a set code transaction (EIP-7702, Prague): the
	// delegations are applied to the public state. A private transaction can not have one.
	SetCodeAuthorizations []types.SetCodeAuthorization

	// When SkipNonceChecks is true, the message nonce is not checked against the
	// account nonce in state.
	// This field will be set to true for operations like RPC eth_call.
	SkipNonceChecks bool

	// When SkipFromEOACheck is true, the message sender is not checked to be an EOA.
	SkipFromEOACheck bool

	// IsPrivate is set for a private transaction of Smilo (the data of the transaction is
	// the hash of the payload in the vault).
	IsPrivate bool
}

// TransactionToMessage converts a transaction into a Message.
func TransactionToMessage(tx *types.Transaction, s types.Signer, baseFee *big.Int) (*Message, error) {
	msg := &Message{
		Nonce:            tx.Nonce(),
		GasLimit:         tx.Gas(),
		GasPrice:         tx.GasPrice(),
		GasFeeCap:        tx.GasFeeCap(),
		GasTipCap:        tx.GasTipCap(),
		To:               tx.To(),
		Value:            tx.Value(),
		Data:             tx.Data(),
		AccessList:       tx.AccessList(),
		SkipNonceChecks:  false,
		SkipFromEOACheck: false,
		IsPrivate:        tx.IsPrivate(),
		BlobHashes:       tx.BlobHashes(),
		BlobGasFeeCap:    tx.BlobGasFeeCap(),

		SetCodeAuthorizations: tx.SetCodeAuthorizations(),
	}
	// If baseFee provided, set gasPrice to effectiveGasPrice.
	if baseFee != nil {
		msg.GasPrice = cmn.BigMin(msg.GasPrice.Add(msg.GasTipCap, baseFee), msg.GasFeeCap)
	}
	var err error
	msg.From, err = types.Sender(s, tx)
	return msg, err
}

// ApplyMessage computes the new state by applying the given message
// against the old state within the environment.
//
// ApplyMessage returns the bytes returned by any EVM execution (if it took place),
// the gas used (which includes gas refunds) and an error if it failed. An error always
// indicates a core error meaning that the message would always fail for that particular
// state and would never be accepted within a block.
func ApplyMessage(evm *vm.EVM, msg *Message, gp *GasPool) (*ExecutionResult, error) {
	return NewStateTransition(evm, msg, gp).TransitionDb()
}

// StateTransition represents a state transition.
//
// == The State Transitioning Model
//
// A state transition is a change made when a transaction is applied to the current world
// state. The state transitioning model does all the necessary work to work out a valid new
// state root.
//
//  1. Nonce handling
//  2. Pre pay gas
//  3. Create a new state object if the recipient is nil
//  4. Value transfer
//
// == If contract creation ==
//
//	4a. Attempt to run transaction data
//	4b. If valid, use result as code for the new state object
//
// == end ==
//
//  5. Run Script section
//  6. Derive new state root
type StateTransition struct {
	gp           *GasPool
	msg          *Message
	gasRemaining uint64
	initialGas   uint64
	state        vm.StateDB
	evm          *vm.EVM

	// blobFee is what the blob gas of the transaction costs at the blob gas price of the block (EIP-4844).
	// It is part of what buyGas takes from the sender, in SmiloPay and in coin, as the fee of the gas is:
	// it is never given back for unused gas. Where the coin of the gas goes is where the coin of the blob gas
	// goes: to the Autonity contract on the chains which have it, back to the sender on the chains which
	// refund the gas; on the other chains the blob fee is burned, as EIP-4844 has it.
	blobFee *big.Int

	// floorDataGas is the least gas a transaction of Prague pays for its data (EIP-7623), 0 when it has none.
	// What the transaction uses is never below it: the gas which is short of it is paid like the gas used is,
	// in SmiloPay and coin as docs/fees.md says.
	floorDataGas uint64

	// peakGasUsed is the gas used before the refund, at least the floor of the data: the gas allowance the
	// execution needed (ExecutionResult.MaxUsedGas). Set by the refund functions.
	peakGasUsed uint64
}

// NewStateTransition initialises and returns a new state transition object.
func NewStateTransition(evm *vm.EVM, msg *Message, gp *GasPool) *StateTransition {
	return &StateTransition{
		gp:    gp,
		evm:   evm,
		msg:   msg,
		state: evm.PublicState(),
	}
}

// to returns the recipient of the message.
func (st *StateTransition) to() common.Address {
	if st.msg == nil || st.msg.To == nil /* contract creation */ {
		return common.Address{}
	}
	return *st.msg.To
}

func (st *StateTransition) buyGas() error {
	mgval := new(big.Int).SetUint64(st.msg.GasLimit)
	mgval.Mul(mgval, st.msg.GasPrice)
	balanceCheck := new(big.Int).Set(mgval)
	if st.msg.GasFeeCap != nil {
		balanceCheck.SetUint64(st.msg.GasLimit)
		balanceCheck = balanceCheck.Mul(balanceCheck, st.msg.GasFeeCap)
	}
	balanceCheck.Add(balanceCheck, st.msg.Value)

	if st.evm.ChainConfig().IsCancun(st.evm.Context.BlockNumber, st.evm.Context.BlockTime()) {
		if blobGas := st.blobGasUsed(); blobGas > 0 {
			// Check that the user has enough funds to cover blobGasUsed * tx.BlobGasFeeCap
			blobBalanceCheck := new(big.Int).SetUint64(blobGas)
			blobBalanceCheck.Mul(blobBalanceCheck, st.msg.BlobGasFeeCap)
			balanceCheck.Add(balanceCheck, blobBalanceCheck)
			// Pay for blobGasUsed * actual blob fee
			blobFee := new(big.Int).SetUint64(blobGas)
			blobFee.Mul(blobFee, st.evm.Context.BlobBaseFee)
			mgval.Add(mgval, blobFee)
			st.blobFee = blobFee
		}
	}
	//check if balance > cost for smilopay (a chain without SmiloPay pays in coin only)
	if !st.smiloPayOff() && st.state.GetSmiloPay(st.msg.From, st.evm.Context.BlockNumber).Cmp(mgval) < 0 {
		return ErrInsufficientSmiloPay
	}
	//check if balance > cost for gas
	balanceCheckU256, overflow := uint256.FromBig(balanceCheck)
	if overflow {
		return fmt.Errorf("%w: address %v required balance exceeds 256 bits", ErrInsufficientFunds, st.msg.From.Hex())
	}
	if have, want := st.state.GetBalance(st.msg.From), balanceCheckU256; have.Cmp(want) < 0 {
		return fmt.Errorf("%w: address %v have %v want %v", ErrInsufficientFunds, st.msg.From.Hex(), have, want)
	}
	//subtract gas
	if err := st.gp.SubGas(st.msg.GasLimit); err != nil {
		return err
	}

	if st.evm.Config.Tracer != nil && st.evm.Config.Tracer.OnGasChange != nil {
		st.evm.Config.Tracer.OnGasChange(0, st.msg.GasLimit, tracing.GasChangeTxInitialBalance)
	}
	st.gasRemaining = st.msg.GasLimit

	st.initialGas = st.msg.GasLimit

	//subtract smilopay
	if !st.smiloPayOff() {
		st.state.SubSmiloPay(st.msg.From, mgval, st.evm.Context.BlockNumber)
	}
	//subtract balance to pay for gas (deposit)
	mgvalU256, _ := uint256.FromBig(mgval)
	st.state.SubBalance(st.msg.From, mgvalU256, st.evm.Context.BlockNumber, tracing.BalanceDecreaseGasBuy)
	return nil
}

func (st *StateTransition) preCheck() error {
	// Only check transactions that are not fake
	msg := st.msg
	if !msg.SkipNonceChecks {
		// Make sure this transaction's nonce is correct.
		stNonce := st.state.GetNonce(msg.From)
		if msgNonce := msg.Nonce; stNonce < msgNonce {
			return fmt.Errorf("%w: address %v, tx: %d state: %d", ErrNonceTooHigh,
				msg.From.Hex(), msgNonce, stNonce)
		} else if stNonce > msgNonce {
			return fmt.Errorf("%w: address %v, tx: %d state: %d", ErrNonceTooLow,
				msg.From.Hex(), msgNonce, stNonce)
		} else if stNonce+1 < stNonce {
			return fmt.Errorf("%w: address %v, nonce: %d", ErrNonceMax,
				msg.From.Hex(), stNonce)
		}
	}
	if !msg.SkipFromEOACheck {
		// Make sure the sender is an EOA
		codeHash := st.state.GetCodeHash(msg.From)
		if codeHash != (common.Hash{}) && codeHash != types.EmptyCodeHash {
			// An account which delegates its code (EIP-7702) is still an EOA after Prague.
			delegated := false
			if st.evm.ChainConfig().IsPrague(st.evm.Context.BlockNumber, st.evm.Context.BlockTime()) {
				_, delegated = types.ParseDelegation(st.state.GetCode(msg.From))
			}
			if !delegated {
				return fmt.Errorf("%w: address %v, codehash: %s", ErrSenderNoEOA,
					msg.From.Hex(), codeHash)
			}
		}
	}
	// Make sure that transaction gasFeeCap is greater than the baseFee (post london)
	if st.evm.ChainConfig().IsLondon(st.evm.Context.BlockNumber) {
		// Skip the checks if gas fields are zero and baseFee was explicitly disabled (eth_call)
		skipCheck := st.evm.Config.NoBaseFee && msg.GasFeeCap.BitLen() == 0 && msg.GasTipCap.BitLen() == 0
		if !skipCheck && !st.freePrivate() {
			if l := msg.GasFeeCap.BitLen(); l > 256 {
				return fmt.Errorf("%w: address %v, maxFeePerGas bit length: %d", ErrFeeCapVeryHigh,
					msg.From.Hex(), l)
			}
			if l := msg.GasTipCap.BitLen(); l > 256 {
				return fmt.Errorf("%w: address %v, maxPriorityFeePerGas bit length: %d", ErrTipVeryHigh,
					msg.From.Hex(), l)
			}
			if msg.GasFeeCap.Cmp(msg.GasTipCap) < 0 {
				return fmt.Errorf("%w: address %v, maxPriorityFeePerGas: %s, maxFeePerGas: %s", ErrTipAboveFeeCap,
					msg.From.Hex(), msg.GasTipCap, msg.GasFeeCap)
			}
			// This will panic if baseFee is nil, but basefee presence is verified
			// as part of header validation.
			if msg.GasFeeCap.Cmp(st.evm.Context.BaseFee) < 0 {
				return fmt.Errorf("%w: address %v, maxFeePerGas: %s, baseFee: %s", ErrFeeCapTooLow,
					msg.From.Hex(), msg.GasFeeCap, st.evm.Context.BaseFee)
			}
		}
	}
	// The fork rules, to refuse the fields of transaction types which are not active yet
	rules := st.evm.ChainConfig().Rules(st.evm.Context.BlockNumber, st.evm.Context.Random != nil, st.evm.Context.BlockTime())
	// Check that the access list is only present once EIP-2930 is active
	if msg.AccessList != nil && !rules.IsBerlin {
		return fmt.Errorf("%w: access list tx (sender %v)", ErrTxTypeNotSupported, msg.From)
	}
	// Check that the blob fee cap is only present once EIP-4844 is active
	if msg.BlobGasFeeCap != nil && !rules.IsCancun {
		return fmt.Errorf("%w: blob tx (sender %v)", ErrTxTypeNotSupported, msg.From)
	}
	// Check the blob version validity
	if msg.BlobHashes != nil {
		if !rules.IsCancun {
			return fmt.Errorf("%w: blob tx (sender %v)", ErrTxTypeNotSupported, msg.From)
		}
		// The to field of a blob tx type is mandatory, and a `BlobTx` transaction internally
		// has it as a non-nillable value, so any msg derived from blob transaction has it non-nil.
		// However, messages created through RPC (eth_call) don't have this restriction.
		if msg.To == nil {
			return ErrBlobTxCreate
		}
		if len(msg.BlobHashes) == 0 {
			return ErrMissingBlobHashes
		}
		for i, hash := range msg.BlobHashes {
			if !kzg4844.IsValidVersionedHash(hash[:]) {
				return fmt.Errorf("blob %d has invalid hash version", i)
			}
		}
	}

	if st.evm.ChainConfig().IsCancun(st.evm.Context.BlockNumber, st.evm.Context.BlockTime()) {
		if st.blobGasUsed() > 0 {
			// Skip the checks if gas fields are zero and blobBaseFee was explicitly disabled (eth_call)
			skipCheck := st.evm.Config.NoBaseFee && msg.BlobGasFeeCap.BitLen() == 0
			if !skipCheck {
				// This will panic if blobBaseFee is nil, but blobBaseFee presence
				// is verified as part of header validation.
				if msg.BlobGasFeeCap.Cmp(st.evm.Context.BlobBaseFee) < 0 {
					return fmt.Errorf("%w: address %v blobGasFeeCap: %v, blobBaseFee: %v", ErrBlobFeeCapTooLow,
						msg.From.Hex(), msg.BlobGasFeeCap, st.evm.Context.BlobBaseFee)
				}
			}
		}
	}
	// Check that EIP-7702 authorization list signatures are well formed.
	if msg.SetCodeAuthorizations != nil {
		if !rules.IsPrague {
			return fmt.Errorf("%w: setcode tx (sender %v)", ErrTxTypeNotSupported, msg.From)
		}
		if msg.To == nil {
			return fmt.Errorf("%w (sender %v)", ErrSetCodeTxCreate, msg.From)
		}
		if len(msg.SetCodeAuthorizations) == 0 {
			return fmt.Errorf("%w (sender %v)", ErrEmptyAuthList, msg.From)
		}
	}
	return st.buyGas()
}

// isReimbursable tells if the message is a call whose fee a successful execution gives back: the vote function of the
// oracle contract, and the functions of the accountability contract which report a fault (Autonity 1.1.1 added the
// latter to the votes of the oracle). Upstream lets a contract creation pass the test of the recipient (a creation
// whose code starts with a selector counts); here a creation is never reimbursable.
func isReimbursable(msg *Message) bool {
	if msg.To == nil {
		return false
	}
	switch *msg.To {
	case params.OracleContractAddress:
		method, err := generated.OracleAbi.MethodById(msg.Data)
		return err == nil && method.Name == "vote"
	case params.AccountabilityContractAddress:
		method, err := generated.AccountabilityAbi.MethodById(msg.Data)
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
//  2. For private transactions, the whole gas limit is deducted from the gas pool and none of it is given
//     back (#294), regardless the current node is party to the transaction or not. Before, only the intrinsic
//     gas was deducted, and the limits of the private transactions of a block could add to many times its gas limit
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
	msg := st.msg
	sender := msg.From
	homestead := st.evm.ChainConfig().IsHomestead(st.evm.Context.BlockNumber)
	istanbul := st.evm.ChainConfig().IsIstanbul(st.evm.Context.BlockNumber)
	shanghai := st.evm.ChainConfig().IsEIP3860(st.evm.Context.BlockNumber, st.evm.Context.BlockTime())

	contractCreation := msg.To == nil
	isSmilo := st.evm.ChainConfig().IsSmilo
	isGas := st.evm.ChainConfig().IsGas
	isGasRefunded := st.evm.ChainConfig().IsGasRefunded

	var data []byte
	isPrivate := false
	publicState := st.state
	if isSmilo && msg.IsPrivate {
		// What the vault answers decides what runs on the private state, and nothing else: see applyPrivate.
		isPrivate = true
		if private.VaultInstance == nil {
			log.Error("Private transaction on a node which has no vault", "payload", cmn.Bytes2Hex(msg.Data), "sender", sender)
		} else if data, err = private.VaultInstance.Get(msg.Data); err != nil {
			// A vault which cannot be asked has not said that this node is no
			// party: the transaction is not executed without that answer.
			var unreachable *private.UnreachableError
			if errors.As(err, &unreachable) {
				return nil, err
			}
			log.Error("The vault failed to give the payload of a private transaction", "payload", cmn.Bytes2Hex(msg.Data), "sender", sender, "err", err)
			data = nil
		}
	} else {
		data = msg.Data
	}

	// Pay intrinsic gas. For a private contract this is done using the public hash passed in,
	// not the private data retrieved above. This is because we need any (participant) validator
	// node to get the same result as a (non-participant) minter node, to avoid out-of-gas issues.
	// Check clauses 4-5, subtract intrinsic gas if everything is correct
	gas, err := IntrinsicGas(msg.Data, msg.AccessList, msg.SetCodeAuthorizations, contractCreation, homestead, istanbul, shanghai)
	if err != nil {
		return nil, err
	}
	if st.gasRemaining < gas {
		return nil, fmt.Errorf("%w: have %d, want %d", ErrIntrinsicGas, st.gasRemaining, gas)
	}
	// Gas limit suffices for the floor data cost (EIP-7623, Prague). A private transaction has the hash of its
	// payload as data and pays no gas: it has no floor.
	if st.evm.ChainConfig().IsPrague(st.evm.Context.BlockNumber, st.evm.Context.BlockTime()) && !isPrivate {
		st.floorDataGas, err = FloorDataGas(msg.Data)
		if err != nil {
			return nil, err
		}
		if msg.GasLimit < st.floorDataGas {
			return nil, fmt.Errorf("%w: have %d, want %d", ErrFloorDataGas, msg.GasLimit, st.floorDataGas)
		}
	}
	if t := st.evm.Config.Tracer; t != nil && t.OnGasChange != nil {
		t.OnGasChange(st.gasRemaining, st.gasRemaining-gas, tracing.GasChangeTxIntrinsicGas)
	}
	st.gasRemaining -= gas

	// Check whether the init code size has been exceeded.
	if shanghai && contractCreation && len(msg.Data) > params.MaxInitCodeSize {
		return nil, fmt.Errorf("%w: code size %v limit %v", ErrMaxInitCodeSizeExceeded, len(msg.Data), params.MaxInitCodeSize)
	}

	// Check clause 6
	value, overflow := uint256.FromBig(msg.Value)
	if overflow {
		return nil, fmt.Errorf("%w: address %v", ErrInsufficientFundsForTransfer, msg.From.Hex())
	}
	if !value.IsZero() && !st.evm.Context.CanTransfer(st.state, msg.From, value) {
		return nil, fmt.Errorf("%w: address %v", ErrInsufficientFundsForTransfer, msg.From.Hex())
	}

	// Set up the initial access list (post-Berlin) and the warm coinbase (Shanghai).
	rules := st.evm.ChainConfig().Rules(st.evm.Context.BlockNumber, st.evm.Context.Random != nil, st.evm.Context.BlockTime())
	st.state.Prepare(rules, msg.From, st.evm.Context.Coinbase, msg.To, vm.ActivePrecompiles(rules), msg.AccessList)
	if isPrivate {
		return st.applyPrivate(rules, data, value), nil
	}
	var (
		leftoverGas uint64
		evm         = st.evm
		ret         []byte
		vmerr       error // vm errors do not effect consensus and are therefore not assigned to err
		gasRefund   uint64
	)
	if contractCreation {
		ret, _, leftoverGas, vmerr = evm.Create(sender, data, st.gasRemaining, value, false)
	} else {
		publicState.SetNonce(msg.From, publicState.GetNonce(sender)+1)
		// Apply the EIP-7702 authorizations (Prague). Errors are ignored: an invalid authorization is skipped.
		if msg.SetCodeAuthorizations != nil {
			for _, auth := range msg.SetCodeAuthorizations {
				st.applyAuthorization(&auth)
			}
		}
		// Perform convenience warming of the delegation target of the recipient. The recipient is already
		// warmed in Prepare, but a delegation to it can have been set by the authorizations just applied.
		if rules.IsPrague {
			if addr, ok := types.ParseDelegation(st.state.GetCode(*msg.To)); ok {
				st.state.AddAddressToAccessList(addr)
			}
		}
		var to common.Address
		if isSmilo {
			to = *st.msg.To
		} else {
			to = st.to()
		}
		ret, leftoverGas, vmerr = evm.Call(sender, to, data, st.gasRemaining, value, false)
	}
	if vmerr != nil {
		// A stage B anonymous operation which fails is no valid transaction (docs/zbft-stage-b.md, the carrier): the error invalidates the
		// block which holds it, the miner drops the transaction and the pool refuses it. What the transaction did before (the gas it bought) is
		// discarded with the block, or reverted by the miner, as for any error of this function. With too little gas the error is an intrinsic
		// gas error as well, so that eth_estimateGas raises the gas.
		if errors.Is(vmerr, vm.ErrAnonInvalid) {
			if errors.Is(vmerr, vm.ErrAnonGas) {
				return nil, fmt.Errorf("%w: %w", ErrIntrinsicGas, vmerr)
			}
			return nil, vmerr
		}
		if st.evm.ChainConfig().PoW != nil {
			log.Debug("VM returned with error", "err", vmerr) // a chain of proof of work has many: not a line of Info for each
		} else {
			log.Info("VM returned with error", "err", vmerr)
		}
		// The only possible consensus-error would be if there wasn't
		// sufficient balance to make the transfer happen. The first
		// balance transfer may never fail.
		if vmerr == vm.ErrInsufficientBalance {
			return nil, vmerr
		}
	} else {
		log.Debug("############### state_transition, VM returned with NO error after executing evm, ", "contractCreation", contractCreation, "leftoverGas", leftoverGas, "len(ret)", len(ret), "st.gasUsed()", st.gasUsed(), "st.msg.GasPrice", st.msg.GasPrice)
	}

	if st.evm.ChainConfig().AutonityContractConfig != nil && (st.evm.ChainConfig().Istanbul != nil || st.evm.ChainConfig().SportDAO != nil || st.evm.ChainConfig().Tendermint != nil) {

		// Charge what the execution used, not only the intrinsic gas. Blocks produced
		// before this on Istanbul or SportDAO chains don't replay to the same state.
		st.gasRemaining = leftoverGas
		gasRefund = st.refundGas(st.refundQuotient())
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
		fee := new(big.Int).Mul(new(big.Int).SetUint64(st.gasUsed()), st.msg.GasPrice)
		if st.blobFee != nil {
			// the blob fee goes where the fee of the gas goes
			fee.Add(fee, st.blobFee)
		}
		if st.evm.ChainConfig().Tendermint != nil && vmerr == nil && isReimbursable(st.msg) {
			// A successful vote of a validator to the oracle contract, or a report of a fault to the accountability contract, is free: what it paid for the gas
			// it used, in coin and in SmiloPay, goes back to the sender and not to the Autonity contract.
			st.state.AddBalance(st.msg.From, toU256(fee), st.evm.Context.BlockNumber, tracing.BalanceIncreaseGasReturn)
			if fee.Sign() > 0 && !st.smiloPayOff() {
				st.state.AddSmiloPay(st.msg.From, fee)
			}
		} else {
			st.state.AddBalance(addr, toU256(fee), st.evm.Context.BlockNumber, tracing.BalanceIncreaseRewardTransactionFee)
		}

		return &ExecutionResult{UsedGas: st.gasUsed(), MaxUsedGas: st.peakGasUsed, RefundedGas: gasRefund, Err: vmerr, ReturnData: ret}, nil
	} else {

		// Pay gas used during contract creation or execution (st.gasRemaining tracks remaining gas)
		st.gasRemaining = leftoverGas

		//give back gas if no err on EVM && IsSmilo=true,IsGas=true,IsGasRefund=true
		if vmerr == nil && isSmilo && isGas && isGasRefunded {
			log.Debug("############### state_transition, give back gas if no err on EVM after executing evm.Call, isSmilo && isGas && isGasRefunded", "contractCreation", contractCreation, "leftoverGas", leftoverGas, "len(ret)", len(ret), "st.gasUsed()", st.gasUsed(), "st.msg.GasPrice", st.msg.GasPrice)
			gasRefund = st.refundGasSmiloVersion()
			// miners do not get reward in gas for transactions on smilo
			//st.state.AddBalance(st.evm.Context.Coinbase, new(big.Int).Mul(new(big.Int).SetUint64(st.gasUsed()), st.effectiveTip()), st.evm.Context.BlockNumber)
			//running normal node should do the default
		} else {
			log.Debug("############### state_transition, refund gas left if err on EVM after executing evm.Call, ", "contractCreation", contractCreation, "leftoverGas", leftoverGas, "len(ret)", len(ret), "st.gasUsed()", st.gasUsed(), "st.msg.GasPrice", st.msg.GasPrice)
			gasRefund = st.refundGas(st.refundQuotient())
			st.payCoinbase()
		}

		return &ExecutionResult{UsedGas: st.gasUsed(), MaxUsedGas: st.peakGasUsed, RefundedGas: gasRefund, Err: vmerr, ReturnData: ret}, nil
	}
}

// applyPrivate runs the payload of a private transaction and settles its gas. Only the parties of the
// transaction have the payload, and the header of a block commits to the public state, the receipts and
// the gas used. So whatever the execution does to the public state is undone, and the gas is settled by
// what every node knows: a party, a node which is not one, a node whose vault does not answer and one
// which has none agree on the block (#291). An error of the execution never makes the transaction invalid.
//
// The block keeps the whole gas limit of the transaction (#294). A party runs the payload up to that limit and
// the others run nothing, so what a block takes from a party is bound by the gas which the transactions of the
// block took from the pool: the sum of the gas limits of its private transactions and the gas used by its public
// ones is not above the gas limit of the block. The gas used by the transaction, in its receipt and in the header,
// is still the intrinsic gas of the hash and nothing else.
func (st *StateTransition) applyPrivate(rules params.Rules, data []byte, value *uint256.Int) *ExecutionResult {
	var (
		sender       = st.msg.From
		public       = st.state
		privateState = st.evm.PrivateState()
		creation     = st.msg.To == nil
		nonce        = public.GetNonce(sender)
		ret          []byte
		vmerr        error
		// what the pool has after the gas of the transaction was taken from it, and is not given back
		held = st.gp.Gas()
	)
	// A caller with one state for both (the generator of test chains) has nothing to tell apart.
	separate := any(privateState) != any(public)
	if separate {
		// The access list (EIP-2929) and the transient storage (EIP-1153) are of one transaction. The private
		// state is the one of the whole block, and a node runs only the transactions it is a party of.
		privateState.Prepare(rules, sender, st.evm.Context.Coinbase, st.msg.To, vm.ActivePrecompiles(rules), st.msg.AccessList)
	}
	// The payload is paid as the data of a transaction is. The gas limit does not pay for the bytes of a payload (the
	// transaction has its hash), so without this the run and the analysis of the jump destinations of a payload of any
	// size would be free for every party. What the payload costs more than the hash is taken from the gas it runs with.
	// If that is not enough, the payload runs with no gas, the same on every party: code or an init code runs out of gas
	// at its first operation, a call to an account with no code does nothing. Only the run is bound by gas, not the read of
	// the payload from the vault (see private.MaxPayloadSize).
	gas := st.gasRemaining
	if len(data) > 0 {
		if cost, err := st.payloadGas(data, creation); err != nil || cost > gas {
			gas = 0
		} else {
			gas -= cost
		}
	}
	snapshot := public.Snapshot()
	if creation {
		ret, _, _, vmerr = st.evm.Create(sender, data, gas, value, true)
	} else if len(data) > 0 {
		ret, _, vmerr = st.evm.Call(sender, *st.msg.To, data, gas, value, true)
	}
	if separate {
		public.RevertToSnapshot(snapshot)
	}
	public.SetNonce(sender, nonce+1)
	if vmerr != nil {
		log.Info("VM returned with error", "err", vmerr)
	}

	// The gas of the block is the intrinsic gas of the public data only. The coin and SmiloPay of a private
	// transaction are zero (its gas price is zero): what is left of these calls is the same as a node which
	// is not a party did before.
	config := st.evm.ChainConfig()
	if config.IsGas && (config.IsGasRefunded || !creation) {
		st.refundGasSmiloVersion()
	} else {
		st.refundGas(st.refundQuotient())
		st.payCoinbase()
	}
	// the refund gave the gas which is left back to the pool: the block keeps it (#294)
	st.gp.SetGas(held)
	return &ExecutionResult{Err: vmerr, ReturnData: ret}
}

// payloadGas is what the payload of a private transaction costs as data, apart from the base gas of the transaction
// and what its hash costs: the gas of its bytes, and of the words of an init code once Shanghai is on.
func (st *StateTransition) payloadGas(payload []byte, creation bool) (uint64, error) {
	var (
		config    = st.evm.ChainConfig()
		number    = st.evm.Context.BlockNumber
		homestead = config.IsHomestead(number)
		istanbul  = config.IsIstanbul(number)
		shanghai  = config.IsEIP3860(number, st.evm.Context.BlockTime())
	)
	base, err := IntrinsicGas(nil, nil, nil, creation, homestead, istanbul, shanghai)
	if err != nil {
		return 0, err
	}
	full, err := IntrinsicGas(payload, nil, nil, creation, homestead, istanbul, shanghai)
	if err != nil {
		return 0, err
	}
	return full - base, nil
}

// refundQuotient is the cap of the gas refund: gas used divided by 2, and by 5 since EIP-3529
// (London, or Mystique of Ethereum Classic).
func (st *StateTransition) refundQuotient() uint64 {
	if st.evm.ChainConfig().IsEIP3529(st.evm.Context.BlockNumber) {
		return params.RefundQuotientEIP3529
	}
	return params.RefundQuotient
}

// toU256 converts a fee to the uint256 the balances of the state are. The fees of a transaction
// have been checked by buyGas against a balance, so they fit 256 bits.
func toU256(b *big.Int) *uint256.Int {
	v, _ := uint256.FromBig(b)
	return v
}

// payCoinbase credits the fee of the transaction to the block producer. On a ZBFT chain with rewards a part of it (reward-share-bps)
// goes instead to the staking account and to the pool of the term of the block, to be shared between the keys which were active
// (consensus/zbft/staking/reward.go). The split is here, where the fee is credited: a subtraction at the end of the block could be
// outrun by a producer which spends its fee in the same block. Nothing is minted: the coin moves.
func (st *StateTransition) payCoinbase() {
	fee := st.tipFee()
	if z := st.evm.ChainConfig().ZBFT; z != nil && z.RewardShareBps > 0 && z.Terms() {
		p := ZBFTStakingParams(st.evm.ChainConfig())
		height := st.evm.Context.BlockNumber.Uint64()
		if share := p.FeeShare(fee.ToBig()); share.Sign() > 0 {
			shareU := toU256(share)
			st.state.AddBalance(staking.Address, shareU, st.evm.Context.BlockNumber, tracing.BalanceIncreaseRewardTransactionFee)
			staking.AddToRewardPool(st.state, p, height, share)
			fee = new(uint256.Int).Sub(fee, shareU)
		}
	}
	st.state.AddBalance(st.evm.Context.Coinbase, fee, st.evm.Context.BlockNumber, tracing.BalanceIncreaseRewardTransactionFee)
}

// tipFee is the fee for the gas used, at the effective tip: what the block producer gets.
func (st *StateTransition) tipFee() *uint256.Int {
	return toU256(new(big.Int).Mul(new(big.Int).SetUint64(st.gasUsed()), st.effectiveTip()))
}

// freePrivate tells whether the message is a private transaction which pays nothing: a private
// transaction of a Smilo chain has gas price 0 and no value, so the base fee of London is not for it (#290).
func (st *StateTransition) freePrivate() bool {
	msg := st.msg
	return msg.IsPrivate && st.evm.ChainConfig().IsSmilo &&
		msg.GasPrice.Sign() == 0 && msg.GasFeeCap.Sign() == 0 && msg.GasTipCap.Sign() == 0 && msg.Value.Sign() == 0
}

// effectiveTip is what the block producer gets for each gas used: the gas price, and since
// EIP-1559 (London) the part of it which is not the base fee. Only the coin which goes to the block
// producer follows it: the share of the Autonity contract and SmiloPay are not designed for the
// base fee (docs/fees.md), and London is off in every network of go-smilo.
func (st *StateTransition) effectiveTip() *big.Int {
	if st.evm.ChainConfig().IsLondon(st.evm.Context.BlockNumber) {
		if st.freePrivate() {
			return new(big.Int) // the base fee would make the tip negative
		}
		if st.evm.Config.NoBaseFee && st.msg.GasFeeCap.Sign() == 0 && st.msg.GasTipCap.Sign() == 0 {
			// A simulated call (NoBaseFee) with no fee fields pays nothing: the base fee would make the
			// tip negative and take coin from the block producer (go-ethereum 1.10.21, #25214).
			return new(big.Int)
		}
		return cmn.BigMin(st.msg.GasTipCap, new(big.Int).Sub(st.msg.GasFeeCap, st.evm.Context.BaseFee))
	}
	return st.msg.GasPrice
}

func (st *StateTransition) refundGas(refundQuotient uint64) uint64 {
	st.recordPeakGas()
	// Apply refund counter, capped to a refund quotient
	refund := st.gasUsed() / refundQuotient
	if refund > st.state.GetRefund() {
		refund = st.state.GetRefund()
	}

	if st.evm.Config.Tracer != nil && st.evm.Config.Tracer.OnGasChange != nil && refund > 0 {
		st.evm.Config.Tracer.OnGasChange(st.gasRemaining, st.gasRemaining+refund, tracing.GasChangeTxRefunds)
	}

	st.gasRemaining += refund
	st.applyFloorDataGas()

	// Return ETH for remaining gas, exchanged at the original rate.
	remaining := new(big.Int).Mul(new(big.Int).SetUint64(st.gasRemaining), st.msg.GasPrice)

	//refund gas, only what was not used for the transaction, if any
	st.state.AddBalance(st.msg.From, toU256(remaining), st.evm.Context.BlockNumber, tracing.BalanceIncreaseGasReturn)
	st.refundSmiloPay()

	if st.evm.Config.Tracer != nil && st.evm.Config.Tracer.OnGasChange != nil && st.gasRemaining > 0 {
		st.evm.Config.Tracer.OnGasChange(st.gasRemaining, 0, tracing.GasChangeTxLeftOverReturned)
	}

	// Also return remaining gas to the block gas counter so it is
	// available for the next transaction.
	st.gp.AddGas(st.gasRemaining)

	return refund
}

// recordPeakGas keeps the gas used before any refund, raised to the floor of the data (EIP-7623, Prague).
func (st *StateTransition) recordPeakGas() {
	st.peakGasUsed = st.gasUsed()
	if st.floorDataGas > st.peakGasUsed {
		st.peakGasUsed = st.floorDataGas
	}
}

// applyFloorDataGas makes the gas used at least the floor of the data (EIP-7623, Prague): data heavy
// transactions pay the floor gas. What the transaction used is paid as before, so the SmiloPay and the
// coin the sender gets back for the unused gas are the ones of the floor.
func (st *StateTransition) applyFloorDataGas() {
	if st.floorDataGas > 0 && st.gasUsed() < st.floorDataGas {
		prev := st.gasRemaining
		st.gasRemaining = st.initialGas - st.floorDataGas
		if t := st.evm.Config.Tracer; t != nil && t.OnGasChange != nil {
			t.OnGasChange(prev, st.gasRemaining, tracing.GasChangeTxDataFloor)
		}
	}
}

// validateAuthorization validates an EIP-7702 authorization against the state.
func (st *StateTransition) validateAuthorization(auth *types.SetCodeAuthorization) (authority common.Address, err error) {
	// Verify chain ID is null or equal to current chain ID.
	if !auth.ChainID.IsZero() && auth.ChainID.CmpBig(st.evm.ChainConfig().ChainID) != 0 {
		return authority, ErrAuthorizationWrongChainID
	}
	// Limit nonce to 2^64-1 per EIP-2681.
	if auth.Nonce+1 < auth.Nonce {
		return authority, ErrAuthorizationNonceOverflow
	}
	// Validate signature values and recover authority.
	authority, err = auth.Authority()
	if err != nil {
		return authority, fmt.Errorf("%w: %v", ErrAuthorizationInvalidSignature, err)
	}
	// Check the authority account
	//  1) doesn't have code or has exisiting delegation
	//  2) matches the auth's nonce
	//
	// Note it is added to the access list even if the authorization is invalid.
	st.state.AddAddressToAccessList(authority)
	code := st.state.GetCode(authority)
	if _, ok := types.ParseDelegation(code); len(code) != 0 && !ok {
		return authority, ErrAuthorizationDestinationHasCode
	}
	if have := st.state.GetNonce(authority); have != auth.Nonce {
		return authority, ErrAuthorizationNonceMismatch
	}
	return authority, nil
}

// applyAuthorization applies an EIP-7702 code delegation to the (public) state.
func (st *StateTransition) applyAuthorization(auth *types.SetCodeAuthorization) error {
	authority, err := st.validateAuthorization(auth)
	if err != nil {
		return err
	}

	// If the account already exists in state, refund the new account cost
	// charged in the intrinsic calculation.
	if st.state.Exist(authority) {
		st.state.AddRefund(params.CallNewAccountGas - params.TxAuthTupleGas)
	}

	// Update nonce and account code.
	st.state.SetNonce(authority, auth.Nonce+1)
	if auth.Address == (common.Address{}) {
		// Delegation to zero address means clear.
		st.state.SetCode(authority, nil)
		return nil
	}

	// Otherwise install delegation to auth.Address.
	st.state.SetCode(authority, types.AddressToDelegation(auth.Address))

	return nil
}

// TODO: smilopay
func (st *StateTransition) refundGasSmiloVersion() uint64 {
	//refund := st.gasUsed()
	// if GetRefund > gasUsed, then refund what is on GetRefund (GetRefund is used for contract suicide params.SuicideRefundGas)
	// TODO: I'm not sure, if you do not pay smilo to deploy but get smilo back on suicide calls, you could earn smilo by doing this many times ?
	//if st.state.GetRefund() > refund {
	//	refund = st.state.GetRefund()
	//}

	// Gas is free here: return the whole deposit, also the part for unused gas.
	// Return ETH for deposited gas, exchanged at the original rate.
	deposit := new(big.Int).Mul(new(big.Int).SetUint64(st.initialGas), st.msg.GasPrice)
	if st.blobFee != nil {
		// the blob gas is free here as the gas is: the coin of the blob fee goes back too, SmiloPay pays it
		deposit.Add(deposit, st.blobFee)
	}
	//refund deposit gas
	st.state.AddBalance(st.msg.From, toU256(deposit), st.evm.Context.BlockNumber, tracing.BalanceIncreaseGasReturn)

	//calculate gas that was not used and return to GasPool
	st.recordPeakGas()
	refund := st.gasUsed() / st.refundQuotient()
	if refund > st.state.GetRefund() {
		refund = st.state.GetRefund()
	}
	if st.evm.Config.Tracer != nil && st.evm.Config.Tracer.OnGasChange != nil && refund > 0 {
		st.evm.Config.Tracer.OnGasChange(st.gasRemaining, st.gasRemaining+refund, tracing.GasChangeTxRefunds)
	}
	st.gasRemaining += refund
	st.applyFloorDataGas()
	st.refundSmiloPay()
	if st.evm.Config.Tracer != nil && st.evm.Config.Tracer.OnGasChange != nil && st.gasRemaining > 0 {
		st.evm.Config.Tracer.OnGasChange(st.gasRemaining, 0, tracing.GasChangeTxLeftOverReturned)
	}
	// Also return remaining gas to the block gas counter so it is
	// available for the next transaction.
	st.gp.AddGas(st.gasRemaining)

	return refund
}

// smiloPayOff reports whether the chain has no SmiloPay (params.ChainConfig.NoSmiloPay): gas is paid in coin only.
func (st *StateTransition) smiloPayOff() bool {
	return st.evm.ChainConfig().SmiloPayOff()
}

func (st *StateTransition) refundSmiloPay() {
	if st.smiloPayOff() {
		return
	}
	// buyGas takes SmiloPay for the whole gas limit: give back the part for the
	// gas which was not used.
	unused := new(big.Int).Mul(new(big.Int).SetUint64(st.gasRemaining), st.msg.GasPrice)
	if unused.Sign() > 0 {
		st.state.AddSmiloPay(st.msg.From, unused)
	}
}

// gasUsed returns the amount of gas used up by the state transition.
func (st *StateTransition) gasUsed() uint64 {
	return st.initialGas - st.gasRemaining
}

// toWordSize returns the ceiled word size required for init code payment calculation.
func toWordSize(size uint64) uint64 {
	if size > stdmath.MaxUint64-31 {
		return stdmath.MaxUint64/32 + 1
	}

	return (size + 31) / 32
}

// blobGasUsed returns the amount of blob gas used by the message.
func (st *StateTransition) blobGasUsed() uint64 {
	return uint64(len(st.msg.BlobHashes) * params.BlobTxBlobGasPerBlob)
}
