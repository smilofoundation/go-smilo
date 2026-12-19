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

package vm

import (
	"errors"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
	"math"
	"math/big"
	"sync/atomic"

	"go-smilo/src/blockchain/smilobft/cmn"

	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/params"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/holiman/uint256"
)

// note: Quorum, States, and Value Transfer
//
// In Quorum there is a tricky issue in one specific case when there is call from private state to public state:
// * The state db is selected based on the callee (public)
// * With every call there is an associated value transfer -- in our case this is 0
// * Thus, there is an implicit transfer of 0 value from the caller to callee on the public state
// * However in our scenario the caller is private
// * Thus, the transfer creates a ghost of the private account on the public state with no value, code, or storage
//
// The solution is to skip this transfer of 0 value under Quorum

type (
	// CanTransferFunc is the signature of a transfer guard function
	CanTransferFunc func(StateDB, common.Address, *uint256.Int) bool
	// TransferFunc is the signature of a transfer function
	TransferFunc func(StateDB, common.Address, common.Address, *uint256.Int, *big.Int)
	// GetHashFunc returns the n'th block hash in the blockchain
	// and is used by the BLOCKHASH EVM op code.
	GetHashFunc func(uint64) common.Hash
)

// ActivePrecompiles returns the addresses of the precompiles enabled with the current
// configuration
func (evm *EVM) ActivePrecompiles() []common.Address {
	switch {
	case evm.chainRules.IsPrague:
		return PrecompiledAddressesPrague
	case evm.chainRules.IsCancun:
		return PrecompiledAddressesCancun
	case evm.chainRules.IsBerlin:
		return PrecompiledAddressesBerlin
	case evm.chainRules.IsIstanbul:
		return PrecompiledAddressesIstanbul
	case evm.chainRules.IsByzantium:
		return PrecompiledAddressesByzantium
	default:
		return PrecompiledAddressesHomestead
	}
}

// BlockContext provides the EVM with auxiliary information. Once provided
// it shouldn't be modified.
type BlockContext struct {
	// CanTransfer returns whether the account contains
	// sufficient ether to transfer the value
	CanTransfer CanTransferFunc
	// Transfer transfers ether from one account to the other
	Transfer TransferFunc
	// GetHash returns the hash corresponding to n
	GetHash GetHashFunc

	// Block information
	Coinbase      common.Address // Provides information for COINBASE
	GasLimit      uint64         // Provides information for GASLIMIT
	BlockNumber   *big.Int       // Provides information for NUMBER
	Time          *big.Int       // Provides information for TIME
	Difficulty    *big.Int       // Provides information for DIFFICULTY
	BaseFee       *big.Int       // Provides information for BASEFEE (0 if vm runs with NoBaseFee flag and 0 gas price)
	Random        *common.Hash   // Provides information for RANDOM
	BlobBaseFee   *big.Int       // Provides information for BLOBBASEFEE (0 if vm runs with NoBaseFee flag and 0 blob gas price)

	ActivityProof      *types.AggregateSignature
	ActivityProofRound uint64
}

type PublicState StateDB
type PrivateState StateDB

// TxContext provides the EVM with information about a transaction.
// All fields can change between transactions.
type TxContext struct {
	// Message information
	Origin     common.Address // Provides information for ORIGIN
	GasPrice   *big.Int       // Provides information for GASPRICE (and is used to zero the basefee if NoBaseFee is set)
	BlobHashes []common.Hash  // Provides information for BLOBHASH
	BlobFeeCap *big.Int       // Is used to zero the blobbasefee if NoBaseFee is set

	// go-smilo, ZBFT stage B: the nonce of the transaction (the nonce of the message, not the one of the state: an account with a
	// delegation changes its state nonce before the call), and how many deposits the transaction made (the index in the rho of a
	// deposit). Both are part of the TxContext, so Reset clears the counter with the transaction.
	Nonce    uint64
	Deposits uint64
	// Simulated is set for a call which is not a transaction of a block (eth_call, estimateGas, a trace of a call: the message skips the nonce
	// checks). The lane of a block is not checked for it: at the height of the head the lane of that block is the one it would see.
	Simulated bool
}

// EVM is the Ethereum Virtual Machine base object and provides
// the necessary tools to run a contract on the given state with
// the provided context. It should be noted that any error
// generated through any of the calls should be considered a
// revert-state-and-consume-all-gas operation, no checks on
// specific errors should ever be performed. The interpreter makes
// sure that any errors generated are to be considered faulty code.
//
// The EVM should never be reused and is not thread safe.
type EVM struct {
	// Context provides auxiliary blockchain related information
	Context BlockContext
	TxContext
	// StateDB gives access to the underlying state
	StateDB StateDB
	// Depth is the current call stack
	depth int

	// chainConfig contains information about the current chain
	chainConfig *params.ChainConfig
	// chain rules contains the chain rules for the current epoch
	chainRules params.Rules
	// virtual machine configuration options used to initialise the
	// evm.
	Config Config
	// table holds the opcode specific handlers
	table *JumpTable
	// abort is used to abort the EVM calling operations
	abort atomic.Bool
	// callGasTemp holds the gas available for the current call. This is needed because the
	// available gas is calculated in gasCall* according to the 63/64 rule and later
	// applied in opCall*.
	callGasTemp uint64
	// precompiles holds the precompiled contracts the EVM has in place of the ones of its rules, when it is
	// set (SetPrecompiles). Nil for every EVM of a chain.
	precompiles PrecompiledContracts

	// jumpDests stores results of JUMPDEST analysis.
	jumpDests JumpDestCache

	hasher    keccakState // Keccak256 hasher instance shared across opcodes (made on first use)
	hasherBuf common.Hash // Keccak256 hasher result array shared across opcodes

	readOnly   bool   // Whether to throw on stateful modifications
	returnData []byte // Last CALL's return data for subsequent reuse

	// Quorum additions:
	publicState       PublicState
	privateState      PrivateState
	states            [1027]*state.StateDB // TODO(joel) we should be able to get away with 1024 or maybe 1025
	currentStateDepth uint
	// This flag has different semantics from the `Interpreter:readOnly` flag (though they interact and could maybe
	// be simplified). This is set by Quorum when it's inside a Private State -> Public State read.
	smiloReadOnly bool
	readOnlyDepth uint
}

