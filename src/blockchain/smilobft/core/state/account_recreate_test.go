package state

import (
	"go-smilo/src/blockchain/smilobft/triedb"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state/snapshot"
	"go-smilo/src/blockchain/smilobft/core/tracing"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethdb"
)

// The tests of this file pin what go-smilo does when an account is created again: by
// self-destruct and creation in one block or in later blocks, and by CreateAccount on an
// account which exists (go-ethereum removed that account reset in #29520, go-smilo keeps
// it: the state roots must not change). Every scenario runs on the public state and on
// the private one (a second StateDB over its own database, as the node has), with and
// without a snapshot, and must give the root of a state which was built straight to the
// final accounts.

const (
	recreateSlot1 = "0x01"
	recreateSlot2 = "0x02"
	recreateSlot3 = "0x03"
)

// recreateEnv is one state (the public or the private one) with its database.
type recreateEnv struct {
	t     *testing.T
	disk  ethdb.Database
	db    Database
	snaps *snapshot.Tree // nil without snapshot
	state *StateDB
	block uint64
}

func newRecreateEnv(t *testing.T, withSnapshot bool) *recreateEnv {
	disk := rawdb.NewMemoryDatabase()
	tdb := triedb.NewDatabase(disk, nil)
	env := &recreateEnv{t: t, disk: disk}
	if withSnapshot {
		snaps, err := snapshot.New(snapshot.Config{CacheSize: 1, AsyncBuild: false}, disk, tdb, types.EmptyRootHash)
		require.NoError(t, err)
		env.snaps = snaps
	}
	env.db = NewDatabase(tdb, env.snaps)
	state, err := New(types.EmptyRootHash, env.db)
	require.NoError(t, err)
	env.state = state
	return env
}

// tx runs fn as a transaction: the changes are finalised at its end, as the state
// processor does.
func (e *recreateEnv) tx(fn func(s *StateDB)) {
	fn(e.state)
	e.state.Finalise(true)
}

// commit ends the block.
func (e *recreateEnv) commit() common.Hash {
	e.block++
	root, err := e.state.Commit(e.block, true)
	require.NoError(e.t, err)
	require.NoError(e.t, e.db.TrieDB().Commit(root, false))
	e.state, err = New(root, e.db)
	require.NoError(e.t, err)
	return root
}

// checkSnapshot reads the account and the storage of addr out of the snapshot and
// compares them with the state.
func (e *recreateEnv) checkSnapshot(root common.Hash, addr common.Address, slots map[string]string) {
	if e.snaps == nil {
		return
	}
	t := e.t
	snap := e.snaps.Snapshot(root)
	require.NotNil(t, snap)
	accounts, err := e.snaps.AccountIterator(root, common.Hash{})
	require.NoError(t, err)
	rebuilt, err := snapshot.GenerateAccountTrieRoot(accounts)
	require.NoError(t, err)
	assert.Equal(t, root, rebuilt, "the account trie rebuilt from the snapshot")

	hash := crypto.Keccak256Hash(addr[:])
	it, err := e.snaps.StorageIterator(root, hash, common.Hash{})
	if err != nil { // the account is not in the snapshot
		assert.Empty(t, slots)
		return
	}
	defer it.Release()
	storageRoot, err := snapshot.GenerateStorageTrieRoot(hash, it)
	require.NoError(t, err)
	account, err := snap.Account(hash)
	require.NoError(t, err)
	require.NotNil(t, account)
	want := types.EmptyRootHash
	if len(account.Root) > 0 {
		want = common.BytesToHash(account.Root)
	}
	assert.Equal(t, want, storageRoot, "the storage of the account in the snapshot is the one of its root")
	for slot, value := range slots {
		got, err := snap.Storage(hash, crypto.Keccak256Hash(common.HexToHash(slot).Bytes()))
		require.NoError(t, err)
		if value == "" {
			assert.Empty(t, got, "slot %s", slot)
		} else {
			assert.NotEmpty(t, got, "slot %s", slot)
		}
	}
}

// recreateScript is a scenario: it builds the state of a block, in transactions.
type recreateScript func(e *recreateEnv, salt byte) (final func(s *StateDB))

