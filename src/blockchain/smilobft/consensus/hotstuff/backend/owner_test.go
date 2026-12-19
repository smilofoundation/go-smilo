package backend

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"

	hsCore "go-smilo/src/blockchain/smilobft/consensus/hotstuff/core"
	"go-smilo/src/blockchain/smilobft/consensus/safetyfile"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// recordOfHeight is a safety record of the height, as the core writes it.
func recordOfHeight(t *testing.T, height uint64) []byte {
	t.Helper()
	data, err := rlp.EncodeToBytes([]interface{}{[]interface{}{height, uint64(0), uint64(1), common.Hash{}}, []interface{}{}, []byte{}, []interface{}{}, []byte{}})
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := hsCore.RecordHeight(data); !ok || got != height {
		t.Fatalf("the record of the test has the height %d, %v", got, ok)
	}
	return data
}

// The file of another key or of another chain is not the safety data of this validator; a file of a release before (no
// owner) is taken as it is; the rejoin file does not throw away a file which is good.
func TestSafetyFileOfAnother(t *testing.T) {
	c := newChain(t, 4)
	cfg := &params.HotStuffConfig{BlockPeriod: 1}
	db := c.engine.db
	block := c.next(t, c.chain.Genesis())
	if _, err := c.chain.InsertChain(types.Blocks{sealed(t, block, c.seals(block, 0, 0, 1, 2), 0)}); err != nil {
		t.Fatal(err)
	}
	genesis := rawdb.ReadCanonicalHash(db, 0)
	me := safetyfile.Owner{Genesis: genesis, Validator: c.addrs[0]}
	other, _ := crypto.GenerateKey()

	dir := t.TempDir()
	path := filepath.Join(dir, "hotstuff-safety")
	write := func(content []byte) {
		t.Helper()
		if err := os.WriteFile(path, content, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// a database which has had a file (the marker of QBFT)
	write(safetyfile.Wrap(me, recordOfHeight(t, 2)))
	b := newAt(t, cfg, c.keys[0], db, path)
	if data, err := b.LoadState(); err != nil || string(data) != string(recordOfHeight(t, 2)) {
		t.Fatalf("the own file: %x %v", data, err)
	}
	for name, owner := range map[string]safetyfile.Owner{
		"another key":   {Genesis: genesis, Validator: crypto.PubkeyToAddress(other.PublicKey)},
		"another chain": {Genesis: common.Hash{8}, Validator: c.addrs[0]},
	} {
		write(safetyfile.Wrap(owner, recordOfHeight(t, 2)))
		if _, err := New(cfg, c.keys[0], db, &vm.Config{}, path); !errors.Is(err, ErrLostSafety) {
			t.Fatalf("%s: %v", name, err)
		}
		// on a new chain the validator starts, with data of its own
		empty := rawdb.NewMemoryDatabase()
		rawdb.WriteCanonicalHash(empty, genesis, 0)
		fresh := newAt(t, cfg, c.keys[0], empty, path)
		if data, _ := fresh.LoadState(); string(data) != string(hsCore.EmptyRecord()) {
			t.Fatalf("%s: the record was taken: %x", name, data)
		}
	}

	// a file of a release before, without an owner
	write(recordOfHeight(t, 2))
	if data, _ := newAt(t, cfg, c.keys[0], db, path).LoadState(); string(data) != string(recordOfHeight(t, 2)) {
		t.Fatalf("a bare record: %x", data)
	}

	rejoin := filepath.Join(dir, "hotstuff-rejoin")
	for _, c2 := range []struct {
		height uint64
		keeps  bool
	}{{2, true}, {1, true}, {3, false}, {900, false}} {
		write(safetyfile.Wrap(me, recordOfHeight(t, c2.height)))
		if err := os.WriteFile(rejoin, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		data, _ := newAt(t, cfg, c.keys[0], db, path).LoadState()
		want := recordOfHeight(t, c2.height)
		if !c2.keeps {
			want = hsCore.EmptyRecord()
		}
		if string(data) != string(want) {
			t.Fatalf("rejoin with the record of height %d above a head of 1: %x", c2.height, data)
		}
		if _, err := os.Stat(rejoin); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the rejoin file is still there: %v", err)
		}
	}
}