// BlockTime returns the timestamp of the block as a number, 0 when the context has none (tests).
func (ctx BlockContext) BlockTime() uint64 {
	if ctx.Time == nil {
		return 0
	}
	return ctx.Time.Uint64()
}

// NewEVM returns a new EVM. The returned EVM is not thread safe and should
// only ever be used *once*.
func NewEVM(blockCtx BlockContext, txCtx TxContext, statedb, privateState StateDB, chainConfig *params.ChainConfig, config Config) *EVM {
	evm := &EVM{
		Context:     blockCtx,
		TxContext:   txCtx,
		StateDB:     statedb,
		Config:      config,
		chainConfig: chainConfig,
		chainRules:  chainConfig.Rules(blockCtx.BlockNumber, blockCtx.Random != nil, blockCtx.BlockTime()),

		publicState:  statedb,
		privateState: privateState,
		jumpDests:    newMapJumpDests(),
	}

	evm.Push(privateState)

	evm.table = instructionSetFor(evm.chainRules)
	var extraEips []int
	if len(evm.Config.ExtraEips) > 0 {
		// Deep-copy jumptable to prevent modification of opcodes in other tables
		evm.table = copyJumpTable(evm.table)
	}
	for _, eip := range evm.Config.ExtraEips {
		if err := EnableEIP(eip, evm.table); err != nil {
			// Disable it, so caller can check if it's activated or not
			log.Error("EIP activation failed", "eip", eip, "error", err)
		} else {
			extraEips = append(extraEips, eip)
		}
	}
	evm.Config.ExtraEips = extraEips
	return evm
}

// SetJumpDestCache configures a shared analysis cache. It is fronted by a
// per-transaction map, so that eviction from the shared cache never causes the
// same code to be re-analysed within a transaction.
func (evm *EVM) SetJumpDestCache(jumpDests JumpDestCache) {
	if jumpDests == nil {
		evm.jumpDests = newMapJumpDests()
		return
	}
	evm.jumpDests = newLayeredJumpDests(jumpDests)
}

// Reset resets the EVM with a new transaction context.Reset
// This is not threadsafe and should only be done very cautiously.
// go-smilo: it does not touch the public and private state of the EVM, so it is not
// for an EVM which has a private state. go-smilo makes one EVM for each transaction
// (core.ApplyTransaction, the tracers, the call helpers), and nothing calls Reset.
func (evm *EVM) Reset(txCtx TxContext, statedb StateDB) {
	evm.TxContext = txCtx
	evm.StateDB = statedb

	// Reset the per-tx jumpdest map
	if jumpDests, ok := evm.jumpDests.(*layeredJumpDests); ok {
		jumpDests.reset()
	}
}

// Cancel cancels any running EVM operation. This may be called concurrently and
// it's safe to be called multiple times.
func (evm *EVM) Cancel() {
	evm.abort.Store(true)
}

// Cancelled returns true if Cancel has been called
func (evm *EVM) Cancelled() bool {
	return evm.abort.Load()
}

// isSystemCall reports whether the caller is the EIP-4788 style system address.
func isSystemCall(caller common.Address) bool {
	return caller == params.SystemAddress
}

