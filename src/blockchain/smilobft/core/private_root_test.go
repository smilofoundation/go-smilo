package core

import (
	"go/ast"
	"go/parser"
	"go/token"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/private"
	"go-smilo/src/blockchain/smilobft/triedb"
)

type keyedVault struct {
	private.BlackboxVault
	payloads map[string][]byte
}

func (v *keyedVault) Get(hash []byte) ([]byte, error) { return v.payloads[string(hash)], nil }

func word(n byte) []byte { return common.LeftPadBytes([]byte{n}, 32) }

// siblings is a party, and two forks of a chain from the genesis: A of na blocks and B of nb. The first block of each has a private
// transaction of the same sender and nonce with another payload (42 and 43 in the slot of a private contract), so the two first
// blocks have the same public root and other private states (#295).
type siblings struct {
	db     ethdb.Database
	config params.ChainConfig
	chain  *BlockChain
	a, b   []*types.Block
	open   func() *BlockChain // a chain on the database of the party
}

func newSiblings(t *testing.T, na, nb int) *siblings {
	savedVault := private.VaultInstance
	private.VaultInstance = &keyedVault{payloads: map[string][]byte{"\x01\x02\x03": word(42), "\x01\x02\x04": word(43)}}
	t.Cleanup(func() { private.VaultInstance = savedVault })

	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	sender := crypto.PubkeyToAddress(key.PublicKey)
	f := &siblings{config: *params.TestChainConfig}
	f.config.IsSmilo, f.config.IsGas = true, false
	gspec := &Genesis{Config: &f.config, Alloc: GenesisAlloc{sender: {Balance: big.NewInt(1000000)}}}

	newDB := func() (ethdb.Database, *types.Block) {
		db := rawdb.NewMemoryDatabase()
		genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
		sdb := state.NewDatabase(triedb.NewDatabase(db, triedb.HashDefaults), nil)
		privateState, err := state.New(types.EmptyRootHash, sdb)
		require.NoError(t, err)
		privateState.SetCode(vaultContract, common.FromHex("0x600035600055"))
		privateState.SetNonce(vaultContract, 1)
		root, err := privateState.Commit(0, true)
		require.NoError(t, err)
		require.NoError(t, sdb.TrieDB().Commit(root, false))
		require.NoError(t, WritePrivateStateRoot(db, genesis.Root(), root))
		return db, genesis
	}
	fork := func(n int, data []byte) []*types.Block {
		genDB, genesis := newDB()
		blocks, _ := GenerateChain(&f.config, genesis, ethash.NewFaker(), genDB, n, func(i int, block *BlockGen) {
			if i != 0 {
				return
			}
			tx := types.NewTransaction(0, vaultContract, new(big.Int), 100000, new(big.Int), data)
			tx.SetPrivate()
			tx, err := types.SignTx(tx, types.QuorumPrivateTxSigner{}, key)
			require.NoError(t, err)
			block.AddTx(tx)
		})
		return blocks
	}
	f.a, f.b = fork(na, []byte{1, 2, 3}), fork(nb, []byte{1, 2, 4})
	require.Equal(t, f.a[0].Root(), f.b[0].Root(), "the siblings have the same public root")
	require.NotEqual(t, f.a[0].Hash(), f.b[0].Hash())

	f.db, _ = newDB()
	f.open = func() *BlockChain {
		chain, err := NewBlockChain(f.db, nil, &f.config, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
		require.NoError(t, err)
		t.Cleanup(chain.Stop)
		return chain
	}
	f.chain = f.open()
	return f
}

// stored is what the private contract holds in the private state after a block, as the party has it.
func (f *siblings) stored(t *testing.T, chain *BlockChain, block *types.Block) byte {
	_, priv, err := chain.StateAtHeader(block.Header())
	require.NoError(t, err)
	return priv.GetState(vaultContract, common.Hash{})[31]
}

// A node which has two blocks of the same public root has the private state of each: the chain goes to the other fork and back, and
// every block keeps its own.
func TestSiblingsKeepTheirPrivateState(t *testing.T) {
	f := newSiblings(t, 3, 2)
	_, err := f.chain.InsertChain(f.a[:1])
	require.NoError(t, err)
	assert.Equal(t, byte(42), f.stored(t, f.chain, f.a[0]))

	_, err = f.chain.InsertChain(f.b) // longer: the chain moves to B
	require.NoError(t, err)
	require.Equal(t, f.b[1].Hash(), f.chain.CurrentBlock().Hash())
	assert.Equal(t, byte(43), f.stored(t, f.chain, f.b[0]), "B is a party's own")
	assert.Equal(t, byte(43), f.stored(t, f.chain, f.b[1]))
	_, headPrivate, err := f.chain.State()
	require.NoError(t, err)
	assert.Equal(t, byte(43), headPrivate.GetState(vaultContract, common.Hash{})[31], "State() is the head's")
	assert.Equal(t, byte(42), f.stored(t, f.chain, f.a[0]), "A is not B's")

	_, err = f.chain.InsertChain(f.a[1:]) // longer again: the chain moves back to A
	require.NoError(t, err)
	require.Equal(t, f.a[2].Hash(), f.chain.CurrentBlock().Hash())
	for _, block := range f.a {
		assert.Equal(t, byte(42), f.stored(t, f.chain, block), "block %d of A", block.NumberU64())
	}
	assert.Equal(t, byte(43), f.stored(t, f.chain, f.b[0]), "B is still B's")
}

// storeOnly stores the block as a side chain does when it has no state to execute it on, and checks that the chain says so: its public
// root is that of an executed block, and it is not taken for executed.
func (f *siblings) storeOnly(t *testing.T, block *types.Block) {
	td := new(big.Int).Add(f.chain.GetTd(block.ParentHash(), block.NumberU64()-1), block.Difficulty())
	require.NoError(t, f.chain.writeBlockWithoutState(block, td))
	require.True(t, f.chain.HasState(block.Root()), "the public state of the sibling is there")
	require.False(t, f.chain.HasBlockAndState(block.Hash(), block.NumberU64()), "and the block is not taken for executed")
	require.False(t, rawdb.HasPrivateStateRootOfBlock(f.db, block.Hash()))
}

// A fork which is stored with no state, whose first block has the public root of a block which was executed, is executed from its first
// block when the chain is set to its end (recoverAncestors): not taken for executed from that first block on.
func TestAForkStoredWithoutStateIsExecutedFromItsFirstBlock(t *testing.T) {
	f := newSiblings(t, 3, 4)
	_, err := f.chain.InsertChain(f.a)
	require.NoError(t, err)
	f.storeOnly(t, f.b[0])
	td := new(big.Int).Add(f.chain.GetTd(f.b[0].Hash(), 1), f.b[1].Difficulty())
	require.NoError(t, f.chain.writeBlockWithoutState(f.b[1], td))

	_, err = f.chain.SetCanonical(f.b[1])
	require.NoError(t, err)
	require.Equal(t, f.b[1].Hash(), f.chain.CurrentBlock().Hash())
	for _, block := range f.b[:2] {
		assert.Equal(t, byte(43), f.stored(t, f.chain, block), "block %d of B", block.NumberU64())
	}
	assert.Equal(t, byte(42), f.stored(t, f.chain, f.a[0]))
}

// A block which was stored with no execution and is written with its state later has no marker any more, also when it has no private state to keep.
func TestAMarkerIsClearedWhenTheBlockIsWritten(t *testing.T) {
	f := newSiblings(t, 3, 2)
	_, err := f.chain.InsertChain(f.a)
	require.NoError(t, err)
	f.storeOnly(t, f.b[0])
	require.True(t, rawdb.PrivateStateRootOfBlockIsUnknown(f.db, f.b[0].Hash()))

	statedb, _, err := f.chain.StateAt(f.b[0].Root())
	require.NoError(t, err)
	require.NoError(t, f.chain.writeBlockWithState(f.b[0], f.chain.GetReceiptsByHash(f.a[0].Hash()), nil, statedb, nil, nil))
	assert.False(t, rawdb.PrivateStateRootOfBlockIsUnknown(f.db, f.b[0].Hash()), "executed")
	assert.True(t, f.chain.HasBlockAndState(f.b[0].Hash(), 1))
}

// A block which was stored and not executed has no private state to give: an RPC at it is an error, and not the private state of a
// sibling with its public root.
func TestTheStateOfABlockWhichWasNotExecutedIsAnError(t *testing.T) {
	f := newSiblings(t, 3, 2)
	_, err := f.chain.InsertChain(f.a)
	require.NoError(t, err)
	f.storeOnly(t, f.b[0])
	_, _, err = f.chain.StateAtHeader(f.b[0].Header())
	require.Error(t, err)
	_, _, err = f.chain.StateAtHeader(f.a[0].Header())
	require.NoError(t, err)
}

// A snap sync which ends at a block which an earlier run stored without executing: it has its state now, and the next block finds its
// parent executed (else every ancestor, all without a state of their own, would be executed again).
func TestASnapSyncPivotWhichWasStoredBeforeIsExecuted(t *testing.T) {
	f := newSiblings(t, 3, 2)
	_, err := f.chain.InsertChain(f.a)
	require.NoError(t, err)
	f.storeOnly(t, f.b[0])

	require.NoError(t, f.chain.SnapSyncComplete(f.b[0].Hash()))
	assert.False(t, rawdb.PrivateStateRootOfBlockIsUnknown(f.db, f.b[0].Hash()))
	assert.True(t, f.chain.HasBlockAndState(f.b[0].Hash(), 1))
}

// The same for the head which is written by the chain.
func TestTheHeadWrittenByTheChainIsNotMarked(t *testing.T) {
	f := newSiblings(t, 3, 2)
	_, err := f.chain.InsertChain(f.a)
	require.NoError(t, err)
	f.storeOnly(t, f.b[0])
	require.NoError(t, rawdb.WritePrivateStateRootOfBlockUnknown(f.db, f.b[0].Hash()))

	f.chain.writeHeadBlock(f.b[0])
	assert.False(t, rawdb.PrivateStateRootOfBlockIsUnknown(f.db, f.b[0].Hash()))
}

// A chain which is rewound takes the roots of the blocks it drops, those which have a root and those which only have the marker: when
// the block comes back it is executed, and has the private state of its own run.
func TestSetHeadTakesThePrivateRootsOfTheBlocksItDrops(t *testing.T) {
	f := newSiblings(t, 3, 2)
	_, err := f.chain.InsertChain(f.a)
	require.NoError(t, err)
	require.True(t, rawdb.HasPrivateStateRootOfBlock(f.db, f.a[2].Hash()))
	require.NoError(t, rawdb.WritePrivateStateRootOfBlockUnknown(f.db, f.a[1].Hash())) // as left by an earlier run

	require.NoError(t, f.chain.SetHead(1))
	assert.False(t, rawdb.HasPrivateStateRootOfBlock(f.db, f.a[2].Hash()), "the block which was dropped")
	assert.False(t, rawdb.PrivateStateRootOfBlockIsUnknown(f.db, f.a[1].Hash()))
	assert.True(t, rawdb.HasPrivateStateRootOfBlock(f.db, f.a[0].Hash()), "the one which is kept")
}

// The same when the chain is set to the sibling: it is executed, not taken for the executed block with its public root.
func TestSetCanonicalExecutesASiblingStoredWithoutState(t *testing.T) {
	f := newSiblings(t, 3, 2)
	_, err := f.chain.InsertChain(f.a)
	require.NoError(t, err)
	f.storeOnly(t, f.b[0])

	_, err = f.chain.SetCanonical(f.b[0])
	require.NoError(t, err)
	require.Equal(t, f.b[0].Hash(), f.chain.CurrentBlock().Hash())
	assert.Equal(t, byte(43), f.stored(t, f.chain, f.b[0]))
	_, priv, err := f.chain.State()
	require.NoError(t, err)
	assert.Equal(t, byte(43), priv.GetState(vaultContract, common.Hash{})[31])
	assert.Equal(t, byte(42), f.stored(t, f.chain, f.a[0]), "A is not B's")
}

// The head of a chain which is opened again is the head's own, and the chain is not reset for it.
func TestTheHeadKeepsItsPrivateStateWhenTheChainIsOpenedAgain(t *testing.T) {
	f := newSiblings(t, 3, 2)
	_, err := f.chain.InsertChain(f.a[:1])
	require.NoError(t, err)
	_, err = f.chain.InsertChain(f.b)
	require.NoError(t, err)
	_, err = f.chain.InsertChain(f.a[1:])
	require.NoError(t, err)
	f.chain.Stop()

	chain := f.open()
	require.Equal(t, f.a[2].Hash(), chain.CurrentBlock().Hash(), "the chain was not reset")
	assert.Equal(t, byte(42), f.stored(t, chain, f.a[2]))
	_, headPrivate, err := chain.State()
	require.NoError(t, err)
	assert.Equal(t, byte(42), headPrivate.GetState(vaultContract, common.Hash{})[31])
}

// SetCanonical moves the head between the forks: the private state of the head follows.
func TestSetCanonicalGivesThePrivateStateOfTheBlock(t *testing.T) {
	f := newSiblings(t, 3, 2)
	_, err := f.chain.InsertChain(f.a)
	require.NoError(t, err)
	_, err = f.chain.InsertChain(f.b)
	require.NoError(t, err)
	require.Equal(t, f.a[2].Hash(), f.chain.CurrentBlock().Hash(), "A is longer")

	_, err = f.chain.SetCanonical(f.b[1])
	require.NoError(t, err)
	_, priv, err := f.chain.State()
	require.NoError(t, err)
	assert.Equal(t, byte(43), priv.GetState(vaultContract, common.Hash{})[31])
	_, err = f.chain.SetCanonical(f.a[2])
	require.NoError(t, err)
	_, priv, err = f.chain.State()
	require.NoError(t, err)
	assert.Equal(t, byte(42), priv.GetState(vaultContract, common.Hash{})[31])
}

// A database written before has the private root of each block by its public root only: it is read as it was, and the new blocks
// have their own.
func TestADatabaseWrittenBeforeIsRead(t *testing.T) {
	f := newSiblings(t, 3, 2)
	_, err := f.chain.InsertChain(f.a)
	require.NoError(t, err)
	f.chain.Stop()
	for _, block := range f.a {
		rawdb.DeletePrivateStateRootOfBlock(f.db, block.Hash())
		assert.False(t, rawdb.HasPrivateStateRootOfBlock(f.db, block.Hash()))
	}
	chain := f.open()
	require.Equal(t, f.a[2].Hash(), chain.CurrentBlock().Hash())
	// (a chain which stops keeps the public state of its head only)
	assert.Equal(t, byte(42), f.stored(t, chain, f.a[2]), "by the public root")
	for _, block := range f.a {
		assert.Equal(t, rawdb.GetPrivateStateRoot(f.db, block.Root()), rawdb.GetPrivateStateRootOfBlock(f.db, block.Hash(), block.Root()))
	}
}

// Nothing which uses the private state takes it by a public root: StateAt(root) gives that of the last block which was written with this
// root. A reader which has a block takes StateAtHeader.
func TestNothingTakesThePrivateStateOfARoot(t *testing.T) {
	root := filepath.Join("..") // src/blockchain/smilobft
	var offenders []string
	fset := token.NewFileSet()
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		// the files which may read the private root of a public root: the accessors, the helper which delegates to them and StateAt
		allowed := strings.Contains(path, "core/rawdb/") || strings.HasSuffix(path, "core/private_utils.go") || strings.HasSuffix(path, "core/blockchain.go") ||
			strings.HasPrefix(path, filepath.Join("..", "core", "rawdb")) || path == filepath.Join("..", "core", "private_utils.go") || path == filepath.Join("..", "core", "blockchain.go")
		isStateAt := func(rhs []ast.Expr, lhs []ast.Expr) bool {
			if len(lhs) != 3 || len(rhs) != 1 {
				return false
			}
			call, ok := rhs[0].(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return false
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "StateAt" {
				return false
			}
			id, ok := lhs[1].(*ast.Ident)
			return !ok || id.Name != "_"
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.AssignStmt: // a, b, err := x.StateAt(root)
				if isStateAt(n.Rhs, n.Lhs) {
					offenders = append(offenders, fset.Position(n.Pos()).String())
				}
			case *ast.ValueSpec: // var a, b, err = x.StateAt(root)
				lhs := make([]ast.Expr, len(n.Names))
				for i, id := range n.Names {
					lhs[i] = id
				}
				if isStateAt(n.Values, lhs) {
					offenders = append(offenders, fset.Position(n.Pos()).String())
				}
			case *ast.CallExpr: // the private root of a public root, read directly
				name := ""
				switch f := n.Fun.(type) {
				case *ast.Ident:
					name = f.Name
				case *ast.SelectorExpr:
					name = f.Sel.Name
				}
				if !allowed && (name == "GetPrivateStateRoot" || name == "WritePrivateStateRoot") {
					offenders = append(offenders, fset.Position(n.Pos()).String())
				}
			}
			return true
		})
		return nil
	})
	require.NoError(t, err)
	assert.Empty(t, offenders, "these take the private state of StateAt(root), which is the one of the last block written with that root")
}

// A snap peer which asks for byte codes is served them: the chain gives the code of a contract by its hash (it used to panic, on every call).
func TestAChainServesTheCodeOfAContractByItsHash(t *testing.T) {
	f := newSiblings(t, 1, 1)
	code := common.FromHex("0x600035600055")
	got, err := f.chain.ContractCodeWithPrefix(crypto.Keccak256Hash(code))
	require.NoError(t, err, "the code is in the database of the party (the private state has it)")
	assert.Equal(t, code, got)
	_, err = f.chain.ContractCodeWithPrefix(common.Hash{1})
	assert.Error(t, err, "unknown code is an error, not a panic")
}
