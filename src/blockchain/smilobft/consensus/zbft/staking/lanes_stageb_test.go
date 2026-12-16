package staking

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/params"
)

func laneParams(reg, other uint64) *Params {
	return &Params{StageB: true, StageBConfig: &params.ZBFTStageB{AnonRegisters: reg, AnonOther: other}}
}

// A lane holds its cap in a block and starts again in the next; the lanes do not touch each other.
func TestLanes(t *testing.T) {
	db := newMem()
	p := laneParams(3, 2)
	require.Equal(t, uint64(3), LaneCap(p, LaneRegister))
	require.Equal(t, uint64(2), LaneCap(p, LaneOther))
	require.Zero(t, LaneCap(&Params{}, LaneOther), "no stage B, no lane")
	require.Equal(t, uint64(24), LaneCap(laneParams(0, 0), LaneRegister), "the default")
	require.Equal(t, uint64(8), LaneCap(laneParams(0, 0), LaneOther), "the default")

	for i := uint64(0); i < 3; i++ {
		require.True(t, LaneHasRoom(db, p, LaneRegister, 10))
		require.NoError(t, LaneTake(db, p, LaneRegister, 10))
		require.Equal(t, i+1, LaneUsed(db, LaneRegister, 10))
	}
	require.False(t, LaneHasRoom(db, p, LaneRegister, 10))
	before := dump(db)
	require.True(t, errors.Is(LaneTake(db, p, LaneRegister, 10), ErrLaneFull))
	require.Equal(t, before, dump(db), "a full lane writes nothing")
	require.Zero(t, LaneUsed(db, LaneOther, 10), "the other lane is empty")
	require.NoError(t, LaneTake(db, p, LaneOther, 10))
	require.Equal(t, uint64(1), LaneUsed(db, LaneOther, 10))
	require.Equal(t, uint64(3), LaneUsed(db, LaneRegister, 10), "and the first one is where it was")

	// the next block starts at 0 with no reset; a count of another height is no count
	require.Zero(t, LaneUsed(db, LaneRegister, 11))
	require.Zero(t, LaneUsed(db, LaneRegister, 9))
	require.True(t, LaneHasRoom(db, p, LaneRegister, 11))
	require.NoError(t, LaneTake(db, p, LaneRegister, 11))
	require.Equal(t, uint64(1), LaneUsed(db, LaneRegister, 11))
	require.Zero(t, LaneUsed(db, LaneRegister, 10), "the height moved on: the old count is gone")

	// the cap of 255 fits the byte of the count
	full := laneParams(255, 255)
	for i := 0; i < 255; i++ {
		require.NoError(t, LaneTake(db, full, LaneOther, 500))
	}
	require.True(t, errors.Is(LaneTake(db, full, LaneOther, 500), ErrLaneFull))
	require.Equal(t, uint64(255), LaneUsed(db, LaneOther, 500))
}