// Call executes the contract associated with the addr with the given input as
// parameters. It also handles any necessary value transfer required and takes
// the necessary steps to create accounts and reverses the state in case of an
// execution error or failed value transfer.
func (evm *EVM) Call(caller common.Address, addr common.Address, input []byte, gas uint64, value *uint256.Int, IsPrivate bool) (ret []byte, leftOverGas uint64, err error) {
	IsPrivateOnDB, thisstate := getPrivateOrPublicStateDB(evm, addr)
	evm.Push(thisstate)
	defer func() { evm.Pop() }()
	if IsPrivate != IsPrivateOnDB {
		log.Debug("&*&*&*&*&*& evm.Call, ErrIsPrivateDiffThenIsPrivateOnDB, ", "from", caller.Hex(), "to", addr.Hex(), "gas", gas, "value", value, "input", cmn.Bytes2Hex(input), "evm.smiloReadOnly", evm.smiloReadOnly, "IsPrivate", IsPrivate, "IsPrivateOnDB", IsPrivateOnDB)
		IsPrivate = IsPrivateOnDB
	}
	// Capture the tracer start/end events in debug mode
	if evm.Config.Tracer != nil {
		evm.captureBegin(evm.depth, CALL, caller, addr, input, gas, value.ToBig())
		defer func(startGas uint64) {
			evm.captureEnd(evm.depth, startGas, leftOverGas, ret, err)
		}(gas)
	}

	// Fail if we're trying to execute above the call depth limit
	if evm.depth > int(params.CallCreateDepth) {
		return nil, gas, ErrDepth
	}
	syscall := isSystemCall(caller)

	// Fail if we're trying to transfer more than the available balance
	// transfer is only allowed on publicState, update it here to allow estimateGas to work
	if !syscall && !value.IsZero() && !evm.Context.CanTransfer(evm.StateDB, caller, value) {
		log.Debug("EVM.Call, CanTransfer, ErrInsufficientBalance, ", "from", caller.Hex(), "to", addr.Hex(), "gas", gas, "value", value, "input", cmn.Bytes2Hex(input), "evm.smiloReadOnly", evm.smiloReadOnly, "IsPrivate", IsPrivate)
		return nil, gas, ErrInsufficientBalance
	}
	snapshot := evm.StateDB.Snapshot()
	p, isPrecompile := evm.precompile(addr)
	if !evm.StateDB.Exist(addr) {
		if !isPrecompile && evm.chainRules.IsEIP158 && value.IsZero() {
			// Calling a non-existing account, don't do anything.
			return nil, gas, nil
		}
		evm.StateDB.CreateAccount(addr)
	}
	// Perform the value transfer only in non-syscall mode.
	if syscall {
		// system calls carry no value and must not touch the system address
	} else if evm.ChainConfig().IsSmilo {
		// skip transfer if value /= 0 (see note: Quorum, States, and Value Transfer)
		if !value.IsZero() {
			// Nothing of the public state is changed by a private execution. IsPrivate says where the callee is:
			// a public one gets no coin either (gas estimation is not refused).
			if evm.smiloWriteProtected() {
				log.Debug("***************** EVM.Call, Transfer, ", "error", ErrReadOnlyValueTransfer, "IsPrivate", IsPrivate, "IsSmilo", evm.ChainConfig().IsSmilo, "value", value, "smiloReadOnly", evm.smiloReadOnly)
				return nil, gas, ErrReadOnlyValueTransfer
			}
			// zero and (not read only or not vault), can transfer
			// transfer is only allowed on publicState, update it here to allow estimateGas to work
			evm.Context.Transfer(evm.StateDB, caller, addr, value, evm.Context.BlockNumber)
			log.Trace("EVM.Call, Transfer, ", "IsPrivate", IsPrivate, "IsSmilo", evm.ChainConfig().IsSmilo, "value", value, "smiloReadOnly", evm.smiloReadOnly)
		} else {
			log.Trace("EVM.Call, Transfer, IGNORE, ", "IsPrivate", IsPrivate, "IsSmilo", evm.ChainConfig().IsSmilo, "value", value, "smiloReadOnly", evm.smiloReadOnly)
		}
	} else {
		// transfer is only allowed on publicState, update it here to allow estimateGas to work
		evm.Context.Transfer(evm.StateDB, caller, addr, value, evm.Context.BlockNumber)
		log.Trace("EVM.Call, Transfer, ", "IsPrivate", IsPrivate, "IsSmilo", evm.ChainConfig().IsSmilo, "value", value, "smiloReadOnly", evm.smiloReadOnly)
	}
	if evm.chainConfig.ZBFT != nil && addr == params.ZBFTStakingAddress && !syscall {
		// the native staking of a ZBFT chain: not a precompile, it needs the value and the callee
		ret, gas, err = evm.runZBFTStaking(caller, input, gas, value)
	} else if isPrecompile {
		ret, gas, err = RunPrecompiledContract(p, input, gas, evm.Context.BlockNumber.Uint64(), evm, caller)
	} else {
		// Initialise a new contract and set the code that is to be used by the EVM.
		// The contract is a scoped environment for this execution context only.
		code := evm.resolveCode(addr)
		if len(code) == 0 {
			ret, err = nil, nil // gas is unchanged
		} else {
			// If the account has no code, we can abort here
			// The depth-check is already done, and precompiles handled above
			contract := NewContract(caller, addr, value, gas, evm.jumpDests)
			contract.SetCallCode(evm.resolveCodeHash(addr), code)
			ret, err = evm.Run(contract, input, false, IsPrivate)
			gas = contract.Gas
		}
	}

	// When an error was returned by the EVM or when setting the creation code
	// above we revert to the snapshot and consume any gas remaining. Additionally,
	// when we're in homestead this also counts for code storage gas errors.
	if err != nil {
		evm.StateDB.RevertToSnapshot(snapshot)
		if err != ErrExecutionReverted {
			if evm.Config.Tracer != nil && evm.Config.Tracer.OnGasChange != nil {
				evm.Config.Tracer.OnGasChange(gas, 0, tracing.GasChangeCallFailedExecution)
			}
			gas = 0
		}
	}
	return ret, gas, err
}

