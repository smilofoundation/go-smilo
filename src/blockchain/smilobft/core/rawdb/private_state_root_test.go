package rawdb

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// The private root of a block is its own, the one of its public root is what a database written before has (#295).
func TestPrivateStateRootOfBlock(t *testing.T) {
	db := NewMemoryDatabase()
	hashA, hashB, publicRoot := common.Hash{1}, common.Hash{2}, common.Hash{9}
	rootA, rootB := common.Hash{0xa}, common.Hash{0xb}

	assert.Equal(t, types.EmptyRootHash, GetPrivateStateRoot(db, publicRoot), "no entry: no private state")
	assert.Equal(t, types.EmptyRootHash, GetPrivateStateRootOfBlock(db, hashA, publicRoot))
	assert.False(t, HasPrivateStateRootOfBlock(db, hashA))

	// a database written before: by the public root only
	require.NoError(t, WritePrivateStateRoot(db, publicRoot, rootA))
	assert.Equal(t, rootA, GetPrivateStateRootOfBlock(db, hashA, publicRoot), "read by the public root")
	assert.False(t, HasPrivateStateRootOfBlock(db, hashA))

	// two blocks with the same public root and their own private roots
	require.NoError(t, WritePrivateStateRootOfBlock(db, hashA, publicRoot, rootA))
	require.NoError(t, WritePrivateStateRootOfBlock(db, hashB, publicRoot, rootB))
	assert.Equal(t, rootA, GetPrivateStateRootOfBlock(db, hashA, publicRoot))
	assert.Equal(t, rootB, GetPrivateStateRootOfBlock(db, hashB, publicRoot))
	assert.True(t, HasPrivateStateRootOfBlock(db, hashA))
	assert.Equal(t, rootB, GetPrivateStateRoot(db, publicRoot), "the one of the public root is the last written, as before")

	// a block which is deleted takes its own, not the one of the public root which the other block shares
	DeletePrivateStateRootOfBlock(db, hashB)
	assert.False(t, HasPrivateStateRootOfBlock(db, hashB))
	assert.Equal(t, rootA, GetPrivateStateRootOfBlock(db, hashA, publicRoot))
}

// A block which was stored and not executed says so, and executing it overwrites that.
func TestPrivateStateRootOfBlockUnknown(t *testing.T) {
	db := NewMemoryDatabase()
	hash, publicRoot := common.Hash{1}, common.Hash{9}
	assert.False(t, PrivateStateRootOfBlockIsUnknown(db, hash))

	require.NoError(t, WritePrivateStateRootOfBlockUnknown(db, hash))
	assert.True(t, PrivateStateRootOfBlockIsUnknown(db, hash))
	assert.False(t, HasPrivateStateRootOfBlock(db, hash), "an unknown root is no root")
	require.NoError(t, WritePrivateStateRoot(db, publicRoot, common.Hash{0xa}))
	assert.Equal(t, common.Hash{0xa}, GetPrivateStateRootOfBlock(db, hash, publicRoot), "it is not read as a root")

	require.NoError(t, WritePrivateStateRootOfBlock(db, hash, publicRoot, common.Hash{0xc}))
	assert.False(t, PrivateStateRootOfBlockIsUnknown(db, hash))
	assert.Equal(t, common.Hash{0xc}, GetPrivateStateRootOfBlock(db, hash, publicRoot))
}

// DeleteBlock (a side chain, a dangling block) takes the private root of the block with it. DeleteBlockWithoutNumber is what the freezer
// calls for a canonical block which it moves to the ancient store: the root stays, an archive node reads the private state of the block by it.
func TestDeleteBlockAndThePrivateStateRoot(t *testing.T) {
	db := NewMemoryDatabase()
	hash, other := common.Hash{1}, common.Hash{2}
	require.NoError(t, WritePrivateStateRootOfBlock(db, hash, common.Hash{9}, common.Hash{0xa}))
	require.NoError(t, WritePrivateStateRootOfBlock(db, other, common.Hash{9}, common.Hash{0xb}))

	DeleteBlockWithoutNumber(db, hash, 1)
	assert.True(t, HasPrivateStateRootOfBlock(db, hash), "frozen: the root stays")
	assert.Equal(t, common.Hash{0xa}, GetPrivateStateRootOfBlock(db, hash, common.Hash{9}), "and it is not the one of the public root, which the other block wrote last")

	DeleteBlock(db, other, 1)
	assert.False(t, HasPrivateStateRootOfBlock(db, other))
}

// The three keys of the private state do not clash: other lengths.
func TestThePrivateKeysDoNotClash(t *testing.T) {
	db := NewMemoryDatabase()
	h := common.Hash{1}
	require.NoError(t, WritePrivateStateRoot(db, h, common.Hash{0xa}))
	require.NoError(t, WritePrivateStateRootOfBlock(db, h, common.Hash{2}, common.Hash{0xb}))
	require.NoError(t, WritePrivateBlockBloom(db, 5, nil))
	assert.Equal(t, common.Hash{0xa}, GetPrivateStateRoot(db, h))
	assert.Equal(t, common.Hash{0xb}, GetPrivateStateRootOfBlock(db, h, common.Hash{3}))
	assert.Equal(t, types.Bloom{}, GetPrivateBlockBloom(db, 5))
}
