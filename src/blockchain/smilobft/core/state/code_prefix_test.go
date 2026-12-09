package state

import (
	"go-smilo/src/blockchain/smilobft/triedb"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
)

// go-ethereum 1.9.20 stores contract code under a prefix ("c" and the hash). The
// databases of earlier releases hold it under the bare hash, and must be read
// still. Code written from now on has the prefix and no bare key, which an earlier
// release can not read: that is the one way the format can not go back.
func TestContractCodeKeyLayouts(t *testing.T) {
	disk := rawdb.NewMemoryDatabase()

	// code which an earlier release wrote
	legacy := []byte{0x60, 0x01, 0x60, 0x00}
	legacyHash := crypto.Keccak256Hash(legacy)
	require.NoError(t, disk.Put(legacyHash.Bytes(), legacy))

	db := NewDatabase(triedb.NewDatabase(disk, nil), nil)
	code, err := db.ContractCode(common.Address{}, legacyHash)
	require.NoError(t, err)
	assert.Equal(t, legacy, code, "code under the bare hash is read")
	size, err := db.ContractCodeSize(common.Address{}, legacyHash)
	require.NoError(t, err)
	assert.Equal(t, len(legacy), size)

	// code written now
	fresh := []byte{0x60, 0x02, 0x60, 0x00}
	freshHash := crypto.Keccak256Hash(fresh)
	statedb, err := New(common.Hash{}, db)
	require.NoError(t, err)
	addr := common.Address{0xaa}
	statedb.SetCode(addr, fresh)
	_, err = statedb.Commit(0, false)
	require.NoError(t, err)

	assert.Equal(t, fresh, rawdb.ReadCodeWithPrefix(disk, freshHash), "new code has the prefix")
	bare, err := disk.Has(freshHash.Bytes())
	require.NoError(t, err)
	assert.False(t, bare, "new code has no key of the bare hash")

	// a database opened again on the same disk reads both
	again := NewDatabase(triedb.NewDatabase(disk, nil), nil)
	for _, want := range [][]byte{legacy, fresh} {
		got, err := again.ContractCode(common.Address{}, crypto.Keccak256Hash(want))
		require.NoError(t, err)
		assert.Equal(t, want, got)
	}
}
