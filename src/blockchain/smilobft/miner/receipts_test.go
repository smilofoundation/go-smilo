package miner

import (
	"testing"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// The receipts of the pending block are handed out to the RPC while the worker goes on: they are
// a copy.
func TestCopyReceiptsIsDeep(t *testing.T) {
	original := []*types.Receipt{{CumulativeGasUsed: 21000}, {CumulativeGasUsed: 42000}}
	copied := copyReceipts(original)
	if len(copied) != 2 || copied[1].CumulativeGasUsed != 42000 {
		t.Fatalf("copy differs: %v", copied)
	}
	copied[0].CumulativeGasUsed = 1
	if original[0].CumulativeGasUsed != 21000 {
		t.Fatal("changing the copy changed the original")
	}
	if copyReceipts(nil) == nil || len(copyReceipts(nil)) != 0 {
		t.Fatal("a copy of no receipts is an empty slice")
	}
}
