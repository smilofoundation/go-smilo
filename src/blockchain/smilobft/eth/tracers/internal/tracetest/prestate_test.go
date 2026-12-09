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

package tracetest

import (
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"math/big"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"go-smilo/src/blockchain/smilobft/consensus/misc/eip4844"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/eth/tracers"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/tests"
)

// go-ethereum 1.10.16 (#24268) registers a native Go prestate tracer as `prestateTracer`. go-smilo does not take
// it: on 3 of the 12 transactions of the call tracer's test data (innerInstafail, selfdestruct,
// innerThrowOuterRevert) its result differs from the JavaScript tracer's (the sender's balance where the gas
// price is not 0, the beneficiary of a self destruct, ...), and upstream has no test of it in this release.
// `prestateTracer` is the JavaScript tracer, as it was, and `prestateTracerLegacy` is the same.
func TestPrestateTracerIsStillTheJavaScriptOne(t *testing.T) {
	have, err := tracers.DefaultDirectory.New("prestateTracer", new(tracers.Context), nil, params.MainnetChainConfig)
	if err != nil {
		t.Fatalf("prestateTracer: %v", err)
	}
	want, err := tracers.DefaultDirectory.New("prestateTracerLegacy", new(tracers.Context), nil, params.MainnetChainConfig)
	if err != nil {
		t.Fatalf("prestateTracerLegacy: %v", err)
	}
	if fmt.Sprintf("%T", have) != fmt.Sprintf("%T", want) {
		t.Fatalf("prestateTracer is a %T, want a %T (the JavaScript tracer)", have, want)
	}
	files, err := ioutil.ReadDir(filepath.Join("testdata", "call_tracer"))
	if err != nil {
		t.Fatalf("failed to retrieve tracer test suite: %v", err)
	}
	ran := 0
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		file := file
		ran++
		t.Run(camel(strings.TrimSuffix(file.Name(), ".json")), func(t *testing.T) {
			t.Parallel()

			var (
				test = new(callTracerTest)
				tx   = new(types.Transaction)
			)
			blob, err := ioutil.ReadFile(filepath.Join("testdata", "call_tracer", file.Name()))
			if err != nil {
				t.Fatalf("failed to read testcase: %v", err)
			}
			if err := json.Unmarshal(blob, test); err != nil {
				t.Fatalf("failed to parse testcase: %v", err)
			}
			if err := tx.UnmarshalBinary(common.FromHex(test.Input)); err != nil {
				t.Fatalf("failed to parse testcase input: %v", err)
			}
			run := func(name string) json.RawMessage {
				var (
					signer    = types.MakeSigner(test.Genesis.Config, new(big.Int).SetUint64(uint64(test.Context.Number)), uint64(test.Context.Time))
					origin, _ = signer.Sender(tx)
					txContext = vm.TxContext{Origin: origin, GasPrice: tx.GasPrice()}
					context   = vm.BlockContext{
						CanTransfer: core.CanTransfer,
						Transfer:    core.Transfer,
						Coinbase:    test.Context.Miner,
						BlockNumber: new(big.Int).SetUint64(uint64(test.Context.Number)),
						Time:        new(big.Int).SetUint64(uint64(test.Context.Time)),
						Difficulty:  (*big.Int)(test.Context.Difficulty),
						GasLimit:    uint64(test.Context.GasLimit),
						BaseFee:     test.Genesis.BaseFee,
					}
					triedb, _, statedb = tests.MakePreState(rawdb.NewMemoryDatabase(), test.Genesis.Alloc, false, rawdb.HashScheme)
				)
				defer triedb.Close()
				// gas is paid with SmiloPay, as in the call tracer test
				statedb.SetBalance(origin, statedb.GetBalance(origin), context.BlockNumber, tracing.BalanceChangeUnspecified)
				statedb.SetSmiloPay(origin, new(big.Int).Exp(big.NewInt(2), big.NewInt(128), nil))

				if test.Genesis.ExcessBlobGas != nil && test.Genesis.BlobGasUsed != nil {
					header := &types.Header{Number: test.Genesis.Config.LondonBlock, Time: *test.Genesis.Config.CancunTime,
						ExcessBlobGas: test.Genesis.ExcessBlobGas, BlobGasUsed: test.Genesis.BlobGasUsed}
					excess := eip4844.CalcExcessBlobGas(test.Genesis.Config, header, test.Genesis.Timestamp)
					header.ExcessBlobGas = &excess
					context.BlobBaseFee = eip4844.CalcBlobFee(test.Genesis.Config, header)
				}

				tracer, err := tracers.DefaultDirectory.New(name, new(tracers.Context), nil, test.Genesis.Config)
				if err != nil {
					t.Fatalf("failed to create %s: %v", name, err)
				}
				evm := vm.NewEVM(context, txContext, statedb, statedb, test.Genesis.Config, vm.Config{Tracer: tracer.Hooks})
				statedb.SetLogger(tracer.Hooks)
				msg, err := core.TransactionToMessage(tx, signer, context.BaseFee)
				if err != nil {
					t.Fatalf("failed to prepare transaction for tracing: %v", err)
				}
				st := core.NewStateTransition(evm, msg, new(core.GasPool).AddGas(tx.Gas()))
				tracer.OnTxStart(evm.GetVMContext(), tx, msg.From)
				vmRet, err := st.TransitionDb()
				if err != nil {
					t.Fatalf("failed to execute transaction: %v", err)
				}
				tracer.OnTxEnd(&types.Receipt{GasUsed: vmRet.UsedGas}, nil)
				res, err := tracer.GetResult()
				if err != nil {
					t.Fatalf("%s: failed to retrieve trace result: %v", name, err)
				}
				return res
			}
			native, legacy := run("prestateTracer"), run("prestateTracerLegacy")

			var n, l map[string]interface{}
			if err := json.Unmarshal(native, &n); err != nil {
				t.Fatalf("native result is not a JSON object: %v (%s)", err, native)
			}
			if err := json.Unmarshal(legacy, &l); err != nil {
				t.Fatalf("legacy result is not a JSON object: %v (%s)", err, legacy)
			}
			if len(n) == 0 {
				t.Fatalf("native prestate is empty")
			}
			if !reflect.DeepEqual(n, l) {
				t.Fatalf("prestate mismatch:\nnative %s\nlegacy %s", native, legacy)
			}
		})
	}
	if ran == 0 {
		t.Fatal("no test data found")
	}
}