// CallCode executes the contract associated with the addr with the given input
// as parameters. It also handles any necessary value transfer required and takes
// the necessary steps to create accounts and reverses the state in case of an
// execution error or failed value transfer.
//
// CallCode differs from Call in the sense that it executes the given address'
// code with the caller as context.
func (evm *EVM) CallCode(caller common.Address, addr common.Address, input []byte, gas uint64, value *uint256.Int, IsPrivate bool) (ret []byte, leftOverGas uint64, err error) {
	IsPrivateOnDB, thisstate := getPrivateOrPublicStateDB(evm, addr)
	evm.Push(thisstate)
	defer func() { evm.Pop() }()
	if IsPrivate != IsPrivateOnDB {
		log.Debug("&*&*&*&*&*& evm.CallCode, ErrIsPrivateDiffThenIsPrivateOnDB, ", "from", caller.Hex(), "to", addr.Hex(), "gas", gas, "value", value, "input", cmn.Bytes2Hex(input), "evm.smiloReadOnly", evm.smiloReadOnly, "IsPrivate", IsPrivate, "IsPrivateOnDB", IsPrivateOnDB)
		IsPrivate = IsPrivateOnDB
	}
	// Invoke tracer hooks that signal entering/exiting a call frame
	if evm.Config.Tracer != nil {
		evm.captureBegin(evm.depth, CALLCODE, caller, addr, input, gas, value.ToBig())
		defer func(startGas uint64) {
			evm.captureEnd(evm.depth, startGas, leftOverGas, ret, err)
		}(gas)
	}

	// Fail if we're trying to execute above the call depth limit
	if evm.depth > int(params.CallCreateDepth) {
		return nil, gas, ErrDepth
	}
	// Fail if we're trying to transfer more than the available balance
	// Note although it's noop to transfer X ether to caller itself. But
	// if caller doesn't have enough balance, it would be an error to allow
	// over-charging itself. So the check here is necessary.
	if !evm.Context.CanTransfer(evm.StateDB, caller, value) {
		return nil, gas, ErrInsufficientBalance
	}
	var snapshot = evm.StateDB.Snapshot()

	// It is allowed to call precompiles, even via delegatecall
	if p, isPrecompile := evm.precompile(addr); isPrecompile {
		ret, gas, err = RunPrecompiledContract(p, input, gas, evm.Context.BlockNumber.Uint64(), evm, caller)
	} else {
		// Initialise a new contract and set the code that is to be used by the EVM.
		// The contract is a scoped environment for this execution context only.
		contract := NewContract(caller, caller, value, gas, evm.jumpDests)
		contract.SetCallCode(evm.resolveCodeHash(addr), evm.resolveCode(addr))
		ret, err = evm.Run(contract, input, false, IsPrivate)
		gas = contract.Gas
	}
	if err != nil {
		evm.StateDB.RevertToSnapshot(snapshot)
		if err != ErrExecutionReverted {
			if evm.Config.Tracer != nil && evm.Config.Tracer.OnGasChange != nil {
				evm.Config.Tracer.OnGasChange(gas, 0, tracing.GasChangeCallFailedExecution)
			}

			gas = 0
		}
	}
	return ret, gas, err
}

// DelegateCall executes the contract associated with the addr with the given input
// as parameters. It reverses the state in case of an execution error.
//
// DelegateCall differs from CallCode in the sense that it executes the given address'
// code with the caller as context and the caller is set to the caller of the caller.
func (evm *EVM) DelegateCall(originCaller common.Address, caller common.Address, addr common.Address, input []byte, gas uint64, value *uint256.Int, IsPrivate bool) (ret []byte, leftOverGas uint64, err error) {
	IsPrivateOnDB, thisstate := getPrivateOrPublicStateDB(evm, addr)
	evm.Push(thisstate)
	defer func() { evm.Pop() }()
	if IsPrivate != IsPrivateOnDB {
		log.Debug("&*&*&*&*&*& evm.DelegateCall, ErrIsPrivateDiffThenIsPrivateOnDB, ", "from", caller.Hex(), "to", addr.Hex(), "gas", gas, "input", cmn.Bytes2Hex(input), "evm.smiloReadOnly", evm.smiloReadOnly, "IsPrivate", IsPrivate, "IsPrivateOnDB", IsPrivateOnDB)
		IsPrivate = IsPrivateOnDB
	}

	// Invoke tracer hooks that signal entering/exiting a call frame
	if evm.Config.Tracer != nil {
		// DELEGATECALL inherits value from parent call
		evm.captureBegin(evm.depth, DELEGATECALL, caller, addr, input, gas, value.ToBig())
		defer func(startGas uint64) {
			evm.captureEnd(evm.depth, startGas, leftOverGas, ret, err)
		}(gas)
	}
	// Fail if we're trying to execute above the call depth limit
	if evm.depth > int(params.CallCreateDepth) {
		return nil, gas, ErrDepth
	}
	var snapshot = evm.StateDB.Snapshot()

	// It is allowed to call precompiles, even via delegatecall
	if p, isPrecompile := evm.precompile(addr); isPrecompile {
		ret, gas, err = RunPrecompiledContract(p, input, gas, evm.Context.BlockNumber.Uint64(), evm, caller)
	} else {
		// Initialise a new contract and make initialise the delegate values
		//
		// Note: The value refers to the original value from the parent call.
		contract := NewContract(originCaller, caller, value, gas, evm.jumpDests)
		contract.SetCallCode(evm.resolveCodeHash(addr), evm.resolveCode(addr))
		ret, err = evm.Run(contract, input, false, IsPrivate)
		gas = contract.Gas
	}
	if err != nil {
		evm.StateDB.RevertToSnapshot(snapshot)
		if err != ErrExecutionReverted {
			if evm.Config.Tracer != nil && evm.Config.Tracer.OnGasChange != nil {
				evm.Config.Tracer.OnGasChange(gas, 0, tracing.GasChangeCallFailedExecution)
			}
			gas = 0
		}
	}
	return ret, gas, err
}

