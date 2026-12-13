package backend

import (
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core"
	"go-smilo/src/blockchain/smilobft/ethdb"
)

// walKey is where the log of the height in progress is kept: one record, replaced at each write.
var walKey = []byte("zbft-wal-v1")

// dbWAL is the write-ahead log of the core (core.WAL) in the database of the node. A write is flushed to disk before it returns: the
// node signs after it.
type dbWAL struct {
	db ethdb.Database
}

func (sb *Backend) RecoveryHeight(height uint64) bool {
	return sb.zbft != nil && sb.zbft.RecoveryAtBlock(height) != nil
}

func newDBWAL(db ethdb.Database) *dbWAL { return &dbWAL{db: db} }

func (w *dbWAL) Load() (*core.WALState, error) {
	raw, err := w.db.Get(walKey)
	if err != nil || len(raw) == 0 {
		return nil, nil // none yet
	}
	var st core.WALState
	if err := rlp.DecodeBytes(raw, &st); err != nil {
		return nil, err
	}
	return &st, nil
}

func (w *dbWAL) Save(st *core.WALState) error {
	raw, err := rlp.EncodeToBytes(st)
	if err != nil {
		return err
	}
	if err := w.db.Put(walKey, raw); err != nil {
		return err
	}
	return w.db.SyncKeyValue()
}
