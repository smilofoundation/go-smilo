// Package fixsizecache is the fixed size cache of Autonity 0.14.0 (common/fixsizecache): a hash table of buckets
// with a fixed number of entries each, which overwrites the oldest entry of a full bucket. It is only used with
// hashes as keys and booleans as values (the messages a peer knows), so it is not generic here: go-smilo's
// go.mod has the language level 1.15.
package fixsizecache

import (
	"sync"
	"sync/atomic"

	"github.com/ethereum/go-ethereum/common"
)

const (
	defaultBuckets = 97
	defaultEntries = 5
)

type entry struct {
	key    common.Hash
	value  bool
	active bool
}

func (e *entry) set(key common.Hash, value bool) {
	e.active = true
	e.key = key
	e.value = value
}

type bucket struct {
	sync.RWMutex
	entries []entry // Array to store entries
	index   int
}

func newBucket(numEntries uint) *bucket {
	return &bucket{entries: make([]entry, numEntries)}
}

// Cache is a set of hashes with a value.
type Cache struct {
	buckets []*bucket
	sum32   func(common.Hash) uint
	size    int64 // accessed atomically
}

// New makes a cache of numBuckets buckets with numEntries entries; sum32 gives the bucket of a key (HashKey).
func New(numBuckets, numEntries uint, sum32 func(common.Hash) uint) *Cache {
	if numBuckets < 1 {
		numBuckets = defaultBuckets
	}
	if numEntries < 1 {
		numEntries = defaultEntries
	}

	c := &Cache{sum32: sum32}
	c.buckets = make([]*bucket, numBuckets)
	for i := range c.buckets {
		c.buckets[i] = newBucket(numEntries)
	}
	return c
}

func (c *Cache) getBucket(keysum uint) *bucket {
	return c.buckets[keysum%uint(len(c.buckets))]
}

// Add puts the key in the cache. The oldest entry of its bucket goes when the bucket is full.
func (c *Cache) Add(key common.Hash, value bool) {
	b := c.getBucket(c.sum32(key))
	b.Lock()
	defer b.Unlock()

	if !b.entries[b.index].active {
		atomic.AddInt64(&c.size, 1)
	}
	b.entries[b.index].set(key, value)
	b.index = (b.index + 1) % len(b.entries)
}

// Remove takes the key out of the cache.
func (c *Cache) Remove(key common.Hash) {
	b := c.getBucket(c.sum32(key))
	b.Lock()
	defer b.Unlock()
	for i, entry := range b.entries {
		if entry.active && entry.key == key {
			// Deactivate the entry
			b.entries[i].active = false
			atomic.AddInt64(&c.size, -1)
			if i == b.index {
				break
			}

			// Shift the subsequent entries
			for j := i; j != b.index && (j+1)%len(b.entries) != b.index; j = (j + 1) % len(b.entries) {
				nextIndex := (j + 1) % len(b.entries)
				b.entries[j] = b.entries[nextIndex]
				b.entries[nextIndex].active = false
			}

			// Update the index to point to the new position for the next entry
			b.index = (b.index - 1 + len(b.entries)) % len(b.entries)
			break
		}
	}
}

// Size is the number of entries.
func (c *Cache) Size() int64 {
	return atomic.LoadInt64(&c.size)
}

// Get returns the value of the key (as interface{}, as upstream does) and whether it is in the cache.
func (c *Cache) Get(key common.Hash) (interface{}, bool) {
	b := c.getBucket(c.sum32(key))
	b.RLock()
	defer b.RUnlock()
	for _, entry := range b.entries {
		if entry.active && entry.key == key {
			return entry.value, true
		}
	}
	return "", false
}

// Contains tells whether the key is in the cache.
func (c *Cache) Contains(key common.Hash) bool {
	b := c.getBucket(c.sum32(key))
	b.RLock()
	defer b.RUnlock()
	for _, entry := range b.entries {
		if entry.active && entry.key == key {
			return true
		}
	}
	return false
}

// Keys returns the keys of the cache.
func (c *Cache) Keys() []common.Hash {
	keys := make([]common.Hash, 0, c.Size())
	for _, b := range c.buckets {
		b.RLock()
		for _, e := range b.entries {
			if e.active {
				keys = append(keys, e.key)
			}
		}
		b.RUnlock()
	}
	return keys
}

// Purge empties the cache.
func (c *Cache) Purge() {
	for _, b := range c.buckets {
		b.Lock()
		for i := range b.entries {
			if b.entries[i].active {
				atomic.AddInt64(&c.size, -1)
			}
			b.entries[i].active = false
		}
		b.index = 0
		b.Unlock()
	}
}
