package staking

import (
	"errors"

	"github.com/ethereum/go-ethereum/common"
)

// The lanes of a stage B block (docs/zbft-stage-b.md, the carrier of anonymous operations). A block holds at most `anon-registers-per-block`
// registrations and `anon-other-per-block` exits, bonds and unshields together, so a flood of one kind cannot starve the other (a seat can
// exit and bond again, a value note can unshield a wei at a time: each is a valid operation of the next block). The count of the block is
// kept in the reserved account, one word a lane, `height << 8 | count`: it is the state of the chain, so the miner, a validator and a node
// which syncs read the same count, and a block needs no reset (a stored height which is not the block's is a count of 0).
const (
	LaneRegister uint8 = 0
	LaneOther    uint8 = 1

	kLane = 52
)

// ErrLaneFull is the answer for an operation whose lane has no place left in the block.
var ErrLaneFull = errors.New("staking: the lane of the block is full")

// LaneCap is the most operations of the lane a block holds.
func LaneCap(p *Params, lane uint8) uint64 {
	if p.StageBConfig == nil {
		return 0
	}
	if lane == LaneRegister {
		return p.StageBConfig.AnonRegistersOrDefault()
	}
	return p.StageBConfig.AnonOtherOrDefault()
}

func laneSlot(lane uint8) common.Hash { return slot(kLane, common.Hash{}, uint64(lane)) }

// LaneUsed is how many operations of the lane the block at height holds so far.
func LaneUsed(db StateDB, lane uint8, height uint64) uint64 {
	w := u64(db.GetState(Address, laneSlot(lane)))
	if w>>8 != height {
		return 0
	}
	return w & 0xff
}

// LaneHasRoom says whether one more operation of the lane fits in the block at height.
func LaneHasRoom(db StateDB, p *Params, lane uint8, height uint64) bool {
	return LaneUsed(db, lane, height) < LaneCap(p, lane)
}

// LaneTake takes a place of the lane in the block at height. It returns ErrLaneFull, and writes nothing, when there is none.
func LaneTake(db StateDB, p *Params, lane uint8, height uint64) error {
	used := LaneUsed(db, lane, height)
	if used >= LaneCap(p, lane) {
		return ErrLaneFull
	}
	Init(db)
	db.SetState(Address, laneSlot(lane), hashOfU64(height<<8|(used+1)))
	return nil
}
