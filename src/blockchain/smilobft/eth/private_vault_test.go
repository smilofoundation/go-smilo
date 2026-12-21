package eth

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/private"
)

func TestLeftItsVault(t *testing.T) {
	saved := private.VaultInstance
	defer func() { private.VaultInstance = saved }()
	private.VaultInstance = nil

	db := rawdb.NewMemoryDatabase()
	head := &types.Header{Number: big.NewInt(1), Root: common.Hash{1}}
	assert.False(t, leftItsVault(db, head), "a node with no private state")
	require.NoError(t, core.WritePrivateStateRoot(db, head.Root, types.EmptyRootHash))
	assert.False(t, leftItsVault(db, head), "an empty private state")
	require.NoError(t, core.WritePrivateStateRoot(db, head.Root, common.Hash{2}))
	assert.True(t, leftItsVault(db, head), "a database written before: the root of the public state")

	// the private root of the block itself wins over the one of its public root, which a sibling can have written
	require.NoError(t, rawdb.WritePrivateStateRootOfBlock(db, head.Hash(), head.Root, types.EmptyRootHash))
	assert.False(t, leftItsVault(db, head), "the block has no private state, whatever a sibling wrote")
	require.NoError(t, rawdb.WritePrivateStateRootOfBlock(db, head.Hash(), head.Root, common.Hash{3}))
	assert.True(t, leftItsVault(db, head))

	private.VaultInstance = payloadVault{}
	assert.False(t, leftItsVault(db, head), "a vault is configured")
}
