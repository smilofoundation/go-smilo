package eth

import (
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
	assert.False(t, leftItsVault(db, common.Hash{1}), "a node with no private state")
	require.NoError(t, core.WritePrivateStateRoot(db, common.Hash{1}, types.EmptyRootHash))
	assert.False(t, leftItsVault(db, common.Hash{1}), "an empty private state")
	require.NoError(t, core.WritePrivateStateRoot(db, common.Hash{1}, common.Hash{2}))
	assert.True(t, leftItsVault(db, common.Hash{1}))

	private.VaultInstance = payloadVault{}
	assert.False(t, leftItsVault(db, common.Hash{1}), "a vault is configured")
}
