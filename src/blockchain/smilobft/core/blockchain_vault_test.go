package core

import (
	"errors"
	"math/big"
	"sync/atomic"
	"testing"
	"time"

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

// downVault is the vault of a party which can be taken down.
type downVault struct {
	private.BlackboxVault
	down  atomic.Bool
	asked atomic.Int32
}

var vaultPayload = common.LeftPadBytes([]byte{42}, 32)

func (v *downVault) Get(hash []byte) ([]byte, error) {
	v.asked.Add(1)
	if v.down.Load() {
		return nil, &private.UnreachableError{Hash: hash, Err: errors.New("down")}
	}
	return vaultPayload, nil
}

var vaultContract = common.HexToAddress("0xc0de")

// vaultChain is a chain whose private contract stores the first word of the
// payload, and one block for it with a private transaction. The vault is a
// party's and is up when this returns.
func vaultChain(t *testing.T) (*BlockChain, []*types.Block, *downVault) {
	savedVault, savedPoll := private.VaultInstance, vaultPoll
	vault := &downVault{}
	private.VaultInstance, vaultPoll = vault, 10*time.Millisecond
	t.Cleanup(func() { private.VaultInstance, vaultPoll = savedVault, savedPoll })

	key, err := crypto.GenerateKey()
	require.NoError(t, err)
	sender := crypto.PubkeyToAddress(key.PublicKey)
	config := *params.TestChainConfig
	config.IsSmilo, config.IsGas = true, false
	gspec := &Genesis{Config: &config, Alloc: GenesisAlloc{sender: {Balance: big.NewInt(1000000)}}}

	newDB := func() (ethdb.Database, *types.Block) {
		db := rawdb.NewMemoryDatabase()
		genesis := gspec.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
		sdb := state.NewDatabase(triedb.NewDatabase(db, triedb.HashDefaults), nil)
		privateState, err := state.New(types.EmptyRootHash, sdb)
		require.NoError(t, err)
		// PUSH1 0 CALLDATALOAD PUSH1 0 SSTORE
		privateState.SetCode(vaultContract, common.FromHex("0x600035600055"))
		privateState.SetNonce(vaultContract, 1)
		root, err := privateState.Commit(0, true)
		require.NoError(t, err)
		require.NoError(t, sdb.TrieDB().Commit(root, false))
		require.NoError(t, WritePrivateStateRoot(db, genesis.Root(), root))
		return db, genesis
	}

	genDB, genesis := newDB()
	blocks, _ := GenerateChain(&config, genesis, ethash.NewFaker(), genDB, 1, func(_ int, block *BlockGen) {
		tx := types.NewTransaction(0, vaultContract, new(big.Int), 100000, new(big.Int), []byte{1, 2, 3})
		tx.SetPrivate()
		tx, err := types.SignTx(tx, types.QuorumPrivateTxSigner{}, key)
		require.NoError(t, err)
		block.AddTx(tx)
	})
	db, _ := newDB()
	chain, err := NewBlockChain(db, nil, &config, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
	require.NoError(t, err)
	t.Cleanup(chain.Stop)
	return chain, blocks, vault
}

// storedByTheParty is what the private contract holds after the block.
func storedByTheParty(t *testing.T, chain *BlockChain, block *types.Block) common.Hash {
	_, privateState, err := chain.StateAt(block.Root())
	require.NoError(t, err)
	return privateState.GetState(vaultContract, common.Hash{})
}

// waits runs an import which has to wait for the vault, and returns its result
// when it ends.
func waits(t *testing.T, chain *BlockChain, vault *downVault, insert func() error) chan error {
	vault.down.Store(true)
	done := make(chan error, 1)
	go func() { done <- insert() }()
	require.Eventually(t, func() bool { return vault.asked.Load() > 3 }, 10*time.Second, 5*time.Millisecond, "the vault is asked again and again")
	select {
	case err := <-done:
		t.Fatalf("the import ended while the vault was down: %v", err)
	default:
	}
	assert.Zero(t, chain.CurrentBlock().Number.Uint64())
	assert.Empty(t, rawdb.ReadAllBadBlocks(chain.db), "a block which cannot be executed now is not bad")

	// no lock of the chain is held while it waits: peers are answered
	answered := make(chan struct{})
	go func() {
		maxNonCanonical := uint64(100)
		chain.GetAncestor(chain.Genesis().Hash(), 0, 0, &maxNonCanonical)
		chain.chainmu.Lock()
		chain.chainmu.Unlock() //nolint:staticcheck
		close(answered)
	}()
	select {
	case <-answered:
	case <-time.After(5 * time.Second):
		t.Fatal("the chain is locked while the import waits")
	}
	return done
}

func ended(t *testing.T, done chan error) error {
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		t.Fatal("the import did not end")
		return nil
	}
}

func TestImportWaitsForTheVault(t *testing.T) {
	chain, blocks, vault := vaultChain(t)
	done := waits(t, chain, vault, func() error { _, err := chain.InsertChain(blocks); return err })

	vault.down.Store(false)
	require.NoError(t, ended(t, done))
	assert.Equal(t, blocks[0].Hash(), chain.CurrentBlock().Hash())
	assert.Equal(t, common.BytesToHash(vaultPayload), storedByTheParty(t, chain, blocks[0]))
}

func TestImportWithoutSetHeadWaitsForTheVault(t *testing.T) {
	chain, blocks, vault := vaultChain(t)
	done := waits(t, chain, vault, func() error { return chain.InsertBlockWithoutSetHead(blocks[0]) })

	vault.down.Store(false)
	require.NoError(t, ended(t, done))
	_, err := chain.SetCanonical(blocks[0])
	require.NoError(t, err)
	assert.Equal(t, common.BytesToHash(vaultPayload), storedByTheParty(t, chain, blocks[0]))
}

// A wait ends when the chain stops, when `geth import` is interrupted, and when a sync which is cancelled interrupts
// insertions and waits for its import (debug_setHead does that).
func TestStopEndsTheWaitForTheVault(t *testing.T) {
	for name, stop := range map[string]func(*BlockChain){
		"StopInsert":      func(chain *BlockChain) { chain.StopInsert() },
		"Stop":            func(chain *BlockChain) { chain.Stop() },
		"EndVaultWait":    func(chain *BlockChain) { chain.EndVaultWait() },
		"InterruptInsert": func(chain *BlockChain) { chain.InterruptInsert(true) },
	} {
		t.Run(name, func(t *testing.T) {
			chain, blocks, vault := vaultChain(t)
			done := waits(t, chain, vault, func() error { _, err := chain.InsertChain(blocks); return err })

			stopped := make(chan struct{})
			go func() { stop(chain); close(stopped) }()
			assert.Equal(t, errInsertionInterrupted, ended(t, done))
			select {
			case <-stopped:
			case <-time.After(10 * time.Second):
				t.Fatal("the stop did not end")
			}
			assert.Empty(t, rawdb.ReadAllBadBlocks(chain.db))
		})
	}
}

// The engines which execute a proposal to verify it (ExecuteProposal) refuse one with a private transaction while the
// vault cannot be asked, without taking it for a bad block.
func TestAProposalIsNotVerifiedWhileTheVaultIsDown(t *testing.T) {
	chain, blocks, vault := vaultChain(t)
	vault.down.Store(true)

	_, err := chain.ExecuteProposal(blocks[0], nil)
	require.True(t, private.Unreachable(err), "have %v", err)
	assert.Empty(t, rawdb.ReadAllBadBlocks(chain.db))

	vault.down.Store(false)
	_, err = chain.ExecuteProposal(blocks[0], nil)
	require.NoError(t, err)
}
