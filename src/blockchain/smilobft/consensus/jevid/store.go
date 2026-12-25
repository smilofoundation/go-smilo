package jevid

import (
	"encoding/json"
	"slices"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"

	"go-smilo/src/blockchain/smilobft/ethdb"
)

// The store is bounded, and so is the share of one validator: a faulty one can not push out the evidence against another.
const (
	MaxEvidence             = 256
	MaxEvidencePerValidator = 16
	// flushEvery is how soon after an Add the list is written: Add never waits for the disk (it is called with the lock of the
	// core), and many Adds are one write.
	flushEvery = time.Second
	// MaxEntryBytes is the size of the headers, signatures and certificates of one entry which is kept: a header may carry up to
	// about 100 KiB of extra data, and 256 entries of that would be a database value of many MiB written every second.
	MaxEntryBytes = 256 << 10
)

// Store keeps the evidence of a node: in memory, newest last, and in the chain database under a key.
type Store struct {
	db     ethdb.KeyValueStore
	key    []byte
	logger log.Logger

	mu    sync.RWMutex
	all   []*Evidence
	timer *time.Timer

	// writing makes a write of the list wait for the one before it: the older list never ends up over the newer one
	writing sync.Mutex
}

func (e *Evidence) size() (n int) {
	for i := 0; i < 2; i++ {
		n += len(e.Headers[i]) + len(e.Sigs[i]) + len(e.QCs[i])
	}
	return n
}

// NewStore reads what the database has under the key; what cannot be read is started again.
func NewStore(db ethdb.KeyValueStore, key []byte, logger log.Logger) *Store {
	s := &Store{db: db, key: key, logger: logger}
	if ok, err := db.Has(key); err == nil && ok {
		data, err := db.Get(key)
		if err == nil {
			err = json.Unmarshal(data, &s.all)
		}
		if err != nil {
			logger.Error("The stored evidence can not be read, it is started again", "err", err)
			s.all = nil
		}
	}
	return s
}

func same(a, b *Evidence) bool {
	return a.Kind == b.Kind && a.Round == b.Round && slices.Equal(a.Validators, b.Validators)
}

func (s *Store) count(v common.Address) (n int) {
	for _, e := range s.all {
		if slices.Contains(e.Validators, v) {
			n++
		}
	}
	return n
}

// Wanted tells whether evidence of this kind, round and validators would be kept: false for what the store has already, and for
// validators which all have their share. The core asks before it pays for Check.
func (s *Store) Wanted(kind string, round uint64, validators []common.Address) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	probe := &Evidence{Kind: kind, Round: round, Validators: validators}
	if slices.ContainsFunc(s.all, func(o *Evidence) bool { return same(o, probe) }) {
		return false
	}
	for _, v := range validators {
		if s.count(v) < MaxEvidencePerValidator {
			return true
		}
	}
	return len(validators) == 0
}

// Add keeps the evidence (which the caller checked). False when the store has it, or its validators are all at their share.
func (s *Store) Add(e *Evidence) bool {
	if e.size() > MaxEntryBytes {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if slices.ContainsFunc(s.all, func(o *Evidence) bool { return same(o, e) }) {
		return false
	}
	full := len(e.Validators) > 0
	for _, v := range e.Validators {
		if s.count(v) < MaxEvidencePerValidator {
			full = false
		}
	}
	if full {
		return false
	}
	s.all = append(s.all, e)
	if len(s.all) > MaxEvidence {
		// the oldest of the validator with most entries goes
		counts := map[common.Address]int{}
		for _, o := range s.all {
			for _, v := range o.Validators {
				counts[v]++
			}
		}
		worst, most := -1, 0
		for i := range s.all[:len(s.all)-1] {
			for _, v := range s.all[i].Validators {
				if n := counts[v]; n > most {
					worst, most = i, n
				}
			}
		}
		if worst < 0 {
			worst = 0
		}
		s.all = slices.Delete(s.all, worst, worst+1)
	}
	if s.timer == nil {
		s.timer = time.AfterFunc(flushEvery, s.flush)
	}
	return true
}

// All is a copy of the list, newest last.
func (s *Store) All() []*Evidence {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.all)
}

func (s *Store) flush() {
	// one write at a time, each of the list as it is when the write starts
	s.writing.Lock()
	defer s.writing.Unlock()
	s.mu.Lock()
	s.timer = nil
	list := slices.Clone(s.all) // the entries are never changed after Add
	s.mu.Unlock()
	data, err := json.Marshal(list)
	if err == nil {
		err = s.db.Put(s.key, data)
	}
	if err != nil {
		s.logger.Error("The evidence can not be stored", "err", err)
	}
}

// Close writes what is not written. The store can be used again (an engine which stops and starts).
func (s *Store) Close() {
	s.mu.Lock()
	pending := s.timer != nil
	if pending {
		s.timer.Stop()
	}
	s.mu.Unlock()
	if pending {
		s.flush()
	}
}
