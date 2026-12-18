package fasthotstuff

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

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

// The file "fasthotstuff-rejoin" lets a validator which lost its safety data start once: it is removed when the data is written
// again, so that a second loss is refused like the first.
func TestRejoinWorksOnce(t *testing.T) {
	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	config := &params.FastHotStuffConfig{Validators: []common.Address{crypto.PubkeyToAddress(key.PublicKey), {1}, {2}, {3}}}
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