// StaticCall executes the contract associated with the addr with the given input
// as parameters while disallowing any modifications to the state during the call.
// Opcodes that attempt to perform such modifications will result in exceptions
// instead of performing the modifications.
func (evm *EVM) StaticCall(caller common.Address, addr common.Address, input []byte, gas uint64, IsPrivate bool) (ret []byte, leftOverGas uint64, err error) {
	// Invoke tracer hooks that signal entering/exiting a call frame
	if evm.Config.Tracer != nil {
		evm.captureBegin(evm.depth, STATICCALL, caller, addr, input, gas, nil)
		defer func(startGas uint64) {
			evm.captureEnd(evm.depth, startGas, leftOverGas, ret, err)
		}(gas)
	}
	// Fail if we're trying to execute above the call depth limit
	if evm.depth > int(params.CallCreateDepth) {
		return nil, gas, ErrDepth
	}

	IsPrivateOnDB, stateDB := getPrivateOrPublicStateDB(evm, addr)
	if IsPrivate != IsPrivateOnDB {
		log.Debug("&*&*&*&*&*& evm.StaticCall, ErrIsPrivateDiffThenIsPrivateOnDB, ", "from", caller.Hex(), "to", addr.Hex(), "gas", gas, "input", cmn.Bytes2Hex(input), "evm.smiloReadOnly", evm.smiloReadOnly, "IsPrivate", IsPrivate, "IsPrivateOnDB", IsPrivateOnDB)
		IsPrivate = IsPrivateOnDB
	}

	// We take a snapshot here. This is a bit counter-intuitive, and could probably be skipped.
	// However, even a staticcall is considered a 'touch'. On mainnet, static calls were introduced
	// after all empty accounts were deleted, so this is not required. However, if we omit this,
	// then certain tests start failing; stRevertTest/RevertPrecompiledTouchExactOOG.json.
	// We could change this, but for now it's left for legacy reasons
	var snapshot = stateDB.Snapshot()

	// We do an AddBalance of zero here, just in order to trigger a touch.
	// This doesn't matter on Mainnet, where all empties are gone at the time of Byzantium,
	// but is the correct thing to do and matters on other networks, in tests, and potential
	// future scenarios
	// A touch deletes an empty account (EIP-161): not one of the public state in an execution which has a private
	// state too, which only the parties of a private transaction run. The revert of the state after it does not
	// undo the touch of the account 0x03.
	if any(stateDB) != any(evm.publicState) || any(evm.publicState) == any(evm.privateState) {
		stateDB.AddBalance(addr, new(uint256.Int), evm.Context.BlockNumber, tracing.BalanceChangeTouchAccount)
	}

	if sp, ok := evm.zbftOracleReadable(addr, input); ok && any(stateDB) == any(evm.publicState) {
		// the oracle of a ZBFT chain: a contract reads a price with a static call (the account has no code)
		ret, gas, err = oracleRead(stateDB, sp, input, gas)
	} else if p, isPrecompile := evm.precompile(addr); isPrecompile {
		ret, gas, err = RunPrecompiledContract(p, input, gas, evm.Context.BlockNumber.Uint64(), evm, caller)
	} else {
		// Initialise a new contract and set the code that is to be used by the EVM.
		// The contract is a scoped environment for this execution context only.
		contract := NewContract(caller, addr, new(uint256.Int), gas, evm.jumpDests)
		contract.SetCallCode(evm.resolveCodeHashIn(stateDB, addr), evm.resolveCodeIn(stateDB, addr))
		// When an error was returned by the EVM or when setting the creation code
		// above we revert to the snapshot and consume any gas remaining. Additionally
		// when we're in Homestead this also counts for code storage gas errors.
		ret, err = evm.Run(contract, input, true, IsPrivate)
		gas = contract.Gas
	}
	if err != nil {
		stateDB.RevertToSnapshot(snapshot)
		if err != ErrExecutionReverted {
			if evm.Config.Tracer != nil && evm.Config.Tracer.OnGasChange != nil {
				evm.Config.Tracer.OnGasChange(gas, 0, tracing.GasChangeCallFailedExecution)
			}

			gas = 0
		}
	}
	return ret, gas, err
}

