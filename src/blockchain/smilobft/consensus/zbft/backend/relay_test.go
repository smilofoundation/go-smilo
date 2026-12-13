package backend

import (
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
)

// A peer which sends more than its budget is not relayed: the burst, the rate, a bucket for each peer.
func TestRelayBudget(t *testing.T) {
	b := newRelayBudget()
	now := time.Now()
	a, c := common.HexToAddress("0xa"), common.HexToAddress("0xc")
	for i := 0; i < int(relayBurst); i++ {
		require.True(t, b.allow(a, now), "message %d of the burst", i)
	}
	require.False(t, b.allow(a, now), "over the burst")
	require.True(t, b.allow(c, now), "another peer has its own bucket")
	// the budget comes back with time (relayRate a second)
	require.True(t, b.allow(a, now.Add(10*time.Millisecond)), "4 tokens after 10 ms")
	require.False(t, b.allow(a, now.Add(10*time.Millisecond)) && b.allow(a, now.Add(10*time.Millisecond)) &&
		b.allow(a, now.Add(10*time.Millisecond)) && b.allow(a, now.Add(10*time.Millisecond)) && b.allow(a, now.Add(10*time.Millisecond)))
	// a full second gives the burst back, never more
	for i := 0; i < int(relayBurst); i++ {
		require.True(t, b.allow(a, now.Add(10*time.Second)), "after a long wait, message %d", i)
	}
	require.False(t, b.allow(a, now.Add(10*time.Second)))
}

// The messages offered again are the ones of the heights above the head, once each, and the store is bounded.
func TestRelayStore(t *testing.T) {
	s := newRelayStore()
	mk := func(h uint64, n int) message.Msg {
		return message.Fake{FakeHeight: h, FakeHash: common.BigToHash(new(big.Int).SetInt64(int64(h*100000 + uint64(n))))}
	}
	require.Empty(t, s.pending(0))
	s.remember(mk(5, 1))
	s.remember(mk(5, 1)) // once
	s.remember(mk(5, 2))
	s.remember(mk(6, 1))
	require.Len(t, s.pending(4), 3)
	require.Len(t, s.pending(5), 1, "the heights above the head only")
	require.Empty(t, s.pending(6))
	// bounded: the oldest go
	for i := 0; i < relayKeep+10; i++ {
		s.remember(mk(7, i))
	}
	require.LessOrEqual(t, len(s.msgs), relayKeep)
	require.Len(t, s.order, len(s.msgs))
	require.Empty(t, s.pending(100))
}

// The log of the core in the database: nothing at first, then what was saved comes back, one record replaced at each write.
func TestDBWAL(t *testing.T) {
	w := newDBWAL(rawdb.NewMemoryDatabase())
	st, err := w.Load()
	require.NoError(t, err)
	require.Nil(t, st)
	want := &core.WALState{Height: 9, LockedRound: 3, ValidRound: 4, LockedBlock: []byte{1, 2, 3}, ValidBlock: []byte{},
		Signed: []core.WALSigned{{Round: 2, Code: message.PrevoteCode, Value: common.HexToHash("0xaa")}}}
	require.NoError(t, w.Save(want))
	got, err := w.Load()
	require.NoError(t, err)
	require.Equal(t, want, got)
	want.Height = 10
	want.Signed = nil
	require.NoError(t, w.Save(want))
	got, err = w.Load()
	require.NoError(t, err)
	require.Equal(t, uint64(10), got.Height)
	require.Empty(t, got.Signed)
	require.Equal(t, []byte{1, 2, 3}, got.LockedBlock)
}
