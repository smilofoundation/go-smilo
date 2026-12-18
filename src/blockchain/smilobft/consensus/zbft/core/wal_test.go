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
	block := types.NewBlockWithHeader(&types.Header{Number: new(big.Int).Set(e.curHeight), Extra: []byte("locked"), TxHash: types.EmptyTxsHash})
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

// A locked block which cannot be read back leaves no hash to hold the lock against: nothing is signed at the height,
// also after another restart, and the core does not look for the block.
func TestWALLockedBlockWhichDoesNotDecodeSignsNothing(t *testing.T) {
	w := &memWAL{}
	e, c := walCore(t, w)
	c.walNewHeight()
	state := *w.state
	state.LockedRound, state.LockedBlock = 3, []byte("junk")

	log := &memWAL{state: &state}
	for restart := 0; restart < 2; restart++ {
		_, again := walCore(t, log)
		again.setHeight(e.curHeight)
		again.walNewHeight()
		require.Equal(t, int64(-1), again.lockedRound, "restart %d", restart)
		require.False(t, again.walGuard(3, message.PrevoteCode, common.HexToHash("0x01")), "restart %d", restart)
		again.walSaveLocks()
		again.walNewHeight()
		require.False(t, again.walGuard(3, message.PrevoteCode, common.HexToHash("0x01")), "restart %d", restart)
	}
}

// A block in the log with another body than the one of its header (a release before v1.17.11.23 could write one) is not
// proposed again; the lock, which is about the hash, holds.
func TestWALValidBlockWithAnotherBodyIsDropped(t *testing.T) {
	w := &memWAL{}
	e, c := walCore(t, w)
	c.walNewHeight()
	block := types.NewBlockWithHeader(&types.Header{Number: new(big.Int).Set(e.curHeight), TxHash: types.EmptyTxsHash})
	other := block.WithBody(types.Body{Transactions: []*types.Transaction{types.NewTransaction(0, common.Address{1}, big.NewInt(1), 21000, big.NewInt(1), nil)}})
	c.lockedValue, c.lockedRound = other, 2
	c.validValue, c.validRound = other, 2
	c.walSaveLocks()
	saved := *w.state

	_, c2 := walCore(t, &memWAL{state: &saved})
	c2.setHeight(e.curHeight)
	c2.walNewHeight()
	require.Nil(t, c2.validValue)
	require.Equal(t, int64(-1), c2.validRound)
	require.Equal(t, int64(2), c2.lockedRound)
	require.Equal(t, block.Hash(), c2.lockedValue.Hash())
}

// The log of the height of a recovery fork is the old committee's: it is dropped once, the committee of the fork signs the height afresh,
// and its own log is kept after that (a restart of the new committee at that height must not sign twice).
type recoveryBackend struct {
	*interfaces.MockBackend
	height uint64
}

func (r recoveryBackend) RecoveryHeight(h uint64) bool { return h == r.height }

func TestWALRecoveryForkDropsTheOldLogOnce(t *testing.T) {
	e := NewConsensusEnv(t, nil)
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	h := common.HexToHash("0xaa")
	old := &WALState{Height: e.curHeight.Uint64(), LockedRound: 1, Signed: []WALSigned{{Round: 0, Code: message.PrevoteCode, Value: h}}}
	newCore := func(w WAL, fork uint64) *Core {
		env := NewConsensusEnv(t, nil)
		env.setupCore(recoveryBackend{interfaces.NewMockBackend(ctrl), fork}, env.clientAddress)
		env.core.SetWAL(w)
		env.core.setHeight(e.curHeight)
		return env.core
	}

	// the height is the fork height: the old log is dropped and the node signs another value at the same round
	w := &memWAL{state: old}
	c := newCore(w, e.curHeight.Uint64())
	c.lockedRound, c.validRound = -1, -1
	c.walNewHeight()
	require.Equal(t, int64(-1), c.lockedRound, "the lock of the old committee is not taken")
	require.True(t, c.walGuard(0, message.PrevoteCode, common.HexToHash("0xbb")))
	require.True(t, w.state.Recovered)

	// the committee of the fork restarts at that height: its own log is kept
	c2 := newCore(&memWAL{state: w.state}, e.curHeight.Uint64())
	c2.walNewHeight()
	require.False(t, c2.walGuard(0, message.PrevoteCode, common.HexToHash("0xcc")), "the new committee signed another value at this round before it restarted")
	require.True(t, c2.walGuard(0, message.PrevoteCode, common.HexToHash("0xbb")))

	// another height: the log is taken as before
	c3 := newCore(&memWAL{state: old}, e.curHeight.Uint64()+100)
	c3.walNewHeight()
	require.Equal(t, int64(0), c3.lockedRound)
	require.False(t, c3.walGuard(0, message.PrevoteCode, common.HexToHash("0xbb")))
}

// The same height begun again in one process (Stop then Start of the engine) keeps the log of the height and its locks.
func TestWALSameHeightAgainKeepsTheLog(t *testing.T) {
	w := &memWAL{}
	_, c := walCore(t, w)
	c.walNewHeight()
	require.True(t, c.walGuard(0, message.PrevoteCode, common.HexToHash("0xaa")))
	c.lockedRound, c.validRound = 0, 0
	c.walSaveLocks()
	c.lockedRound, c.validRound = -1, -1 // setInitialState resets the locks before walNewHeight
	c.walNewHeight()
	require.False(t, c.walGuard(0, message.PrevoteCode, common.HexToHash("0xbb")), "the node signed another value where it had signed")
	require.True(t, c.walGuard(0, message.PrevoteCode, common.HexToHash("0xaa")))
	require.Equal(t, int64(0), c.lockedRound, "the lock of the height is taken back")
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

// A recovery fork inside an epoch changes the committee with the same epoch block: a core which is running must take it at the height.
func TestCoreTakesTheCommitteeOfAForkInsideTheEpoch(t *testing.T) {
	e := NewConsensusEnv(t, nil)
	ctrl := gomock.NewController(t)
	t.Cleanup(ctrl.Finish)
	backend := interfaces.NewMockBackend(ctrl)
	e.setupCore(backend, e.clientAddress)
	require.Greater(t, e.core.epoch.Committee.Len(), 1)
	head := types.NewBlockWithHeader(&types.Header{Number: new(big.Int).Sub(e.curHeight, common.Big1)})
	backend.EXPECT().HeadBlock().Return(head).AnyTimes()
	fork := &types.EpochInfo{EpochBlock: e.core.epoch.EpochBlock, Epoch: *e.core.epoch.Epoch.Copy()}
	fork.Committee = &types.Committee{Members: []types.CommitteeMember{e.core.epoch.Committee.Members[0]}}
	backend.EXPECT().EpochByHeight(gomock.Any()).Return(fork, nil).AnyTimes()

	e.core.setInitialState(0)
	require.Equal(t, 1, e.core.epoch.Committee.Len())
	require.Equal(t, 1, e.core.CommitteeSet().Committee().Len(), "the committee of the round machine is the one of the fork")
}
