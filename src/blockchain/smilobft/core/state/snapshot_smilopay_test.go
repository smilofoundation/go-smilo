package state

import (
	"go-smilo/src/blockchain/smilobft/triedb"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state/snapshot"
)

// go-ethereum's snapshot accounts have no SmiloPay. Read through such a
// snapshot, go-smilo's accounts would have less than in the trie, and nodes with
// and without --snapshot would disagree.
func TestSnapshotKeepsSmiloPay(t *testing.T) {
	var (
		diskdb = rawdb.NewMemoryDatabase()
		db     = NewDatabase(triedb.NewDatabase(diskdb, nil), nil)
		holder = common.HexToAddress("0x01") // SmiloPay grows with its balance
		other  = common.HexToAddress("0x02")
		block  = big.NewInt(5)
		later  = big.NewInt(1000)
	)
	state, err := New(common.Hash{}, db)
	require.NoError(t, err)
	state.AddBalance(holder, uint256.NewInt(1000000000), block, tracing.BalanceChangeUnspecified)
	state.SetSmiloPay(holder, big.NewInt(1234))
	root, err := state.Commit(0, false)
	require.NoError(t, err)
	require.NoError(t, db.TrieDB().Commit(root, false))

	// generated from the trie, before returning
	snaps, err := snapshot.New(snapshot.Config{CacheSize: 1, AsyncBuild: false}, diskdb, db.TrieDB(), root)
	require.NoError(t, err)

	account, err := snaps.Snapshot(root).Account(crypto.Keccak256Hash(holder[:]))
	require.NoError(t, err)
	assert.Equal(t, int64(1234), account.SmiloPay.Int64(), "SmiloPay in the snapshot")
	assert.Equal(t, int64(5), account.BlockNumber.Int64(), "block in the snapshot")

	onSnapshot, err := New(root, NewDatabase(db.TrieDB(), snaps))
	require.NoError(t, err)
	onTrie, err := New(root, db)
	require.NoError(t, err)
	assert.Equal(t, onTrie.GetSmiloPay(holder, later), onSnapshot.GetSmiloPay(holder, later))

	// the same changes give the same state, and the snapshot of them as well
	for _, s := range []*StateDB{onSnapshot, onTrie} {
		s.AddBalance(holder, uint256.NewInt(1), later, tracing.BalanceChangeUnspecified)
		s.AddBalance(other, uint256.NewInt(7), later, tracing.BalanceChangeUnspecified)
		s.SetSmiloPay(other, big.NewInt(99))
	}
	withSnapshot, err := onSnapshot.Commit(0, false)
	require.NoError(t, err)
	without, err := onTrie.Commit(0, false)
	require.NoError(t, err)
	require.Equal(t, without, withSnapshot)

	accounts, err := snaps.AccountIterator(withSnapshot, common.Hash{})
	require.NoError(t, err)
	rebuilt, err := snapshot.GenerateAccountTrieRoot(accounts)
	require.NoError(t, err)
	assert.Equal(t, withSnapshot, rebuilt, "the state rebuilt from the snapshot")

	updated, err := snaps.Snapshot(withSnapshot).Account(crypto.Keccak256Hash(other[:]))
	require.NoError(t, err)
	assert.Equal(t, int64(99), updated.SmiloPay.Int64())
}
