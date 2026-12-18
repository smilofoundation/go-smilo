package core

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/core/types"
)

// The safety data of the height is written before a signed message leaves the process: the highest round in which the
// validator signed a PRE-PREPARE, a PREPARE or a COMMIT, the highest round it asked for, and the block it prepared with
// the proof. A validator which forgot the first could sign two different messages in a round, and one which forgot the
// prepared block would ask for a new round without it, which breaks the argument that a quorum of ROUND-CHANGE messages
// always names a block which was committed.
type safetyRecord struct {
	Height      uint64
	Signed      uint64 // one more than the highest round of a PRE-PREPARE, PREPARE or COMMIT, zero when there is none
	RoundChange uint64 // the highest round of a ROUND-CHANGE, zero when there is none
	Prepared    []preparedRecord
}

type preparedRecord struct {
	Round uint64
	Block []byte
	Proof [][]byte
}

// EmptyRecord is the safety data of a validator which has signed nothing.
func EmptyRecord() []byte {
	data, err := rlp.EncodeToBytes(&safetyRecord{Prepared: []preparedRecord{}})
	if err != nil {
		panic(err) // plain values
	}
	return data
}

// RecordHeight is the height of the safety data, and false when the data is not a record.
func RecordHeight(data []byte) (uint64, bool) {
	var r safetyRecord
	if err := rlp.DecodeBytes(data, &r); err != nil {
		return 0, false
	}
	return r.Height, true
}

// silent is true for a height at which this validator signs nothing: its safety data could not be read, or it is of a
// higher height than this one (the head of the chain went back).
func (c *core) silent(height uint64) bool {
	return c.silentHeight == height || height < c.recordedHeight
}

// record puts on disk that a message of this code is about to be signed and sent in the round of the validator.
func (c *core) record(code uint64) error {
	round := c.current.Round().Uint64()
	if code == msgRoundChange {
		c.askedRound = max(c.askedRound, round)
	} else {
		c.signedRound = max(c.signedRound, round+1)
	}
	return c.persist()
}

func (c *core) persist() error {
	r := safetyRecord{Height: c.current.Sequence().Uint64(), Signed: c.signedRound, RoundChange: c.askedRound, Prepared: []preparedRecord{}}
	if c.preparedProposal != nil {
		block, err := rlp.EncodeToBytes(c.preparedProposal)
		if err != nil {
			return err
		}
		r.Prepared = []preparedRecord{{Round: c.preparedRound.Uint64(), Block: block, Proof: c.preparedProof}}
	}
	data, err := rlp.EncodeToBytes(&r)
	if err != nil {
		return err
	}
	return c.backend.SaveState(data)
}

// restore brings back what was saved for the height, and says in which round to start: above the last round in which the
// validator signed a message of the round, and not below the last one it asked for. When there is a file and it cannot be
// read, the validator does not sign anything at this height. A record of a higher height stays as it is, and the validator
// waits until the chain is at that height again.
func (c *core) restore(height uint64) uint64 {
	// A validator which was silent at an earlier height reads the file again: what was unreadable there is of no use now
	// and is written over at the first message. A file which still cannot be read at all is left alone, and a record of a
	// higher height is kept.
	wasSilent := c.silentHeight != 0 && height > c.silentHeight
	if wasSilent {
		c.silentHeight = 0
	}
	lost := func(why string, err error) uint64 {
		c.logger.Error("QBFT: the safety data "+why+": this validator does not sign at this height", "height", height, "err", err)
		c.silentHeight = height
		return 0
	}
	data, err := c.backend.LoadState()
	if err != nil {
		return lost("cannot be read", err)
	}
	if data == nil {
		return 0 // a chain without a data directory (tests): the engine writes a record at the first start
	}
	var r safetyRecord
	if err := rlp.DecodeBytes(data, &r); err != nil || len(r.Prepared) > 1 {
		if wasSilent {
			return 0
		}
		return lost("is not a record", err)
	}
	if r.Height > height {
		c.recordedHeight = r.Height
		c.logger.Error("QBFT: the safety data is of a higher height than the chain (the head went back): this validator signs nothing until the chain is at that height again", "height", height, "recorded", r.Height)
		return 0
	}
	if r.Height != height {
		return 0
	}
	if len(r.Prepared) == 1 {
		p := r.Prepared[0]
		var block types.Block
		if err := rlp.DecodeBytes(p.Block, &block); err != nil {
			return lost("has a block which is not one", err)
		}
		c.preparedRound, c.preparedProposal, c.preparedProof = new(big.Int).SetUint64(p.Round), istanbul.Proposal(&block), p.Proof
	}
	c.signedRound, c.askedRound = r.Signed, r.RoundChange
	round := max(r.Signed, r.RoundChange)
	if round > 0 {
		var prepared common.Hash
		if c.preparedProposal != nil {
			prepared = c.preparedProposal.Hash()
		}
		c.logger.Info("QBFT: safety data restored", "height", height, "round", round, "prepared", prepared.Hex())
	}
	return round
}

// announceRestored asks the others for the round which a restored validator starts in, once the core hears its own
// messages.
func (c *core) announceRestored() {
	if !c.running || !c.announce {
		return
	}
	c.announce = false
	c.sentRoundChange = nil
	c.broadcastRoundChange(new(big.Int).Set(c.current.Round()))
}
