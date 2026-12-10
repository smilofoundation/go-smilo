// Copyright 2021 The go-ethereum Authors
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

package logger

import (
	"encoding/json"
	"errors"
	"math/big"
	"reflect"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/core/vm/runtime"
	"go-smilo/src/blockchain/smilobft/params"
)

type dummyStatedb struct {
	state.StateDB
}

func (*dummyStatedb) GetRefund() uint64                                       { return 1337 }
func (*dummyStatedb) GetState(_ common.Address, _ common.Hash) common.Hash    { return common.Hash{} }
func (*dummyStatedb) SetState(_ common.Address, _ common.Hash, _ common.Hash) {}

// Exist is asked by go-smilo's opcodes, which pick the public or the private state of an account.
func (*dummyStatedb) Exist(common.Address) bool { return false }

func (*dummyStatedb) GetStateAndCommittedState(common.Address, common.Hash) (common.Hash, common.Hash) {
	return common.Hash{}, common.Hash{}
}

func TestStoreCapture(t *testing.T) {
	var (
		db       = &dummyStatedb{}
		logger   = NewStructLogger(nil)
		env      = vm.NewEVM(vm.BlockContext{}, vm.TxContext{}, db, db, params.TestChainConfig, vm.Config{Tracer: logger.Hooks()})
		contract = vm.NewContract(common.Address{}, common.Address{}, new(uint256.Int), 100000, nil)
	)
	contract.Code = []byte{byte(vm.PUSH1), 0x1, byte(vm.PUSH1), 0x0, byte(vm.SSTORE)}
	var index common.Hash
	logger.OnTxStart(env.GetVMContext(), nil, common.Address{})
	_, err := env.Run(contract, []byte{}, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(logger.storage[contract.Address()]) == 0 {
		t.Fatalf("expected exactly 1 changed value on address %x, got %d", contract.Address(),
			len(logger.storage[contract.Address()]))
	}
	exp := common.BigToHash(big.NewInt(1))
	if logger.storage[contract.Address()][index] != exp {
		t.Errorf("expected %x, got %x", exp, logger.storage[contract.Address()][index])
	}
}

// Tests that blank fields don't appear in logs when JSON marshalled, to reduce
// logs bloat and confusion. See https://github.com/ethereum/go-ethereum/issues/24487
func TestStructLogMarshalingOmitEmpty(t *testing.T) {
	tests := []struct {
		name string
		log  *StructLog
		want string
	}{
		{"empty err and no fields", &StructLog{},
			`{"pc":0,"op":0,"gas":"0x0","gasCost":"0x0","memSize":0,"stack":null,"depth":0,"refund":0,"opName":"STOP"}`},
		{"with err", &StructLog{Err: errors.New("this failed")},
			`{"pc":0,"op":0,"gas":"0x0","gasCost":"0x0","memSize":0,"stack":null,"depth":0,"refund":0,"opName":"STOP","error":"this failed"}`},
		{"with mem", &StructLog{Memory: make([]byte, 2), MemorySize: 2},
			`{"pc":0,"op":0,"gas":"0x0","gasCost":"0x0","memory":"0x0000","memSize":2,"stack":null,"depth":0,"refund":0,"opName":"STOP"}`},
		{"with 0-size mem", &StructLog{Memory: make([]byte, 0)},
			`{"pc":0,"op":0,"gas":"0x0","gasCost":"0x0","memSize":0,"stack":null,"depth":0,"refund":0,"opName":"STOP"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			blob, err := json.Marshal(tt.log)
			if err != nil {
				t.Fatal(err)
			}
			if have, want := string(blob), tt.want; have != want {
				t.Fatalf("mismatched results\n\thave: %v\n\twant: %v", have, want)
			}
		})
	}
}

// A system call (the call of the history storage contract at the start of a block of the Prague fork, for example)
// is not in the logs of the transaction which follows.
func TestStructLoggerSkipsSystemCalls(t *testing.T) {
	var (
		db       = &dummyStatedb{}
		logger   = NewStructLogger(nil)
		hooks    = logger.Hooks()
		env      = vm.NewEVM(vm.BlockContext{}, vm.TxContext{}, db, db, params.TestChainConfig, vm.Config{Tracer: hooks})
		contract = vm.NewContract(common.Address{}, common.Address{}, new(uint256.Int), 100000, nil)
	)
	contract.Code = []byte{byte(vm.PUSH1), 0x1, byte(vm.PUSH1), 0x0, byte(vm.SSTORE)}
	if hooks.OnSystemCallStartV2 == nil || hooks.OnSystemCallEnd == nil {
		t.Fatal("the logger has no hooks for the system calls")
	}
	logger.OnTxStart(env.GetVMContext(), nil, common.Address{})
	hooks.OnSystemCallStartV2(env.GetVMContext())
	if _, err := env.Run(contract, []byte{}, false, false); err != nil {
		t.Fatal(err)
	}
	hooks.OnSystemCallEnd()
	if len(logger.StructLogs()) != 0 {
		t.Fatalf("the logger recorded a system call: %d logs", len(logger.StructLogs()))
	}
	if _, err := env.Run(contract, []byte{}, false, false); err != nil {
		t.Fatal(err)
	}
	if len(logger.StructLogs()) == 0 {
		t.Fatal("the logger does not record after the system call")
	}
}

// Tests that a halted SSTORE records no storage on its step and that the
// attempted value does not enter the storage snapshot of later steps.
func TestHaltedStoreCapture(t *testing.T) {
	var (
		logger = NewStructLogger(nil)
		addr   = common.HexToAddress("0xc0de")
		code   = []byte{
			// With calldata, attempt the SSTORE (inside the call, which has less gas than the SSTORE sentry).
			byte(vm.CALLDATASIZE), byte(vm.PUSH1), 0x17, byte(vm.JUMPI),
			// Without calldata, STATICCALL self with one byte of calldata and 2048 gas, then SLOAD another slot.
			byte(vm.PUSH1), 0x0, byte(vm.PUSH1), 0x0, byte(vm.PUSH1), 0x1, byte(vm.PUSH1), 0x0,
			byte(vm.ADDRESS), byte(vm.PUSH2), 0x08, 0x00, byte(vm.STATICCALL), byte(vm.POP),
			byte(vm.PUSH1), 0x1, byte(vm.SLOAD), byte(vm.POP), byte(vm.STOP),
			byte(vm.JUMPDEST), byte(vm.PUSH1), 0x1, byte(vm.PUSH1), 0x0, byte(vm.SSTORE), byte(vm.STOP),
		}
		statedb, _ = state.New(types.EmptyRootHash, state.NewDatabaseForTesting())
	)
	statedb.SetCode(addr, code)
	_, _, err := runtime.Call(addr, nil, &runtime.Config{
		State:     statedb,
		GasLimit:  1000000,
		EVMConfig: vm.Config{Tracer: logger.Hooks()},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	var sstore, sload *StructLog
	for i := range logger.logs {
		switch logger.logs[i].Op {
		case vm.SSTORE:
			sstore = &logger.logs[i]
		case vm.SLOAD:
			sload = &logger.logs[i]
		}
	}
	if sstore == nil || sload == nil {
		t.Fatalf("missing SSTORE or SLOAD step: %v", logger.logs)
	}
	if sstore.Err == nil {
		t.Fatalf("expected SSTORE to halt, got %v", logger.logs)
	}
	if sstore.Storage != nil {
		t.Errorf("halted SSTORE must not record storage, got %v", sstore.Storage)
	}
	want := Storage{common.BigToHash(common.Big1): {}}
	if !reflect.DeepEqual(Storage(sload.Storage), want) {
		t.Errorf("SLOAD storage mismatch\n\thave: %v\n\twant: %v", sload.Storage, want)
	}
}
