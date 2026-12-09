// Copyright 2021 The go-smilo Authors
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
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/params"
)

// When a private contract calls a public one, the public one may not change anything
// (EVM.smiloReadOnly). go-ethereum 1.10.14 moved the checks of the opcodes which write
// from the interpreter loop into the opcodes (`readOnly` of a static call), so the
// opcodes of go-smilo carry this one too: a merge which takes upstream's opcode drops it
// without a compile error, and a public contract could write on behalf of a private one.
//
// Each program ends with a writing opcode: SSTORE, LOG0, SELFDESTRUCT, CREATE.
var smiloWritingPrograms = map[string][]byte{
	"SSTORE":       {byte(PUSH1), 0x01, byte(PUSH1), 0x00, byte(SSTORE)},
	"LOG0":         {byte(PUSH1), 0x00, byte(PUSH1), 0x00, byte(LOG0)},
	"SELFDESTRUCT": {byte(PUSH1), 0x00, byte(SELFDESTRUCT)},
	"CREATE":       {byte(PUSH1), 0x00, byte(PUSH1), 0x00, byte(PUSH1), 0x00, byte(CREATE)},
}

func runSmiloProgram(t *testing.T, code []byte, config Config, smiloReadOnly, staticCall bool) error {
	t.Helper()
	newDB := func() *state.StateDB {
		db, err := state.New(common.Hash{}, state.NewDatabase(rawdb.NewMemoryDatabase()), nil)
		if err != nil {
			t.Fatal(err)
		}
		return db
	}
	public, private := newDB(), newDB()
	addr := common.HexToAddress("0xc0de000000000000000000000000000000000002")
	public.CreateAccount(addr)
	public.SetCode(addr, code)
	ctx := BlockContext{
		CanTransfer: func(StateDB, common.Address, *uint256.Int) bool { return true },
		Transfer:    func(StateDB, common.Address, common.Address, *uint256.Int, *big.Int) {},
		BlockNumber: big.NewInt(1),
	}
	evm := NewEVM(ctx, TxContext{}, public, private, params.TestChainConfig, config)
	evm.smiloReadOnly = smiloReadOnly

	contract := NewContract(AccountRef(common.Address{}), AccountRef(addr), new(uint256.Int), 1000000)
	contract.Code = code
	_, err := evm.Interpreter().Run(contract, nil, staticCall, false)
	return err
}

func TestOpcodesRefuseToWriteInReadOnlyMode(t *testing.T) {
	for name, code := range smiloWritingPrograms {
		err := runSmiloProgram(t, code, Config{}, true, false)
		if !errors.Is(err, errSmiloReadOnly) {
			t.Errorf("%s in smilo read only mode: have %v, want %v", name, err, errSmiloReadOnly)
		}
	}
}

// The read only mode does not stop a gas estimate: the estimate runs the code of a private
// transaction against the public state as it is, and has to find the gas of the writes.
func TestOpcodesWriteInReadOnlyModeWhenEstimatingGas(t *testing.T) {
	for name, code := range smiloWritingPrograms {
		err := runSmiloProgram(t, code, Config{EstimateGas: true}, true, false)
		if errors.Is(err, errSmiloReadOnly) || errors.Is(err, ErrWriteProtection) {
			t.Errorf("%s when estimating gas: have %v", name, err)
		}
	}
}

// Outside of the mode, the writes run (nothing else about the programs fails) and a static
// call keeps go-ethereum's error.
func TestOpcodesWriteOutsideOfReadOnlyMode(t *testing.T) {
	for name, code := range smiloWritingPrograms {
		if err := runSmiloProgram(t, code, Config{}, false, false); errors.Is(err, errSmiloReadOnly) || errors.Is(err, ErrWriteProtection) {
			t.Errorf("%s outside of read only mode: have %v", name, err)
		}
		if err := runSmiloProgram(t, code, Config{}, false, true); !errors.Is(err, ErrWriteProtection) {
			t.Errorf("%s in a static call: have %v, want %v", name, err, ErrWriteProtection)
		}
	}
}
