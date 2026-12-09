package state

import (
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
)

// The roots below are those of go-smilo v1.9.10.0. A state root which comes out
// differently splits a chain. The accounts are the kinds which have, or have not,
// storage of their own.
func TestStateRootsAreUnchanged(t *testing.T) {
	db := NewDatabase(rawdb.NewMemoryDatabase())
	state, err := New(common.Hash{}, db, nil)
	require.NoError(t, err)

	var (
		plain    = common.HexToAddress("0x01") // balance only
		smilopay = common.HexToAddress("0x02")
		contract = common.HexToAddress("0x03") // code, no storage
		storage  = common.HexToAddress("0x04")
		cleared  = common.HexToAddress("0x05") // storage written and removed again
		empty    = common.HexToAddress("0x06") // touched only
		reverted = common.HexToAddress("0x07")
		key      = common.HexToHash("0x11")
		block    = big.NewInt(1)
		roots    []common.Hash
	)
	commit := func(deleteEmptyObjects bool) {
		root, err := state.Commit(0, deleteEmptyObjects)
		require.NoError(t, err)
		require.NoError(t, db.TrieDB().Commit(root, false))
		roots = append(roots, root)
		state, err = New(root, db, nil)
		require.NoError(t, err)
	}

	state.AddBalance(plain, uint256.NewInt(1), block, tracing.BalanceChangeUnspecified)
	state.SetSmiloPay(smilopay, big.NewInt(2))
	state.SetCode(contract, []byte{0x60, 0x00})
	state.SetState(storage, key, common.HexToHash("0x22"))
	state.SetNonce(storage, 1)
	state.SetNonce(cleared, 1)
	state.SetState(cleared, key, common.HexToHash("0x33"))
	state.SetState(cleared, key, common.Hash{})
	state.GetOrNewStateObject(empty)
	snapshot := state.Snapshot()
	state.AddBalance(reverted, uint256.NewInt(1), block, tracing.BalanceChangeUnspecified)
	state.RevertToSnapshot(snapshot)
	assert.NotEqual(t, common.Hash{}, state.IntermediateRoot(false))
	commit(false)

	// accounts read back, changed without touching their storage
	state.AddBalance(storage, uint256.NewInt(5), big.NewInt(2), tracing.BalanceChangeUnspecified)
	state.AddBalance(contract, uint256.NewInt(5), big.NewInt(2), tracing.BalanceChangeUnspecified)
	state.GetState(cleared, key)
	state.SetNonce(cleared, 2)
	commit(true)

	// storage changed, and an account created again on top of one with storage
	state.SetState(storage, key, common.HexToHash("0x44"))
	state.CreateAccount(contract)
	state.SetState(contract, key, common.HexToHash("0x55"))
	state.Finalise(true)
	state.CreateAccount(storage)
	commit(true)

	assert.Equal(t, []common.Hash{
		common.HexToHash("0x1c83328de8c59743e01fa9399da44da6632589f0997193d96efb0ca0965ce34b"),
		common.HexToHash("0x0dae5b3c9496d0a676be6e8cbd0acc3b6ef6c90b48e42ca4ce71eb073b7d1b82"),
		common.HexToHash("0x3621fde1a0c4746fba930553bc122982150b0d5e1c53318955678007693f84d6"),
	}, roots)
}
