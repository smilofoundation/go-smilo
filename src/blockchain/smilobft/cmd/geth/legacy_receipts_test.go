package main

import (
	"math/big"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// An ancient store whose blocks have no receipts has no receipts in an old format: a node whose frozen blocks are all
// empty (an engine with finality freezes them at once) has to start again.
func TestEmptyReceiptsAreNotLegacy(t *testing.T) {
	db, err := rawdb.NewDatabaseWithFreezer(rawdb.NewMemoryDatabase(), t.TempDir(), "", false)
	require.NoError(t, err)
	defer db.Close()

	legacy, _, err := dbHasLegacyReceipts(db, 0)
	require.NoError(t, err)
	assert.False(t, legacy, "nothing is frozen")

	var (
		blocks   []*types.Block
		receipts []types.Receipts
	)
	for number := int64(0); number < 3; number++ {
		blocks = append(blocks, types.NewBlockWithHeader(&types.Header{Number: big.NewInt(number), Difficulty: big.NewInt(1)}))
		receipts = append(receipts, types.Receipts{})
	}
	_, err = rawdb.WriteAncientBlocks(db, blocks, receipts, big.NewInt(1))
	require.NoError(t, err)

	legacy, _, err = dbHasLegacyReceipts(db, 0)
	require.NoError(t, err)
	assert.False(t, legacy, "all frozen blocks are empty")
}
