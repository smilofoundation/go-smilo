package staking

import (
	"math/big"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/draw"
)

// The seed of the draw of the committee of each epoch (consensus/zbft/draw), kept in the state: the seed of the epoch e+2 is made at
// the end of the epoch e, two epochs before it is used, so nothing a validator does while the committee e+1 is chosen changes the
// committee e+2. The seed of this stage is a function of the seed before it and of the epoch (the "fallback" of the beacon design: the
// committee is known two epochs ahead and nobody can influence it); the reveals of the beacon are mixed into it when they exist.

const (
	kSeed = 23 // epoch -> seed

	seedGenesisTag  = "ZBFT-GENESIS-SEED"
	seedFallbackTag = "ZBFT-SEED-FALLBACK"
)

// EpochOf is the epoch of a block: the blocks 1 to EpochPeriod are the epoch 0.
func (p *Params) EpochOf(height uint64) uint64 {
	if p.EpochPeriod == 0 || height == 0 {
		return 0
	}
	return (height - 1) / p.EpochPeriod
}

// SeedOf is the seed of the draw of the committee of an epoch, if the chain made it yet.
func SeedOf(db StateDB, epoch uint64) (draw.Seed, bool) {
	h := db.GetState(Address, slot(kSeed, common.Hash{}, epoch))
	if h == (common.Hash{}) {
		return draw.Seed{}, false
	}
	return draw.Seed(h), true
}

func setSeed(db StateDB, epoch uint64, seed draw.Seed) {
	db.SetState(Address, slot(kSeed, common.Hash{}, epoch), common.Hash(seed))
}

// GenesisSeed is the seed of the epoch 0 of a chain: a function of the chain id.
func GenesisSeed(chainID *big.Int) draw.Seed {
	return draw.Seed(crypto.Keccak256Hash([]byte(seedGenesisTag), common.BigToHash(chainID).Bytes()))
}

// FallbackSeed is the seed of the epoch after `epoch` when nothing is mixed in: a function of the seed of that epoch and of its number.
func FallbackSeed(prev draw.Seed, epoch uint64) draw.Seed {
	return draw.Seed(crypto.Keccak256Hash([]byte(seedFallbackTag), prev[:], hashOfU64(epoch).Bytes()))
}

// InitSeeds writes the seeds of the epochs 0 and 1 of a chain (the genesis).
func InitSeeds(db StateDB, p *Params) {
	Init(db)
	s0 := GenesisSeed(p.ChainID)
	setSeed(db, 0, s0)
	setSeed(db, 1, FallbackSeed(s0, 0))
}

// AdvanceSeed is called at the end of the epoch `epoch` (its last block): it makes the seed of the epoch epoch+2 from the seed of epoch+1.
// It does nothing if the seed is there already (the same block applied twice).
func AdvanceSeed(db StateDB, epoch uint64) {
	if _, ok := SeedOf(db, epoch+2); ok {
		return
	}
	prev, ok := SeedOf(db, epoch+1)
	if !ok {
		return
	}
	setSeed(db, epoch+2, FallbackSeed(prev, epoch))
}