// create creates a new contract using code as deployment code.
func (evm *EVM) create(caller common.Address, code []byte, gas uint64, value *uint256.Int, address common.Address, typ OpCode, IsPrivate bool) (ret []byte, contractAddr common.Address, leftOverGas uint64, err error) {
	if evm.Config.Tracer != nil {
		evm.captureBegin(evm.depth, typ, caller, address, code, gas, value.ToBig())
		defer func(startGas uint64) {
			evm.captureEnd(evm.depth, startGas, leftOverGas, ret, err)
		}(gas)
	}
	// Depth check execution. Fail if we're trying to execute above the
	// limit.
	if evm.depth > int(params.CallCreateDepth) {
		return nil, common.Address{}, gas, ErrDepth
	}
	if !evm.Context.CanTransfer(evm.StateDB, caller, value) {
		return nil, common.Address{}, gas, ErrInsufficientBalance
	}

	// Quorum
	// Get the right state in case of a dual state environment. If a sender
	// is a transaction (depth == 0) use the public state to derive the address
	// and increment the nonce of the public state. If the sender is a contract
	// (depth > 0) use the private state to derive the nonce and increment the
	// nonce on the private state only.
	//
	// If the transaction went to a public contract the private and public state
	// are the same.
	var IsPrivateOnDB bool
	var creatorStateDb StateDB
	if evm.depth > 0 {
		creatorStateDb = evm.privateState
		IsPrivateOnDB = true
	} else {
		creatorStateDb = evm.publicState
	}

	if IsPrivate != IsPrivateOnDB {
		log.Debug("&*&*&*&*&*& evm.create, ErrIsPrivateDiffThenIsPrivateOnDB, ", "from", caller.Hex(), "to", address.Hex(), "gas", gas, "value", value, "evm.smiloReadOnly", evm.smiloReadOnly, "IsPrivate", IsPrivate, "IsPrivateOnDB", IsPrivateOnDB)
		IsPrivate = IsPrivateOnDB
	}

	nonce := creatorStateDb.GetNonce(caller)
	if nonce+1 < nonce {
		return nil, common.Address{}, gas, ErrNonceUintOverflow
	}
	creatorStateDb.SetNonce(caller, nonce+1)
	// We add this to the access list _before_ taking a snapshot. Even if the creation fails,
	// the access-list change should not be rolled back
	if evm.chainRules.IsBerlin {
		evm.StateDB.AddAddressToAccessList(address)
	}

	// Ensure there's no existing contract already at the designated address.
	// Account is regarded as existent if any of these three conditions is met:
	// - the nonce is non-zero
	// - the code is non-empty
	// - the storage is non-empty
	contractHash := evm.StateDB.GetCodeHash(address)
	storageRoot := evm.StateDB.GetAccountStorageRoot(address)
	if evm.StateDB.GetNonce(address) != 0 ||
		(contractHash != (common.Hash{}) && contractHash != types.EmptyCodeHash) || // non-empty code
		(storageRoot != (common.Hash{}) && storageRoot != types.EmptyRootHash) { // non-empty storage
		if evm.Config.Tracer != nil && evm.Config.Tracer.OnGasChange != nil {
			evm.Config.Tracer.OnGasChange(gas, 0, tracing.GasChangeCallFailedExecution)
		}
		return nil, common.Address{}, 0, ErrContractAddressCollision
	}
	// Create a new account on the state. It might be possible the contract code is
	// deployed to a pre-existent account with non-zero balance: CreateAccount of
	// go-smilo replaces it by an empty account which keeps the balance only, as
	// go-ethereum did before #29520 (the state roots depend on it).
	snapshot := evm.StateDB.Snapshot()
	evm.StateDB.CreateAccount(address)
	// CreateContract means that regardless of whether the account previously existed
	// in the state trie or not, it _now_ becomes created as a _contract_ account.
	// This is performed _prior_ to executing the initcode,  since the initcode
	// acts inside that account.
	evm.StateDB.CreateContract(address)

	if evm.chainRules.IsEIP158 {
		evm.StateDB.SetNonce(address, 1)
	}

	if evm.ChainConfig().IsSmilo {
		if !value.IsZero() {
			if evm.smiloReadOnly && IsPrivate {
				log.Debug("***************** EVM.Create, Transfer, ", "error", ErrReadOnlyValueTransfer, "IsPrivate", IsPrivate, "IsSmilo", evm.ChainConfig().IsSmilo, "value", value, "smiloReadOnly", evm.smiloReadOnly)
				return nil, common.Address{}, gas, ErrReadOnlyValueTransfer
			}
			//zero and (not read only or not vault) , can transfer
			evm.Context.Transfer(evm.StateDB, caller, address, value, evm.Context.BlockNumber)
			log.Trace("EVM.Create, Transfer, ", "IsPrivate", IsPrivate, "IsSmilo", evm.ChainConfig().IsSmilo, "value", value, "smiloReadOnly", evm.smiloReadOnly)
		} else {
			log.Trace("EVM.Create, Transfer, IGNORE, ", "IsPrivate", IsPrivate, "IsSmilo", evm.ChainConfig().IsSmilo, "value", value, "smiloReadOnly", evm.smiloReadOnly)
		}
	} else {
		evm.Context.Transfer(evm.StateDB, caller, address, value, evm.Context.BlockNumber)
		log.Trace("EVM.Create, Transfer, ", "IsPrivate", IsPrivate, "IsSmilo", evm.ChainConfig().IsSmilo, "value", value, "smiloReadOnly", evm.smiloReadOnly)
	}

	// Initialise a new contract and set the code that is to be used by the EVM.
	// The contract is a scoped environment for this execution context only.
	contract := NewContract(caller, address, value, gas, evm.jumpDests)

	// Explicitly set the code to a null hash to prevent caching of jump analysis
	// for the initialization code.
	contract.SetCallCode(common.Hash{}, code)

	ret, err = evm.initNewContract(contract, address, caller, IsPrivate)
	if err != nil && (evm.chainRules.IsHomestead || err != ErrCodeStoreOutOfGas) {
		evm.StateDB.RevertToSnapshot(snapshot)
		if err != ErrExecutionReverted {
			contract.UseGas(contract.Gas, evm.Config.Tracer, tracing.GasChangeCallFailedExecution)
		}
	}
	return ret, address, contract.Gas, err
}

// initNewContract runs a new contract's creation code, performs checks on the
// resulting code that is to be deployed, and consumes necessary gas.
func (evm *EVM) initNewContract(contract *Contract, address, creator common.Address, isPrivate bool) ([]byte, error) {
	ret, err := evm.Run(contract, nil, false, isPrivate)
	if err != nil {
		return ret, err
	}

	// Check whether the max code size has been exceeded, assign err if the case:
	// the limit is the one of the chain config (go-smilo).
	if evm.chainRules.IsEIP158 && len(ret) > evm.maxCodeSize(creator, address) {
		return ret, ErrMaxCodeSizeExceeded
	}

	// Reject code starting with 0xEF if EIP-3541 is enabled.
	if len(ret) >= 1 && ret[0] == 0xEF && evm.chainRules.IsEIP3541 {
		return ret, ErrInvalidCode
	}

	createDataGas := uint64(len(ret)) * params.CreateDataGas
	if !contract.UseGas(createDataGas, evm.Config.Tracer, tracing.GasChangeCallCodeStorage) {
		return ret, ErrCodeStoreOutOfGas
	}

	if len(ret) > 0 {
		evm.StateDB.SetCode(address, ret)
	}
	return ret, nil
}

// Create creates a new contract using code as deployment code.
func (evm *EVM) Create(caller common.Address, code []byte, gas uint64, value *uint256.Int, IsPrivate bool) (ret []byte, contractAddr common.Address, leftOverGas uint64, err error) {
	// Quorum
	// Get the right state in case of a dual state environment. If a sender
	// is a transaction (depth == 0) use the public state to derive the address
	// and increment the nonce of the public state. If the sender is a contract
	// (depth > 0) use the private state to derive the nonce and increment the
	// nonce on the private state only.
	//
	// If the transaction went to a public contract the private and public state
	// are the same.
	var creatorStateDb StateDB
	if evm.depth > 0 {
		creatorStateDb = evm.privateState
	} else {
		creatorStateDb = evm.publicState
	}

	// Ensure there's no existing contract already at the designated address
	nonce := creatorStateDb.GetNonce(caller)
	contractAddr = crypto.CreateAddress(caller, nonce)
	return evm.create(caller, code, gas, value, contractAddr, CREATE, IsPrivate)
}