func runRecreate(t *testing.T, script recreateScript) {
	t.Helper()
	var roots []common.Hash
	for _, withSnapshot := range []bool{false, true} {
		for _, salt := range []byte{0, 0x40} { // public and private state hold different values
			name := "public"
			if salt != 0 {
				name = "private"
			}
			if withSnapshot {
				name += "/snapshot"
			}
			t.Run(name, func(t *testing.T) {
				env := newRecreateEnv(t, withSnapshot)
				final := script(env, salt)

				// the same final accounts, built straight, without any history
				ref := newRecreateEnv(t, false)
				ref.tx(final)
				want := ref.commit()
				got := env.state.IntermediateRoot(true)
				assert.Equal(t, want, got, "root of the state after the history")
				if salt == 0 {
					roots = append(roots, got)
				}
			})
		}
	}
	if len(roots) == 2 {
		assert.Equal(t, roots[0], roots[1], "with and without snapshot")
	}
}

func slotValue(salt byte, n byte) common.Hash { return common.BytesToHash([]byte{salt, n}) }

var (
	recreateA = common.HexToAddress("0xa1")
	recreateB = common.HexToAddress("0xb2")
)

// The account holds storage, code, SmiloPay and a balance; it self-destructs and a
// contract is created at its address again, all in one block. What it had before must
// not show up in the new one (CVE-2020-26265).
func TestRecreateAccountInOneBlock(t *testing.T) {
	runRecreate(t, func(e *recreateEnv, salt byte) func(*StateDB) {
		e.tx(func(s *StateDB) {
			s.AddBalance(recreateB, uint256.NewInt(1000), big.NewInt(1), tracing.BalanceChangeUnspecified)
			s.AddBalance(recreateA, uint256.NewInt(100), big.NewInt(1), tracing.BalanceChangeUnspecified)
			s.SetNonce(recreateA, 1)
			s.SetCode(recreateA, []byte{0x60, salt})
			s.SetState(recreateA, common.HexToHash(recreateSlot1), slotValue(salt, 1))
			s.SetState(recreateA, common.HexToHash(recreateSlot2), slotValue(salt, 2))
		})
		root := e.commit()
		e.checkSnapshot(root, recreateA, map[string]string{recreateSlot1: "x", recreateSlot2: "x"})

		// block 2: touched, destructed and created again by three transactions
		e.tx(func(s *StateDB) {
			s.SetState(recreateA, common.HexToHash(recreateSlot1), slotValue(salt, 11))
		})
		e.tx(func(s *StateDB) {
			s.SelfDestruct(recreateA)
		})
		// value sent to the destructed address, then the contract created on it
		e.tx(func(s *StateDB) {
			assert.False(t, s.Exist(recreateA), "destructed")
			assert.Equal(t, common.Hash{}, s.GetState(recreateA, common.HexToHash(recreateSlot1)), "no storage of the old account")
			assert.Equal(t, uint64(0), s.GetNonce(recreateA))
			assert.Empty(t, s.GetCode(recreateA))
			recreateFinal(salt)(s)
		})
		root = e.commit()
		e.checkSnapshot(root, recreateA, map[string]string{recreateSlot1: "", recreateSlot2: "", recreateSlot3: "x"})
		return recreateFinalWithB(salt)
	})
}

func recreateFinal(salt byte) func(s *StateDB) {
	return func(s *StateDB) {
		s.CreateAccount(recreateA)
		s.CreateContract(recreateA)
		s.SetNonce(recreateA, 1)
		s.SetCode(recreateA, []byte{0x60, salt, 0x01})
		s.SetState(recreateA, common.HexToHash(recreateSlot3), slotValue(salt, 3))
		s.AddBalance(recreateA, uint256.NewInt(7), big.NewInt(2), tracing.BalanceChangeUnspecified)
	}
}

// recreateFinalWithB: the state built straight to what the scenarios end with: B as it
// was funded, A as it is after it was created again.
func recreateFinalWithB(salt byte) func(s *StateDB) {
	return func(s *StateDB) {
		s.AddBalance(recreateB, uint256.NewInt(1000), big.NewInt(1), tracing.BalanceChangeUnspecified)
		recreateFinal(salt)(s)
	}
}

