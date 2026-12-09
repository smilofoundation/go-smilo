// Copyright 2020 The go-smilo Authors
// This file is part of the go-smilo library.
//
// The go-smilo library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-smilo library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-smilo library. If not, see <http://www.gnu.org/licenses/>.

package vm

import (
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"bytes"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/params"
)

// A contract which lives in the private state must be read and written there by
// the opcodes which touch an account, whatever the public state holds. The
// opcodes are written against the stack of go-ethereum, and each one carries
// this selection of the state on top: a merge which takes go-ethereum's
// version of one of them reads the public state and the nodes of a private
// transaction disagree.
type privateWorld struct {
	evm      *EVM
	public   *state.StateDB
	private  *state.StateDB
	contract common.Address
	code     []byte
	slot     common.Hash
	value    common.Hash
}

func newPrivateWorld(t *testing.T) *privateWorld {
	t.Helper()
	newDB := func() *state.StateDB {
		db, err := state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	w := &privateWorld{
		public:   newDB(),
		private:  newDB(),
		contract: common.HexToAddress("0xc0de000000000000000000000000000000000001"),
		code:     []byte{0x60, 0x01, 0x60, 0x02, 0x01},
		slot:     common.BigToHash(big.NewInt(7)),
		value:    common.BigToHash(big.NewInt(0xabcdef)),
	}
	// the contract exists in the private state only
	w.private.CreateAccount(w.contract)
	w.private.SetCode(w.contract, w.code)
	w.private.AddBalance(w.contract, uint256.NewInt(5), big.NewInt(1), tracing.BalanceChangeUnspecified)
	w.private.SetState(w.contract, w.slot, w.value)

	ctx := BlockContext{
		CanTransfer: func(StateDB, common.Address, *uint256.Int) bool { return true },
		Transfer:    func(StateDB, common.Address, common.Address, *uint256.Int, *big.Int) {},
		BlockNumber: big.NewInt(1),
	}
	w.evm = NewEVM(ctx, TxContext{}, w.public, w.private, params.TestChainConfig, Config{})
	// The code which runs is public, as when a private contract delegates a call to
	// a library which is public: the state the EVM works on is the public one, and
	// the contract the opcodes act on lives in the private one.
	w.evm.Push(w.public)
	// Push makes the EVM read only, as it is when a private contract calls a public one. The
	// opcodes refuse to write then (TestOpcodesRefuseToWriteInReadOnlyMode): these tests run
	// them for what they do to the state, so the mode is lifted here.
	w.evm.smiloReadOnly = false
	return w
}

// run executes one opcode function with the given stack, deepest item first, and
// returns the scope to read the result from.
func (w *privateWorld) run(t *testing.T, op executionFunc, stack ...*uint256.Int) *ScopeContext {
	t.Helper()
	in := NewEVMInterpreter(w.evm, w.evm.Config)
	cc := &ScopeContext{
		Memory:   NewMemory(),
		Stack:    newstack(),
		Contract: NewContract(AccountRef(common.Address{}), AccountRef(w.contract), new(uint256.Int), 100000),
	}
	for _, item := range stack {
		cc.Stack.push(item)
	}
	pc := uint64(0)
	// errStopToken is how an opcode (STOP, SELFDESTRUCT) says that the contract ends.
	if _, err := op(&pc, in, cc, false); err != nil && err != errStopToken {
		t.Fatal(err)
	}
	return cc
}

func addressItem(addr common.Address) *uint256.Int {
	return new(uint256.Int).SetBytes(addr.Bytes())
}

func TestPrivateContractBalance(t *testing.T) {
	w := newPrivateWorld(t)
	cc := w.run(t, opBalance, addressItem(w.contract))
	if got := cc.Stack.pop(); got.Uint64() != 5 {
		t.Fatalf("balance of a private contract: have %d, want 5", got.Uint64())
	}
}

func TestPrivateContractCodeSize(t *testing.T) {
	w := newPrivateWorld(t)
	cc := w.run(t, opExtCodeSize, addressItem(w.contract))
	if got := cc.Stack.pop(); got.Uint64() != uint64(len(w.code)) {
		t.Fatalf("code size of a private contract: have %d, want %d", got.Uint64(), len(w.code))
	}
}

func TestPrivateContractCodeCopy(t *testing.T) {
	w := newPrivateWorld(t)
	in := NewEVMInterpreter(w.evm, w.evm.Config)
	cc := &ScopeContext{
		Memory:   NewMemory(),
		Stack:    newstack(),
		Contract: NewContract(AccountRef(common.Address{}), AccountRef(common.Address{}), new(uint256.Int), 100000),
	}
	cc.Memory.Resize(32)
	// length, code offset, memory offset, address
	cc.Stack.push(uint256.NewInt(uint64(len(w.code))))
	cc.Stack.push(uint256.NewInt(0))
	cc.Stack.push(uint256.NewInt(0))
	cc.Stack.push(addressItem(w.contract))
	pc := uint64(0)
	if _, err := opExtCodeCopy(&pc, in, cc, false); err != nil {
		t.Fatal(err)
	}
	if got := cc.Memory.GetCopy(0, uint64(len(w.code))); !bytes.Equal(got, w.code) {
		t.Fatalf("code copied from a private contract: have %x, want %x", got, w.code)
	}
}

func TestPrivateContractStorageRead(t *testing.T) {
	w := newPrivateWorld(t)
	cc := w.run(t, opSload, new(uint256.Int).SetBytes(w.slot.Bytes()))
	got := cc.Stack.pop()
	if common.Hash(got.Bytes32()) != w.value {
		t.Fatalf("storage of a private contract: have %x, want %x", got.Bytes32(), w.value)
	}
}

func TestPrivateContractStorageWrite(t *testing.T) {
	w := newPrivateWorld(t)
	newSlot := common.BigToHash(big.NewInt(9))
	newValue := common.BigToHash(big.NewInt(0x1234))
	// value, then key on top
	w.run(t, opSstore, new(uint256.Int).SetBytes(newValue.Bytes()), new(uint256.Int).SetBytes(newSlot.Bytes()))

	if got := w.private.GetState(w.contract, newSlot); got != newValue {
		t.Errorf("private state after a write: have %x, want %x", got, newValue)
	}
	if got := w.public.GetState(w.contract, newSlot); got != (common.Hash{}) {
		t.Errorf("public state after a private write: have %x, want zero", got)
	}
}

func TestPrivateContractSelfdestruct(t *testing.T) {
	w := newPrivateWorld(t)
	beneficiary := common.HexToAddress("0xbe00000000000000000000000000000000000002")
	w.run(t, opSelfdestruct, addressItem(beneficiary))

	if !w.private.HasSelfDestructed(w.contract) {
		t.Error("a private contract which self destructs is still there in the private state")
	}
	if got := w.private.GetBalance(beneficiary); got.Cmp(uint256.NewInt(5)) != 0 {
		t.Errorf("beneficiary balance in the private state: have %v, want 5", got)
	}
	if w.public.Exist(w.contract) || w.public.Exist(beneficiary) {
		t.Error("the public state was touched by a private self destruct")
	}
}

// isPrivate says whether the contract at addr lives in the private state.
func (w *privateWorld) isPrivate(addr common.Address) bool {
	return w.private.Exist(addr) && !w.public.Exist(addr)
}
