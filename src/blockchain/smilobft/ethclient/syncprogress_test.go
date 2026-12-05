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

package ethclient

import (
	"context"
	"testing"

	"github.com/ethereum/go-ethereum/common/hexutil"

	"go-smilo/src/blockchain/smilobft/rpc"
)

// syncingService answers eth_syncing the way a node does: the numbers are hex strings.
type syncingService struct{ answer interface{} }

func (s *syncingService) Syncing() (interface{}, error) { return s.answer, nil }

// go-ethereum 1.10.15 (#24199): the client decodes the hex numbers of eth_syncing, which
// `json.Unmarshal` into the plain `SyncProgress` could not.
func TestSyncProgressDecodesTheAnswerOfANode(t *testing.T) {
	service := &syncingService{}
	server := rpc.NewServer()
	if err := server.RegisterName("eth", service); err != nil {
		t.Fatal(err)
	}
	defer server.Stop()
	client := NewClient(rpc.DialInProc(server))
	defer client.Close()

	// A node which is not syncing says false.
	service.answer = false
	if progress, err := client.SyncProgress(context.Background()); err != nil || progress != nil {
		t.Fatalf("not syncing: have %v, %v; want nil, nil", progress, err)
	}
	// A node which is syncing by snap sync.
	service.answer = map[string]interface{}{
		"startingBlock":       hexutil.Uint64(10),
		"currentBlock":        hexutil.Uint64(20),
		"highestBlock":        hexutil.Uint64(30),
		"syncedAccounts":      hexutil.Uint64(1),
		"syncedAccountBytes":  hexutil.Uint64(2),
		"syncedBytecodes":     hexutil.Uint64(3),
		"syncedBytecodeBytes": hexutil.Uint64(4),
		"syncedStorage":       hexutil.Uint64(5),
		"syncedStorageBytes":  hexutil.Uint64(6),
		"healedTrienodes":     hexutil.Uint64(7),
		"healedTrienodeBytes": hexutil.Uint64(8),
		"healedBytecodes":     hexutil.Uint64(9),
		"healedBytecodeBytes": hexutil.Uint64(10),
		"healingTrienodes":    hexutil.Uint64(11),
		"healingBytecode":     hexutil.Uint64(12),
		"pulledStates":        hexutil.Uint64(13),
		"knownStates":         hexutil.Uint64(14),
	}
	progress, err := client.SyncProgress(context.Background())
	if err != nil {
		t.Fatalf("syncing: %v", err)
	}
	if progress == nil {
		t.Fatal("syncing: no progress")
	}
	have := []uint64{
		progress.StartingBlock, progress.CurrentBlock, progress.HighestBlock,
		progress.SyncedAccounts, progress.SyncedAccountBytes, progress.SyncedBytecodes, progress.SyncedBytecodeBytes,
		progress.SyncedStorage, progress.SyncedStorageBytes, progress.HealedTrienodes, progress.HealedTrienodeBytes,
		progress.HealedBytecodes, progress.HealedBytecodeBytes, progress.HealingTrienodes, progress.HealingBytecode,
		progress.PulledStates, progress.KnownStates,
	}
	want := []uint64{10, 20, 30, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14}
	for i := range want {
		if have[i] != want[i] {
			t.Errorf("field %d: have %d, want %d (all: %v)", i, have[i], want[i], have)
		}
	}
}
