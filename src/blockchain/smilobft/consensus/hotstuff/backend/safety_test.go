package backend

import (
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// A validator which has blocks and no safety file does not start; the file hotstuff-rejoin lets it start once. The first
// start of a validator, and a node which is not one, write an empty record.
func TestLostSafetyData(t *testing.T) {
	c := newChain(t, 4)
	cfg := &params.HotStuffConfig{BlockPeriod: 1}
	stranger, _ := crypto.GenerateKey()

	// a chain at its genesis: the first start
	dir := t.TempDir()
	path := filepath.Join(dir, "hotstuff-safety")
	newAt(t, cfg, c.keys[0], c.engine.db, path)
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("no record written at the first start: %v", err)
	}

	block := c.next(t, c.chain.Genesis())
	if _, err := c.chain.InsertChain(types.Blocks{sealed(t, block, c.seals(block, 0, 0, 1, 2), 0)}); err != nil {
		t.Fatal(err)
	}
	// the record of the first start is there: a restart goes on
	newAt(t, cfg, c.keys[0], c.engine.db, path)

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := New(cfg, c.keys[0], c.engine.db, &vm.Config{}, path); !errors.Is(err, ErrLostSafety) {
		t.Fatalf("a validator which lost its safety data: %v", err)
	}
	if _, err := os.Stat(path); err == nil {
		t.Fatal("the refused start wrote a record: the next start would pass")
	}
	rejoin := filepath.Join(dir, "hotstuff-rejoin")
	if err := os.WriteFile(rejoin, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	newAt(t, cfg, c.keys[0], c.engine.db, path)
	if _, err := os.Stat(rejoin); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the rejoin file is still there: %v", err)
	}
	// it worked once
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if _, err := New(cfg, c.keys[0], c.engine.db, &vm.Config{}, path); !errors.Is(err, ErrLostSafety) {
		t.Fatalf("a second loss: %v", err)
	}

	// a node which is not a validator of the head, on a database which a validator had: nothing of its own is lost there
	voting := &params.HotStuffConfig{BlockPeriod: 1, ValidatorVoteBlock: big.NewInt(1)}
	other := filepath.Join(t.TempDir(), "hotstuff-safety")
	newAt(t, voting, stranger, c.engine.db, other)
	// the same node had a safety file, which is gone. Where the validators vote it may be one at the height it votes in next;
	// where they do not it starts, as it did before
	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}
	if _, err := New(voting, stranger, c.engine.db, &vm.Config{}, other); !errors.Is(err, ErrLostSafety) {
		t.Fatalf("a node which lost its file: %v", err)
	}
	newAt(t, cfg, stranger, c.engine.db, other)
	// with the file of another key it is not lost: a node whose key changed, and which is not a validator, starts
	changed, _ := crypto.GenerateKey()
	newAt(t, cfg, changed, c.engine.db, other)
	// an empty database, a new node
	newAt(t, cfg, c.keys[0], rawdb.NewMemoryDatabase(), filepath.Join(t.TempDir(), "hotstuff-safety"))
}
