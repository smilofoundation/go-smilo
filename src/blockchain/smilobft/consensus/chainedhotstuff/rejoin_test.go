package chainedhotstuff

import (
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/safetyfile"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// The file "chainedhotstuff-rejoin" lets a validator which lost its safety data start once: it is removed when the data is written
// again, so that a second loss is refused like the first.
func TestRejoinWorksOnce(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	config := &params.ChainedHotStuffConfig{Validators: []common.Address{crypto.PubkeyToAddress(key.PublicKey), {1}, {2}, {3}}}
	db := rawdb.NewMemoryDatabase()
	header := &types.Header{Number: big.NewInt(1), Difficulty: big.NewInt(1)}
	rawdb.WriteHeader(db, header)
	rawdb.WriteHeadBlockHash(db, header.Hash())

	dir := t.TempDir()
	_, err = New(config, key, db, dir)
	require.True(t, errors.Is(err, ErrLostSafety), "%v", err)

	rejoin := filepath.Join(dir, rejoinFile)
	require.NoError(t, os.WriteFile(rejoin, nil, 0o600))
	b, err := New(config, key, db, dir)
	require.NoError(t, err)
	require.NoError(t, (&chainBackend{b: b}).Save([]byte("a record")))
	_, err = os.Stat(rejoin)
	assert.True(t, os.IsNotExist(err), "the rejoin file is still there: %v", err)

	require.NoError(t, os.Remove(filepath.Join(dir, safetyFile)))
	_, err = New(config, key, db, dir)
	require.True(t, errors.Is(err, ErrLostSafety), "%v", err)
}

// The file of another key or of another chain is not the safety data of this validator: a node which gets the key of a
// validator which signed elsewhere does not start on its own empty record, and a new chain in the same data directory is
// not held by the old one.
func TestSafetyFileOfAnother(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	address := crypto.PubkeyToAddress(key.PublicKey)
	config := &params.ChainedHotStuffConfig{Validators: []common.Address{address, {1}, {2}, {3}}}
	db := rawdb.NewMemoryDatabase()
	header := &types.Header{Number: big.NewInt(1), Difficulty: big.NewInt(1)}
	rawdb.WriteHeader(db, header)
	rawdb.WriteHeadBlockHash(db, header.Hash())
	rawdb.WriteCanonicalHash(db, common.Hash{7}, 0)

	for name, owner := range map[string]safetyfile.Owner{
		"another key":   {Genesis: common.Hash{7}, Validator: common.Address{9}},
		"another chain": {Genesis: common.Hash{8}, Validator: address},
	} {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, safetyFile), safetyfile.Wrap(owner, []byte("a record")), 0o600))
		_, err := New(config, key, db, dir)
		require.True(t, errors.Is(err, ErrLostSafety), "%s: %v", name, err)

		fresh := rawdb.NewMemoryDatabase()
		rawdb.WriteCanonicalHash(fresh, common.Hash{7}, 0)
		b, err := New(config, key, fresh, dir)
		require.NoError(t, err, name)
		data, err := (&chainBackend{b: b}).Load()
		require.NoError(t, err)
		assert.Nil(t, data, "%s: the record was taken", name)
	}

	// the file of this validator comes back as it was saved
	dir := t.TempDir()
	b, err := New(config, key, rawdb.NewMemoryDatabase(), dir)
	require.NoError(t, err)
	require.NoError(t, (&chainBackend{b: b}).Save([]byte("a record")))
	data, err := (&chainBackend{b: b}).Load()
	require.NoError(t, err)
	assert.Equal(t, []byte("a record"), data)
}
