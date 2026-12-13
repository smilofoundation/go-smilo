package draw

import (
	"encoding/binary"
	"errors"
	"fmt"
	"sort"
	"testing"

	"github.com/stretchr/testify/require"
)

func ticketKeys(n int) [][]byte {
	keys := make([][]byte, n)
	for i := range keys {
		keys[i] = append([]byte("key-"), fmt.Sprint(i)...)
	}
	return keys
}

func TestSelectBasics(t *testing.T) {
	keys := ticketKeys(50)
	var seed Seed
	seed[0] = 1
	a, err := Select(seed, keys, 10)
	require.NoError(t, err)
	require.Len(t, a, 10)
	// deterministic, and distinct places
	b, _ := Select(seed, keys, 10)
	require.Equal(t, a, b)
	seen := map[int]bool{}
	for _, i := range a {
		require.False(t, seen[i])
		seen[i] = true
	}
	// another seed, another committee
	seed[0] = 2
	c, _ := Select(seed, keys, 10)
	require.NotEqual(t, a, c)
	// the whole list when m is not below the number of keys, nothing for 0
	all, _ := Select(seed, keys, 50)
	require.Len(t, all, 50)
	more, _ := Select(seed, keys, 500)
	require.Equal(t, all, more)
	none, _ := Select(seed, keys, 0)
	require.Empty(t, none)
	empty, _ := Select(seed, nil, 5)
	require.Empty(t, empty)
	// refusals
	_, err = Select(seed, keys, -1)
	require.True(t, errors.Is(err, ErrSize))
	_, err = Select(seed, [][]byte{[]byte("a"), []byte("a")}, 1)
	require.True(t, errors.Is(err, ErrDuplicateKey))
	_, err = Select(seed, [][]byte{[]byte("a"), {}}, 1)
	require.True(t, errors.Is(err, ErrEmptyKey))
	// the order is the order of the tickets
	seed[0] = 1
	ordered, _ := Select(seed, keys, 10)
	for i := 1; i < len(ordered); i++ {
		ta, tb := ticketOf(seed, keys[ordered[i-1]]), ticketOf(seed, keys[ordered[i]])
		require.True(t, string(ta[:]) < string(tb[:]), "the chosen keys are in the order of their tickets")
	}
	// and the chosen ones have smaller tickets than the ones which were left
	last := ticketOf(seed, keys[ordered[len(ordered)-1]])
	in := map[int]bool{}
	for _, i := range ordered {
		in[i] = true
	}
	for i, k := range keys {
		if !in[i] {
			tk := ticketOf(seed, k)
			require.True(t, string(tk[:]) > string(last[:]), "a key which is not chosen has a larger ticket")
		}
	}
}

// A key which leaves changes at most one place, and a key which comes in as well: the property the draw by position of a list does not have.
func TestSelectIsStableWhenAKeyChanges(t *testing.T) {
	var seed Seed
	binary.BigEndian.PutUint64(seed[:], 77)
	keys := ticketKeys(200)
	base, _ := Select(seed, keys, 30)
	chosen := map[string]bool{}
	for _, i := range base {
		chosen[string(keys[i])] = true
	}
	// remove each key of the list in turn: the committee loses that key (if it was in) and gains one, the others stay
	for r := 0; r < len(keys); r += 7 {
		rest := append(append([][]byte{}, keys[:r]...), keys[r+1:]...)
		got, err := Select(seed, rest, 30)
		require.NoError(t, err)
		kept := 0
		for _, i := range got {
			if chosen[string(rest[i])] {
				kept++
			}
		}
		if chosen[string(keys[r])] {
			require.Equal(t, 29, kept, "removing a chosen key keeps the 29 others")
		} else {
			require.Equal(t, 30, kept, "removing a key which was not chosen changes nothing")
		}
	}
	// a key which comes in
	more := append(append([][]byte{}, keys...), []byte("newcomer"))
	got, _ := Select(seed, more, 30)
	kept := 0
	for _, i := range got {
		if chosen[string(more[i])] {
			kept++
		}
	}
	require.GreaterOrEqual(t, kept, 29)
}

// Each key is chosen with the probability m/n: over many seeds the counts are near the expectation (a loose bound, not a statistical test).
func TestSelectIsFair(t *testing.T) {
	keys := ticketKeys(20)
	counts := make([]int, len(keys))
	const rounds, m = 4000, 5
	for r := 0; r < rounds; r++ {
		var seed Seed
		binary.BigEndian.PutUint64(seed[:], uint64(r))
		got, err := Select(seed, keys, m)
		require.NoError(t, err)
		for _, i := range got {
			counts[i]++
		}
	}
	want := rounds * m / len(keys) // 1000
	sort.Ints(counts)
	require.Greater(t, counts[0], want*85/100, "the least chosen key: %v", counts)
	require.Less(t, counts[len(counts)-1], want*115/100, "the most chosen key: %v", counts)
}
