package core

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/golang/mock/gomock"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/interfaces"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
	"go-smilo/src/blockchain/smilobft/core/types"
)

type memWAL struct {
	state   *WALState
	saves   int
	failOn  int // the save which fails (1-based), 0 never
	loadErr error
}

func (m *memWAL) Load() (*WALState, error) {
	if m.loadErr != nil {
		return nil, m.loadErr
	}
	if m.state == nil {
		return nil, nil
	}
	cp := *m.state
	cp.Signed = append([]WALSigned(nil), m.state.Signed...)
	return &cp, nil
}

func (m *memWAL) Save(s *WALState) error {
	m.saves++
	if m.failOn != 0 && m.saves == m.failOn {
		return errors.New("disk full")
	}
	cp := *s
	cp.Signed = append([]WALSigned(nil), s.Signed...)
	m.state = &cp
	return nil
}

func walCore(t *testing.T, w WAL) (*ConsensusENV, *Core) {
	e := NewConsensusEnv(t, nil)
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	e.setupCore(interfaces.NewMockBackend(ctrl), e.clientAddress)
	e.core.SetWAL(w)
	return e, e.core
}

// A node signs one value for a (round, kind) of a height: another is refused and the first can be sent again; a new height starts empty.
func TestWALOneValueForEachRoundAndKind(t *testing.T) {
	w := &memWAL{}
	_, c := walCore(t, w)
	c.walNewHeight()
	a, b := common.HexToHash("0xaa"), common.HexToHash("0xbb")
	require.True(t, c.walGuard(0, message.PrevoteCode, a))
	require.True(t, c.walGuard(0, message.PrevoteCode, a), "the same value again is a resend")
	require.False(t, c.walGuard(0, message.PrevoteCode, b), "another value in the same round and kind")
	require.True(t, c.walGuard(0, message.PrecommitCode, b), "another kind is another message")
	require.True(t, c.walGuard(1, message.PrevoteCode, b), "another round is another message")
	require.True(t, c.walGuard(0, message.ProposalCode, a))
	require.False(t, c.walGuard(0, message.ProposalCode, b))
	require.Len(t, w.state.Signed, 4)
}

// A restart in the middle of a height takes the signed messages and the lock back: the node cannot sign another value at the
// round, and the lock rules see the lock.
func TestWALRestartKeepsTheSignedAndTheLock(t *testing.T) {
	w := &memWAL{}
	e, c := walCore(t, w)
	c.walNewHeight()
	h := common.HexToHash("0xaa")
	require.True(t, c.walGuard(2, message.PrecommitCode, h))
	block := types.NewBlockWithHeader(&types.Header{Number: new(big.Int).Set(e.curHeight), Extra: []byte("locked")})
	c.lockedValue, c.lockedRound = block, 2
	c.validValue, c.validRound = block, 2
	c.walSaveLocks()
	saved := *w.state

	// the process restarts: a new core with the same log, at the same height
	_, c2 := walCore(t, &memWAL{state: &saved})
	c2.setHeight(e.curHeight)
	c2.walNewHeight()
	require.Equal(t, int64(2), c2.lockedRound)
	require.Equal(t, int64(2), c2.validRound)
	require.NotNil(t, c2.lockedValue)
	require.Equal(t, block.Hash(), c2.lockedValue.Hash(), "the locked block comes back")
	require.Equal(t, block.Hash(), c2.validValue.Hash())
	require.False(t, c2.walGuard(2, message.PrecommitCode, common.HexToHash("0xbb")), "the node signed another value at this round before it restarted")
	require.True(t, c2.walGuard(2, message.PrecommitCode, h))

	// the log of another height is not taken: it is the log of a height which is decided
	_, c3 := walCore(t, &memWAL{state: &WALState{Height: e.curHeight.Uint64() - 1, LockedRound: 6, ValidRound: 6, Signed: []WALSigned{{Round: 0, Code: message.PrevoteCode, Value: h}}}})
	c3.setHeight(e.curHeight)
	c3.lockedRound, c3.validRound = -1, -1
	c3.walNewHeight()
	require.Equal(t, int64(-1), c3.lockedRound)
	require.True(t, c3.walGuard(0, message.PrevoteCode, common.HexToHash("0xcc")), "a new height signs freely")
}

// A log which cannot be read or written stops the node from signing: a node which cannot remember must not sign.
func TestWALBrokenLogSignsNothing(t *testing.T) {
	_, c := walCore(t, &memWAL{loadErr: errors.New("corrupt")})
	c.walNewHeight()
	require.False(t, c.walGuard(0, message.PrevoteCode, common.HexToHash("0x01")))

	// the write of the empty state fails
	_, c = walCore(t, &memWAL{failOn: 1})
	c.walNewHeight()
	require.False(t, c.walGuard(0, message.PrevoteCode, common.HexToHash("0x01")))

	// a write which fails when a message is signed: the message is not signed and not remembered
	w := &memWAL{failOn: 2}
	_, c = walCore(t, w)
	c.walNewHeight()
	require.False(t, c.walGuard(0, message.PrevoteCode, common.HexToHash("0x01")))
	require.Empty(t, c.walState.Signed)
	require.True(t, c.walGuard(0, message.PrevoteCode, common.HexToHash("0x02")), "the next write works: the first value was never signed")

	// no log, no guard (the copy of Tendermint runs as before)
	_, c = walCore(t, nil)
	c.wal = nil
	require.True(t, c.walGuard(0, message.PrevoteCode, common.HexToHash("0x01")))
	require.True(t, c.walGuard(0, message.PrevoteCode, common.HexToHash("0x02")))
}
