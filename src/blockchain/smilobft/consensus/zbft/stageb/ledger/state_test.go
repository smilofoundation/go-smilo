package ledger

import (
	"testing"

	"github.com/consensys/gnark-crypto/ecc/bn254/fr"
	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/stageb"
	"go-smilo/src/blockchain/smilobft/core/state"
)

// The tree in a real state database: it survives a commit and a reopening at the root, a revert undoes an append, and the
// reserved account of the stakers is the one it can use.
func TestTreeInStateDB(t *testing.T) {
	sdb := state.NewDatabaseForTesting()
	db, err := state.New(common.Hash{}, sdb)
	require.NoError(t, err)
	addr := common.HexToAddress("0x00000000000000000000000000000000000000b0") // any account: the storage of a tree is the same in every one
	db.SetNonce(addr, 1)                                                      // an account which is not empty stays

	tr := stageb.NewTree(stageb.NewStateStorage(db, addr))
	tr.Seal()
	var roots []common.Hash
	for i := 0; i < 20; i++ {
		_, r, err := tr.Append(stateLeaf(i))
		require.NoError(t, err)
		roots = append(roots, common.Hash(r.Bytes()))
	}
	tr.Seal()

	// a revert undoes an append and its seal
	snap := db.Snapshot()
	_, r21, err := tr.Append(stateLeaf(20))
	require.NoError(t, err)
	tr.Seal()
	require.True(t, tr.IsKnownRoot(r21))
	require.Equal(t, uint64(21), tr.Count())
	db.RevertToSnapshot(snap)
	require.Equal(t, uint64(20), tr.Count())
	require.False(t, tr.IsKnownRoot(r21))

	var nf = stateLeaf(999)
	require.NoError(t, tr.Spend(nf))

	root, err := db.Commit(1, false)
	require.NoError(t, err)
	db2, err := state.New(root, sdb)
	require.NoError(t, err)
	tr2 := stageb.NewTree(stageb.NewStateStorage(db2, addr))
	require.Equal(t, uint64(20), tr2.Count())
	got := tr2.Root()
	require.Equal(t, roots[19], common.Hash(got.Bytes()))
	require.True(t, tr2.IsKnownRoot(got))
	require.True(t, tr2.Spent(nf))
	_, r, err := tr2.Append(stateLeaf(20))
	require.NoError(t, err)
	rr := r
	require.True(t, rr.Equal(&r21), "the same append gives the same root after a reopening")
}

func stateLeaf(i int) fr.Element { var e fr.Element; e.SetUint64(uint64(i) + 1000); return e }
