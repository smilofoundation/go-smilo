package stageb

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/params"
)

// The tree in a real state database: it survives a commit and a reopening at the root, a revert undoes an append, and the
// reserved account of the stakers is the one it can use.
func TestTreeInStateDB(t *testing.T) {
	sdb := state.NewDatabaseForTesting()
	db, err := state.New(common.Hash{}, sdb)
	require.NoError(t, err)
	addr := params.ZBFTStakingAddress
	db.SetNonce(addr, 1) // an account which is not empty stays

	tr := NewTree(NewStateStorage(db, addr))
	tr.Seal()
	var roots []common.Hash
	for i := 0; i < 20; i++ {
		_, r, err := tr.Append(leafOf(i))
		require.NoError(t, err)
		roots = append(roots, toHash(&r))
	}
	tr.Seal()

	// a revert undoes an append and its seal
	snap := db.Snapshot()
	_, r21, err := tr.Append(leafOf(20))
	require.NoError(t, err)
	tr.Seal()
	require.True(t, tr.IsKnownRoot(r21))
	require.Equal(t, uint64(21), tr.Count())
	db.RevertToSnapshot(snap)
	require.Equal(t, uint64(20), tr.Count())
	require.False(t, tr.IsKnownRoot(r21))

	var nf = leafOf(999)
	require.NoError(t, tr.Spend(nf))

	root, err := db.Commit(1, false)
	require.NoError(t, err)
	db2, err := state.New(root, sdb)
	require.NoError(t, err)
	tr2 := NewTree(NewStateStorage(db2, addr))
	require.Equal(t, uint64(20), tr2.Count())
	got := tr2.Root()
	require.Equal(t, roots[19], toHash(&got))
	require.True(t, tr2.IsKnownRoot(fromHash(roots[19])))
	require.True(t, tr2.Spent(nf))
	_, r, err := tr2.Append(leafOf(20))
	require.NoError(t, err)
	rr := r
	require.True(t, rr.Equal(&r21), "the same append gives the same root after a reopening")
}
