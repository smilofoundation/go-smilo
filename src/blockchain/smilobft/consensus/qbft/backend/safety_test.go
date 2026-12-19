package backend

import (
	"crypto/ecdsa"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"

	qbftCore "go-smilo/src/blockchain/smilobft/consensus/qbft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
)

func newAt(t *testing.T, cfg *params.QBFTConfig, key *ecdsa.PrivateKey, db ethdb.Database, path string) *Backend {
	t.Helper()
	b, err := New(cfg, key, db, &vm.Config{}, path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A validator which had a safety file and lost it does not start; the file qbft-rejoin lets it start once. A database
// without the marker (a release before the file, or a new node) starts, and writes an empty record.
func TestLostSafetyData(t *testing.T) {
	c := newChain(t, 4)
	cfg := &params.QBFTConfig{BlockPeriod: 1}
	stranger, _ := crypto.GenerateKey()
	db := c.engine.db

	block := c.next(t, c.chain.Genesis())
	if _, err := c.chain.InsertChain(types.Blocks{sealed(t, block, c.seals(block, 0, 0, 1, 2), 0)}); err != nil {
		t.Fatal(err)
	}

	// the upgrade: blocks, no file, no marker
	dir := t.TempDir()
	path := filepath.Join(dir, "qbft-safety")
	b := newAt(t, cfg, c.keys[0], db, path)
	if data, err := b.LoadState(); err != nil || string(data) != string(qbftCore.EmptyRecord()) {
		t.Fatalf("%x %v", data, err)
	}
	newAt(t, cfg, c.keys[0], db, path) // a restart

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := New(cfg, c.keys[0], db, &vm.Config{}, path); !errors.Is(err, ErrLostSafety) {
		t.Fatalf("a validator which lost its safety data: %v", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("the refused start wrote a record: the next start would pass")
	}
	rejoin := filepath.Join(dir, "qbft-rejoin")
	if err := os.WriteFile(rejoin, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	newAt(t, cfg, c.keys[0], db, path)
	if _, err := os.Stat(rejoin); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the rejoin file is still there: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := New(cfg, c.keys[0], db, &vm.Config{}, path); !errors.Is(err, ErrLostSafety) {
		t.Fatalf("a second loss: %v", err)
	}

	// a node which is not a validator of the head, on a database which a validator had: nothing of its own is lost there
	voting := &params.QBFTConfig{BlockPeriod: 1, ValidatorVoteBlock: big.NewInt(1)}
	gone := filepath.Join(t.TempDir(), "qbft-safety")
	newAt(t, voting, stranger, db, gone)
	// the same node had a safety file, which is gone. Where the validators vote it may be one at the height it signs next;
	// where they do not it starts, as it did before
	if err := os.Remove(gone); err != nil {
		t.Fatal(err)
	}
	if _, err := New(voting, stranger, db, &vm.Config{}, gone); !errors.Is(err, ErrLostSafety) {
		t.Fatalf("a node which lost its file: %v", err)
	}
	newAt(t, cfg, stranger, db, gone)
	// with the file of another key it is not lost: a node whose key changed, and which is not a validator, starts
	other := filepath.Join(t.TempDir(), "qbft-safety")
	newAt(t, cfg, stranger, rawdb.NewMemoryDatabase(), other)
	changed, _ := crypto.GenerateKey()
	newAt(t, voting, changed, db, other)
	if _, err := New(voting, changed, db, &vm.Config{}, other); err != nil {
		t.Fatalf("a node with another key: %v", err)
	}
	// a new database
	newAt(t, cfg, c.keys[0], rawdb.NewMemoryDatabase(), filepath.Join(t.TempDir(), "qbft-safety"))
	// a place which cannot be written
	if _, err := New(cfg, c.keys[0], rawdb.NewMemoryDatabase(), &vm.Config{}, filepath.Join(t.TempDir(), "no", "such", "file")); err == nil {
		t.Fatal("a node started with a safety file which can not be written")
	}
}

// Without a data directory the safety data is in memory.
func TestSafetyDataInMemory(t *testing.T) {
	c := newChain(t, 4)
	if data, err := c.engine.LoadState(); data != nil || err != nil {
		t.Fatalf("%x %v", data, err)
	}
	if err := c.engine.SaveState([]byte("x")); err != nil {
		t.Fatal(err)
	}
	if data, _ := c.engine.LoadState(); string(data) != "x" {
		t.Fatalf("%q", data)
	}
}

// A file without the marker (a crash between the two writes) is marked at the next start: its loss is refused too.
func TestAFileWithoutMarkerIsMarked(t *testing.T) {
	c := newChain(t, 4)
	cfg := &params.QBFTConfig{BlockPeriod: 1}
	block := c.next(t, c.chain.Genesis())
	if _, err := c.chain.InsertChain(types.Blocks{sealed(t, block, c.seals(block, 0, 0, 1, 2), 0)}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "qbft-safety")
	if err := os.WriteFile(path, qbftCore.EmptyRecord(), 0o600); err != nil {
		t.Fatal(err)
	}
	newAt(t, cfg, c.keys[0], c.engine.db, path)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := New(cfg, c.keys[0], c.engine.db, &vm.Config{}, path); !errors.Is(err, ErrLostSafety) {
		t.Fatalf("%v", err)
	}
}
