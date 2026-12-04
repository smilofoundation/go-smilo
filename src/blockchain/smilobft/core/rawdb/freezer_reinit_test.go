package rawdb

import (
	"io/ioutil"
	"math/big"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// A node whose key-value store is empty rebuilds its indexes from the freezer.
// go-ethereum 1.9.8 broke this when it started to compare hashes of headers
// read from the freezer.
func TestInitDatabaseFromFreezer(t *testing.T) {
	frdir, err := ioutil.TempDir("", "freezer")
	require.NoError(t, err)
	defer os.RemoveAll(frdir)

	db, err := NewDatabaseWithFreezer(NewMemoryDatabase(), frdir, "", false)
	require.NoError(t, err)
	defer db.Close()

	var blocks []*types.Block
	for i := int64(0); i < 5; i++ {
		block := types.NewBlockWithHeader(&types.Header{
			Number:      big.NewInt(i),
			Extra:       []byte("test block"),
			UncleHash:   types.EmptyUncleHash,
			TxHash:      types.EmptyRootHash,
			ReceiptHash: types.EmptyRootHash,
		})
		WriteAncientBlocks(db, []*types.Block{block}, []types.Receipts{nil}, big.NewInt(100+i))
		blocks = append(blocks, block)
	}

	InitDatabaseFromFreezer(db)

	last := blocks[len(blocks)-1]
	assert.Equal(t, last.Hash(), ReadHeadHeaderHash(db))
	assert.Equal(t, last.Hash(), ReadHeadFastBlockHash(db))
	for _, block := range blocks {
		number := ReadHeaderNumber(db, block.Hash())
		require.NotNil(t, number, "no number for block %d", block.NumberU64())
		assert.Equal(t, block.NumberU64(), *number)
	}
}