// The same across blocks: destructed in a block, created again in a later one.
func TestRecreateAccountAcrossBlocks(t *testing.T) {
	runRecreate(t, func(e *recreateEnv, salt byte) func(*StateDB) {
		e.tx(func(s *StateDB) {
			s.AddBalance(recreateB, uint256.NewInt(1000), big.NewInt(1), tracing.BalanceChangeUnspecified)
			s.AddBalance(recreateA, uint256.NewInt(100), big.NewInt(1), tracing.BalanceChangeUnspecified)
			s.SetNonce(recreateA, 1)
			s.SetCode(recreateA, []byte{0x60, salt})
			s.SetState(recreateA, common.HexToHash(recreateSlot1), slotValue(salt, 1))
			s.SetState(recreateA, common.HexToHash(recreateSlot2), slotValue(salt, 2))
		})
		e.commit()

		e.tx(func(s *StateDB) { s.SelfDestruct(recreateA) })
		root := e.commit()
		e.tx(func(s *StateDB) { assert.False(t, s.Exist(recreateA)) })
		if e.snaps != nil {
			account, err := e.snaps.Snapshot(root).Account(crypto.Keccak256Hash(recreateA[:]))
			require.NoError(t, err)
			assert.Nil(t, account, "gone from the snapshot")
		}

		e.tx(recreateFinal(salt))
		root = e.commit()
		e.checkSnapshot(root, recreateA, map[string]string{recreateSlot1: "", recreateSlot2: "", recreateSlot3: "x"})
		return recreateFinalWithB(salt)
	})
}

// An account which exists is created on again, as the EVM does for a contract which is
// deployed to an address that was funded before: only the balance stays, SmiloPay and the
// block number start again, and what the account had in storage is gone.
func TestCreateAccountOnExistingAccount(t *testing.T) {
	runRecreate(t, func(e *recreateEnv, salt byte) func(*StateDB) {
		e.tx(func(s *StateDB) {
			s.AddBalance(recreateB, uint256.NewInt(1000), big.NewInt(1), tracing.BalanceChangeUnspecified)
			s.AddBalance(recreateA, uint256.NewInt(50), big.NewInt(1), tracing.BalanceChangeUnspecified)
			s.SetSmiloPay(recreateA, big.NewInt(12345))
			s.SetState(recreateA, common.HexToHash(recreateSlot1), slotValue(salt, 1))
		})
		e.commit()

		// the first slot is changed in the transaction before: the reset drops it as well
		e.tx(func(s *StateDB) {
			s.SetState(recreateA, common.HexToHash(recreateSlot1), slotValue(salt, 9))
		})
		var smilopay, block *big.Int
		e.tx(func(s *StateDB) {
			s.CreateAccount(recreateA)
			s.CreateContract(recreateA)
			assert.Equal(t, uint64(50), s.GetBalance(recreateA).Uint64(), "the balance is carried over")
			assert.Equal(t, common.Hash{}, s.GetState(recreateA, common.HexToHash(recreateSlot1)))
			obj := s.getStateObject(recreateA)
			smilopay, block = obj.SmiloPay(), obj.BlockNumber()
			s.SetNonce(recreateA, 1)
			s.SetCode(recreateA, []byte{0x60, salt, 0x02})
			s.SetState(recreateA, common.HexToHash(recreateSlot3), slotValue(salt, 3))
		})
		assert.Equal(t, int64(0), smilopay.Int64(), "SmiloPay starts again")
		assert.Equal(t, int64(0), block.Int64(), "the block number starts again")
		root := e.commit()
		e.checkSnapshot(root, recreateA, map[string]string{recreateSlot1: "", recreateSlot3: "x"})

		return func(s *StateDB) {
			s.AddBalance(recreateB, uint256.NewInt(1000), big.NewInt(1), tracing.BalanceChangeUnspecified)
			s.SetBalance(recreateA, uint256.NewInt(50), common.Big0, tracing.BalanceChangeUnspecified)
			s.SetNonce(recreateA, 1)
			s.SetCode(recreateA, []byte{0x60, salt, 0x02})
			s.SetState(recreateA, common.HexToHash(recreateSlot3), slotValue(salt, 3))
		}
	})
}