// Create creates a new contract using code as deployment code at the specified address.
func (evm *EVM) CreateWithAddress(caller common.Address, code []byte, gas uint64, value *uint256.Int, addr common.Address, IsPrivate bool) (ret []byte, contractAddr common.Address, leftOverGas uint64, err error) {
	return evm.create(caller, code, gas, value, addr, CREATE, IsPrivate)
}

// Replace changes the code of the contract at address to what the init code `code` returns, keeping
// its storage and its balance. It is only meant for the upgrade of the Autonity contract (Autonity
// 0.10.1): the account is not created again and its nonce is not touched. Most of it is CREATE.
// The Autonity contract is public: the public state is used, and the caller is a system account.
func (evm *EVM) Replace(caller common.Address, code []byte, address common.Address) (ret []byte, createAddress common.Address, leftOverGas uint64, err error) {
	gas := uint64(math.MaxUint64)
	if evm.Config.Tracer != nil {
		evm.captureBegin(evm.depth, CREATE, caller, address, code, gas, new(big.Int))
		defer func(startGas uint64) {
			evm.captureEnd(evm.depth, startGas, leftOverGas, ret, err)
		}(gas)
	}
	// Depth check execution. Fail if we're trying to execute above the limit.
	if evm.depth > int(params.CallCreateDepth) {
		return nil, common.Address{}, gas, ErrDepth
	}

	nonce := evm.publicState.GetNonce(caller)
	if nonce+1 < nonce {
		return nil, common.Address{}, gas, ErrNonceUintOverflow
	}
	evm.publicState.SetNonce(caller, nonce+1)
	// We add this to the access list _before_ taking a snapshot. Even if the creation fails,
	// the access-list change should not be rolled back
	if evm.chainRules.IsBerlin {
		evm.StateDB.AddAddressToAccessList(address)
	}
	snapshot := evm.StateDB.Snapshot()

	// Initialise a new contract and set the code that is to be used by the EVM.
	// The contract is a scoped environment for this execution context only.
	contract := NewContract(caller, address, new(uint256.Int), gas, evm.jumpDests)
	contract.SetCallCode(common.Hash{}, code)

	ret, err = evm.Run(contract, nil, false, false)

	// Check whether the max code size has been exceeded, assign err if the case.
	maxCodeSize := evm.maxCodeSize(caller, address)
	if err == nil && evm.chainRules.IsEIP158 && len(ret) > maxCodeSize {
		err = ErrMaxCodeSizeExceeded
	}
	// Reject code starting with 0xEF if EIP-3541 is enabled.
	if err == nil && len(ret) >= 1 && ret[0] == 0xEF && evm.chainRules.IsEIP3541 {
		err = ErrInvalidCode
	}
	// if the init code ran successfully and no errors were returned calculate the gas required to
	// store the code. If the code could not be stored due to not enough gas set an error and let
	// it be handled by the error checking condition below.
	if err == nil {
		createDataGas := uint64(len(ret)) * params.CreateDataGas
		if contract.UseGas(createDataGas, evm.Config.Tracer, tracing.GasChangeCallCodeStorage) {
			evm.StateDB.SetCode(address, ret)
		} else {
			err = ErrCodeStoreOutOfGas
		}
	}
	// When an error was returned by the EVM or when setting the code above we revert to the
	// snapshot and consume any gas remaining.
	if err != nil && (evm.chainRules.IsHomestead || err != ErrCodeStoreOutOfGas) {
		evm.StateDB.RevertToSnapshot(snapshot)
		if err != ErrExecutionReverted {
			contract.UseGas(contract.Gas, evm.Config.Tracer, tracing.GasChangeCallFailedExecution)
		}
	}
	return ret, address, contract.Gas, err
}

// Create2 creates a new contract using code as deployment code.
//
// The different between Create2 with Create is Create2 uses keccak256(0xff ++ msg.sender ++ salt ++ keccak256(init_code))[12:]
// instead of the usual sender-and-nonce-hash as the address where the contract is initialized at.
func (evm *EVM) Create2(caller common.Address, code []byte, gas uint64, endowment *uint256.Int, salt *uint256.Int, IsPrivate bool) (ret []byte, contractAddr common.Address, leftOverGas uint64, err error) {
	contractAddr = crypto.CreateAddress2(caller, salt.Bytes32(), crypto.Keccak256(code))
	return evm.create(caller, code, gas, endowment, contractAddr, CREATE2, IsPrivate)
}

// resolveCode returns the code associated with the provided account. After
// Prague, it can also resolve code pointed to by a delegation designator.
func (evm *EVM) resolveCode(addr common.Address) []byte {
	return evm.resolveCodeIn(evm.StateDB, addr)
}

// resolveCodeIn is resolveCode on the given state, which is the public or the
// private one of the contract (a delegation designator only exists in the public
// state: the private state can not get one, an authorization is a public transaction).
func (evm *EVM) resolveCodeIn(db StateDB, addr common.Address) []byte {
	code := db.GetCode(addr)
	if !evm.chainRules.IsPrague {
		return code
	}
	if target, ok := types.ParseDelegation(code); ok {
		// Note we only follow one level of delegation.
		return db.GetCode(target)
	}
	return code
}

// resolveCodeHash returns the code hash associated with the provided address.
// After Prague, it can also resolve code hash of the account pointed to by a
// delegation designator. Although this is not accessible in the EVM it is used
// internally to associate jumpdest analysis to code.
func (evm *EVM) resolveCodeHash(addr common.Address) common.Hash {
	return evm.resolveCodeHashIn(evm.StateDB, addr)
}

