package core

import (
	"go-smilo/src/blockchain/smilobft/triedb"
	"testing"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// Parts of a stopping node still ask for the total difficulty of the head, after
// the database is closed. Writing a block has to leave it cached: go-ethereum
// 1.9.10 stopped doing that, and such a caller crashed on a nil number.
func TestHeadTdIsCached(t *testing.T) {
	db := rawdb.NewMemoryDatabase()
	genesis := (&Genesis{Config: params.AllEthashProtocolChanges}).MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := NewBlockChain(db, nil, params.AllEthashProtocolChanges, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	defer chain.Stop()

	blocks, _ := GenerateChain(params.AllEthashProtocolChanges, genesis, ethash.NewFaker(), db, 2, nil)
	_, err = chain.InsertChain(blocks)
	require.NoError(t, err)

	head := chain.CurrentBlock()
	want := rawdb.ReadTd(db, head.Hash(), head.Number.Uint64())
	require.NotNil(t, want)

	// what is left once the database can't be read
	rawdb.DeleteTd(db, head.Hash(), head.Number.Uint64())
	require.Equal(t, want, chain.GetTd(head.Hash(), head.Number.Uint64()))
}
