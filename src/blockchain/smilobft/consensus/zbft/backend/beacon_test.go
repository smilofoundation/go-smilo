package backend

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestRevealPoolKeepsTheFirstAndTheLatestEpochs(t *testing.T) {
	p := newRevealPool()
	require.True(t, p.add(5, 1, []byte{1}))
	require.False(t, p.add(5, 1, []byte{2}), "a second reveal of the member in the epoch is not kept")
	require.Equal(t, []byte{1}, p.get(5, 1))
	require.Nil(t, p.get(5, 2))
	require.Nil(t, p.get(6, 1))

	// what the pool gives is its own copy
	in := []byte{9, 9}
	require.True(t, p.add(5, 3, in))
	in[0] = 0
	require.True(t, bytes.Equal([]byte{9, 9}, p.get(5, 3)))

	// old epochs go: only the latest ones are kept
	for e := uint64(6); e <= 20; e++ {
		require.True(t, p.add(e, 0, []byte{byte(e)}))
	}
	require.Nil(t, p.get(5, 1), "the epoch 5 is forgotten")
	require.Equal(t, []byte{20}, p.get(20, 0))
	require.LessOrEqual(t, len(p.items), maxRevealEpochs+2)
}
