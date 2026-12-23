package relay

import (
	"encoding/binary"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
)

func h(n uint64) common.Hash {
	var out common.Hash
	binary.BigEndian.PutUint64(out[24:], n)
	return out
}

var (
	alice = common.Address{1}
	bob   = common.Address{2}
	t0    = time.Unix(1000, 0)
)

// A message is passed on once; the same one again only after the time, and only the first of them counts against the signer.
func TestOncePerMessage(t *testing.T) {
	g := New(2 * time.Second)
	assert.True(t, g.Allow(alice, 3, 10, 10, 100, h(1), t0))
	assert.False(t, g.Allow(alice, 3, 10, 10, 100, h(1), t0.Add(time.Second)), "held back")
	assert.True(t, g.Allow(alice, 3, 10, 10, 100, h(1), t0.Add(2*time.Second)), "again after the time: a link was down")
	assert.Equal(t, 1, g.Len())

	never := New(0)
	assert.True(t, never.Allow(alice, 3, 10, 10, 100, h(1), t0))
	assert.False(t, never.Allow(alice, 3, 10, 10, 100, h(1), t0.Add(time.Hour)), "without a time the same message is never passed on again")
}

// The same message sent again for hours must not use up the count of the signer: the chain which waits for it would stop.
func TestAMessageSentAgainDoesNotCount(t *testing.T) {
	g := New(time.Second)
	for i := 0; i < 5*PerSigner; i++ {
		assert.True(t, g.Allow(alice, 3, 10, 10, 100, h(1), t0.Add(time.Duration(i)*time.Second)), "send %d", i)
	}
}

// A signer has a few different messages of a kind in a round, and no more.
func TestPerSignerBound(t *testing.T) {
	g := New(time.Second)
	for i := 0; i < PerSigner; i++ {
		assert.True(t, g.Allow(alice, 3, 10, 10, 100, h(uint64(i)), t0))
	}
	assert.False(t, g.Allow(alice, 3, 10, 10, 100, h(100), t0), "one too many")
	assert.True(t, g.Allow(bob, 3, 10, 10, 100, h(101), t0), "another signer")
	assert.True(t, g.Allow(alice, 2, 10, 10, 100, h(102), t0), "another kind")
	assert.True(t, g.Allow(alice, 3, 11, 10, 100, h(103), t0), "another round")
}

// Only the rounds near the current one are passed on.
func TestWindow(t *testing.T) {
	g := New(time.Second)
	assert.False(t, g.Allow(alice, 3, 8, 10, 1, h(1), t0), "two rounds back")
	assert.True(t, g.Allow(alice, 3, 9, 10, 1, h(2), t0), "the round before")
	assert.True(t, g.Allow(alice, 3, 10+Window, 10, 1, h(3), t0), "the last round in reach")
	assert.False(t, g.Allow(alice, 3, 10+Window+1, 10, 1, h(4), t0), "too far ahead")
	var nilGate *Gate
	assert.False(t, nilGate.Allow(alice, 3, 10, 10, 1, h(5), t0), "no gate passes nothing on")
	assert.Equal(t, 0, nilGate.Len())
	nilGate.Prune(5)
}

// A faulty leader which signs many big proposals is passed on for a budget of bytes, and the votes and timeouts of the round (and
// the proposals of the others) are still passed on after it.
func TestByteBudgetIsForOneSigner(t *testing.T) {
	g := New(time.Second)
	const size = 9 << 20
	var passed int
	for i := 0; i < 20; i++ {
		if g.Allow(alice, 1, 10, 10, size, h(uint64(i)), t0) {
			passed++
		}
	}
	assert.Equal(t, MaxBytes/size, passed)
	assert.True(t, g.Allow(alice, 2, 10, 10, 200, h(1000), t0), "a vote of the same validator in the same round")
	assert.True(t, g.Allow(bob, 2, 10, 10, 200, h(1001), t0), "a timeout of another validator")
	assert.True(t, g.Allow(bob, 1, 10, 10, size, h(1002), t0), "a proposal of another validator")
	assert.True(t, g.Allow(alice, 1, 11, 10, size, h(1003), t0), "the next round has its own budget")
}

// A message which nobody signed (a TC, an answer) is not counted against a signer, so what a faulty validator makes of real
// signatures cannot use up the place of the one which is needed.
func TestTheZeroSignerHasNoCount(t *testing.T) {
	g := New(time.Second)
	for i := 0; i < 5*PerSigner; i++ {
		assert.True(t, g.Allow(common.Address{}, 4, 10, 10, 100, h(uint64(i)), t0), "certificate %d", i)
	}
}

// The table is pruned as the round goes up, and it is bounded.
func TestPruneAndTableBound(t *testing.T) {
	g := New(time.Second)
	for i := 0; i < PerSigner; i++ {
		assert.True(t, g.Allow(alice, 3, 10, 10, 1, h(uint64(i)), t0))
	}
	assert.Equal(t, PerSigner, g.Len())
	assert.False(t, g.Allow(alice, 3, 10, 10, 1, h(99), t0))
	assert.True(t, g.Allow(bob, 3, 12, 12, 1, h(98), t0), "the round goes up: the old ones are forgotten")
	assert.Equal(t, 1, g.Len())
	assert.True(t, g.Allow(alice, 3, 12, 12, 1, h(97), t0), "and the count of the old round with them")

	// many signers: the table stops growing at its bound
	big := New(time.Second)
	for i := 0; i < MaxEntries+10; i++ {
		var a common.Address
		binary.BigEndian.PutUint64(a[:8], uint64(i))
		big.Allow(a, 3, 10, 10, 1, h(uint64(i)+1000), t0)
	}
	assert.LessOrEqual(t, big.Len(), MaxEntries)
}
