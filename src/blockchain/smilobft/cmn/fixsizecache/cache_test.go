package fixsizecache

import (
	"encoding/binary"
	"sync"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

// hashOf makes a key of a number, with the number in the first bytes, which HashKey takes the bucket of.
func hashOf(i uint64) common.Hash {
	var h common.Hash
	binary.BigEndian.PutUint64(h[:8], i)
	binary.BigEndian.PutUint64(h[8:16], i*7919+1)
	return h
}

func TestAddGetContainsRemove(t *testing.T) {
	c := New(11, 5, HashKey)
	for i := uint64(0); i < 20; i++ {
		c.Add(hashOf(i), i%2 == 0)
	}
	require.Equal(t, int64(20), c.Size())
	for i := uint64(0); i < 20; i++ {
		require.True(t, c.Contains(hashOf(i)))
		value, ok := c.Get(hashOf(i))
		require.True(t, ok)
		require.Equal(t, i%2 == 0, value)
	}
	require.False(t, c.Contains(hashOf(1000)))
	_, ok := c.Get(hashOf(1000))
	require.False(t, ok)

	c.Remove(hashOf(3))
	require.False(t, c.Contains(hashOf(3)))
	require.Equal(t, int64(19), c.Size())
	// removing what is not there changes nothing
	c.Remove(hashOf(3))
	require.Equal(t, int64(19), c.Size())
	require.Len(t, c.Keys(), 19)
}

// A full bucket forgets its oldest entry, and only that one.
func TestFullBucketForgetsTheOldest(t *testing.T) {
	// one bucket of 3 entries: everything is in it
	c := New(1, 3, HashKey)
	for i := uint64(1); i <= 5; i++ {
		c.Add(hashOf(i), true)
	}
	require.Equal(t, int64(3), c.Size())
	require.False(t, c.Contains(hashOf(1)))
	require.False(t, c.Contains(hashOf(2)))
	for i := uint64(3); i <= 5; i++ {
		require.True(t, c.Contains(hashOf(i)), "entry %d", i)
	}
}

// Removing an entry from the middle of a bucket keeps the others, and the order in which they are forgotten.
func TestRemoveKeepsTheOthers(t *testing.T) {
	c := New(1, 4, HashKey)
	for i := uint64(1); i <= 4; i++ {
		c.Add(hashOf(i), true)
	}
	c.Remove(hashOf(2))
	for _, i := range []uint64{1, 3, 4} {
		require.True(t, c.Contains(hashOf(i)), "entry %d", i)
	}
	// two more fit; then the oldest, 1, goes first
	c.Add(hashOf(5), true)
	require.Equal(t, int64(4), c.Size())
	c.Add(hashOf(6), true)
	require.False(t, c.Contains(hashOf(1)), "the oldest entry is the first to go")
	for _, i := range []uint64{3, 4, 5, 6} {
		require.True(t, c.Contains(hashOf(i)), "entry %d", i)
	}
}

func TestPurge(t *testing.T) {
	c := New(11, 5, HashKey)
	for i := uint64(0); i < 30; i++ {
		c.Add(hashOf(i), true)
	}
	c.Purge()
	require.Equal(t, int64(0), c.Size())
	require.Empty(t, c.Keys())
	c.Add(hashOf(1), true)
	require.True(t, c.Contains(hashOf(1)))
}

// The cache is used by the goroutines of a peer and of the engine at once: run with -race.
func TestConcurrentUse(t *testing.T) {
	c := New(97, 5, HashKey)
	var wg sync.WaitGroup
	for g := uint64(0); g < 8; g++ {
		wg.Add(1)
		go func(g uint64) {
			defer wg.Done()
			for i := uint64(0); i < 2000; i++ {
				key := hashOf(g*1000 + i%50)
				c.Add(key, true)
				c.Contains(key)
				c.Get(key)
				if i%7 == 0 {
					c.Remove(key)
				}
				if i%501 == 0 {
					c.Purge()
				}
			}
		}(g)
	}
	wg.Wait()
	require.True(t, c.Size() >= 0)
}

func TestPrimes(t *testing.T) {
	require.Equal(t, uint(2), NextPrime(0))
	require.Equal(t, uint(97), NextPrime(90))
	require.Equal(t, uint(97), NextPrime(97))
	require.Equal(t, uint(89), PreviousPrime(96))
	require.Equal(t, uint(2), PreviousPrime(2))
}

func TestHashKeyUsesTheKey(t *testing.T) {
	require.NotEqual(t, HashKey(hashOf(1)), HashKey(hashOf(2)))
	require.Equal(t, HashKey(hashOf(5)), HashKey(hashOf(5)))
}