func (evm *EVM) resolveCodeHashIn(db StateDB, addr common.Address) common.Hash {
	if evm.chainRules.IsPrague {
		code := db.GetCode(addr)
		if target, ok := types.ParseDelegation(code); ok {
			// Note we only follow one level of delegation.
			return db.GetCodeHash(target)
		}
	}
	return db.GetCodeHash(addr)
}

// ChainConfig returns the environment's chain configuration
func (evm *EVM) ChainConfig() *params.ChainConfig { return evm.chainConfig }

// Quorum functions for dual state
func getPrivateOrPublicStateDB(env *EVM, addr common.Address) (IsPrivate bool, thisState StateDB) {
	// priv: (a) -> (b)  (private)
	// pub:   a  -> [b]  (private -> public)
	// priv: (a) ->  b   (public)
	thisState = env.StateDB

	if env.PrivateState().Exist(addr) {
		IsPrivate = true
		thisState = env.PrivateState()
	} else if env.PublicState().Exist(addr) {
		thisState = env.PublicState()
	}

	return IsPrivate, thisState
}

func (env *EVM) PublicState() PublicState   { return env.publicState }
func (env *EVM) PrivateState() PrivateState { return env.privateState }
func (env *EVM) Push(statedb StateDB) {
	// Quorum : the read only depth to be set up only once for the entire
	// op code execution. This will be set first time transition from
	// private state to public state happens
	// statedb will be the state of the contract being called.
	// if a private contract is calling a public contract make it readonly.
	if !env.smiloReadOnly && env.privateState != statedb {
		env.smiloReadOnly = true
		env.readOnlyDepth = env.currentStateDepth
	}

	if castedStateDb, ok := statedb.(*state.StateDB); ok {
		env.states[env.currentStateDepth] = castedStateDb
		env.currentStateDepth++
	}

	env.StateDB = statedb
}
func (env *EVM) Pop() {
	env.currentStateDepth--
	if env.smiloReadOnly && env.currentStateDepth == env.readOnlyDepth {
		env.smiloReadOnly = false
	}
	env.StateDB = env.states[env.currentStateDepth-1]
}

func (env *EVM) Depth() int { return env.depth }

// We only need to revert the current state because when we call from private
// public state it's read only, there wouldn't be anything to reset.
// (A)->(B)->C->(B): A failure in (B) wouldn't need to reset C, as C was flagged
// read only.
func (self *EVM) RevertToSnapshot(snapshot int) {
	self.StateDB.RevertToSnapshot(snapshot)
}

func (evm *EVM) captureBegin(depth int, typ OpCode, from common.Address, to common.Address, input []byte, startGas uint64, value *big.Int) {
	tracer := evm.Config.Tracer
	if tracer.OnEnter != nil {
		tracer.OnEnter(depth, byte(typ), from, to, input, startGas, value)
	}
	if tracer.OnGasChange != nil {
		tracer.OnGasChange(0, startGas, tracing.GasChangeCallInitialBalance)
	}
}

func (evm *EVM) captureEnd(depth int, startGas uint64, leftOverGas uint64, ret []byte, err error) {
	tracer := evm.Config.Tracer
	if leftOverGas != 0 && tracer.OnGasChange != nil {
		tracer.OnGasChange(leftOverGas, 0, tracing.GasChangeCallLeftOverReturned)
	}
	var reverted bool
	if err != nil {
		reverted = true
	}
	if !evm.chainRules.IsHomestead && errors.Is(err, ErrCodeStoreOutOfGas) {
		reverted = false
	}
	if tracer.OnExit != nil {
		tracer.OnExit(depth, ret, startGas-leftOverGas, VMErrorFromErr(err), reverted)
	}
}

// GetVMContext provides context about the block being executed as well as state
// to the tracers.
//
// go-smilo: the state of the context is a view of the dual state of the EVM, see tracerState.
func (evm *EVM) GetVMContext() *tracing.VMContext {
	return &tracing.VMContext{
		Coinbase:    evm.Context.Coinbase,
		BlockNumber: evm.Context.BlockNumber,
		Time:        evm.Context.BlockTime(),
		Random:      evm.Context.Random,
		GasPrice:    evm.TxContext.GasPrice,
		StateDB:     tracerState{evm},
	}
}

// tracerState is the tracing.StateDB the tracers get. The EVM of go-smilo runs on two states, the
// public one and the private one of Quorum, and it takes the state of an address the way a call
// does (getPrivateOrPublicStateDB): the private state when the account exists there, the public
// state otherwise. The tracers see what the EVM sees, and not only the state which happens to be
// selected on the stack at the time of the hook (EVM.Push and EVM.Pop), which is the private state
// at the start of a transaction. A public transaction has one state: both are the same.
type tracerState struct{ evm *EVM }

func (t tracerState) stateOf(addr common.Address) StateDB {
	_, db := getPrivateOrPublicStateDB(t.evm, addr)
	return db
}

func (t tracerState) GetBalance(a common.Address) *uint256.Int { return t.stateOf(a).GetBalance(a) }
func (t tracerState) GetNonce(a common.Address) uint64         { return t.stateOf(a).GetNonce(a) }
func (t tracerState) GetCode(a common.Address) []byte          { return t.stateOf(a).GetCode(a) }
func (t tracerState) GetCodeHash(a common.Address) common.Hash { return t.stateOf(a).GetCodeHash(a) }
func (t tracerState) GetState(a common.Address, k common.Hash) common.Hash {
	return t.stateOf(a).GetState(a, k)
}
func (t tracerState) GetTransientState(a common.Address, k common.Hash) common.Hash {
	return t.stateOf(a).GetTransientState(a, k)
}
func (t tracerState) Exist(a common.Address) bool { return t.stateOf(a).Exist(a) }
func (t tracerState) GetRefund() uint64           { return t.evm.StateDB.GetRefund() }