// A reverted account reset leaves everything as it was, also on a copy of the state, and
// the copy and the original do not share what the journal keeps.
func TestRevertAccountReset(t *testing.T) {
	for _, withSnapshot := range []bool{false, true} {
		env := newRecreateEnv(t, withSnapshot)
		env.tx(func(s *StateDB) {
			s.AddBalance(recreateA, uint256.NewInt(50), big.NewInt(1), tracing.BalanceChangeUnspecified)
			s.SetNonce(recreateA, 3)
			s.SetCode(recreateA, []byte{0x60, 0x00})
			s.SetState(recreateA, common.HexToHash(recreateSlot1), slotValue(0, 1))
		})
		before := env.commit()

		state := env.state
		state.SetState(recreateA, common.HexToHash(recreateSlot2), slotValue(0, 2))
		pending := state.IntermediateRoot(true) // storage changed before the reset, as before Byzantium
		assert.NotEqual(t, before, pending)

		snap := state.Snapshot()
		state.CreateAccount(recreateA)
		state.SetState(recreateA, common.HexToHash(recreateSlot3), slotValue(0, 3))
		assert.Equal(t, uint64(0), state.GetNonce(recreateA))
		assert.Equal(t, common.Hash{}, state.GetState(recreateA, common.HexToHash(recreateSlot1)))
		assert.Contains(t, state.stateObjectsDestruct, recreateA)

		cpy := state.Copy() // with the reset in its journal
		state.RevertToSnapshot(snap)
		assert.NotContains(t, state.stateObjectsDestruct, recreateA)
		assert.Equal(t, uint64(3), state.GetNonce(recreateA))
		assert.Equal(t, slotValue(0, 1), state.GetState(recreateA, common.HexToHash(recreateSlot1)))
		assert.Equal(t, slotValue(0, 2), state.GetState(recreateA, common.HexToHash(recreateSlot2)))
		assert.Equal(t, common.Hash{}, state.GetState(recreateA, common.HexToHash(recreateSlot3)))
		assert.Equal(t, pending, state.IntermediateRoot(true), "the root is the one before the reset")

		// the copy still holds the reset, and reverts it by itself
		assert.Equal(t, uint64(0), cpy.GetNonce(recreateA))
		cpy.RevertToSnapshot(snap)
		assert.Equal(t, uint64(3), cpy.GetNonce(recreateA))
		assert.Equal(t, slotValue(0, 1), cpy.GetState(recreateA, common.HexToHash(recreateSlot1)))
		assert.Equal(t, pending, cpy.IntermediateRoot(true))
		assert.NotSame(t, state.getStateObject(recreateA), cpy.getStateObject(recreateA))

		root, err := state.Commit(2, true)
		require.NoError(t, err)
		rootCopy, err := cpy.Commit(2, true)
		require.NoError(t, err)
		assert.Equal(t, root, rootCopy)
		assert.Equal(t, pending, root)
	}
}

// Created in a transaction, destructed in the next one and created again in the third:
// no account reset is needed, the three of them are one account in the trie.
func TestCreateSelfDestructCreateInTransactions(t *testing.T) {
	runRecreate(t, func(e *recreateEnv, salt byte) func(*StateDB) {
		e.tx(func(s *StateDB) {
			s.CreateAccount(recreateA)
			s.CreateContract(recreateA)
			s.SetNonce(recreateA, 1)
			s.SetCode(recreateA, []byte{0x60, salt})
			s.SetState(recreateA, common.HexToHash(recreateSlot1), slotValue(salt, 1))
		})
		e.tx(func(s *StateDB) { s.Selfdestruct6780(recreateA) }) // not created in this transaction: stays
		assert.True(t, e.state.Exist(recreateA))
		e.tx(func(s *StateDB) { s.SelfDestruct(recreateA) })
		e.tx(func(s *StateDB) {
			s.CreateAccount(recreateA)
			s.CreateContract(recreateA)
			s.SetNonce(recreateA, 1)
			s.SetState(recreateA, common.HexToHash(recreateSlot2), slotValue(salt, 2))
			s.Selfdestruct6780(recreateA) // created in this transaction: goes
		})
		assert.False(t, e.state.Exist(recreateA))
		e.tx(func(s *StateDB) {
			s.CreateAccount(recreateA)
			s.SetNonce(recreateA, 2)
			s.SetState(recreateA, common.HexToHash(recreateSlot3), slotValue(salt, 3))
		})
		root := e.commit()
		e.checkSnapshot(root, recreateA, map[string]string{recreateSlot1: "", recreateSlot2: "", recreateSlot3: "x"})
		return func(s *StateDB) {
			s.SetNonce(recreateA, 2)
			s.SetState(recreateA, common.HexToHash(recreateSlot3), slotValue(salt, 3))
		}
	})
}
