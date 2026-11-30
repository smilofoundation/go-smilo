package smilobftcore

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"

	"go-smilo/src/blockchain/smilobft/consensus/sport"
	"go-smilo/src/blockchain/smilobft/consensus/sport/fullnode"
	"go-smilo/src/blockchain/smilobft/core/types"
)

type authorBackend struct {
	*testSystemBackend
	author common.Address
}

func (b *authorBackend) Author(*types.Header) (common.Address, error) { return b.author, nil }

func TestCheckLotteryAuthor(t *testing.T) {
	addresses := generateFullnodes(4)
	set := fullnode.NewFullnodeSet(addresses, sport.Lottery)
	set.SetSeed([]byte("seed"))
	speaker := func(round uint64) common.Address {
		copied := set.Copy()
		copied.CalcSpeaker(common.Address{}, round)
		return copied.GetSpeaker().Address()
	}
	// the first round whose speaker is not the one of round 0
	later := uint64(1)
	for speaker(later) == speaker(0) {
		later++
	}

	check := func(author common.Address, round uint64) error {
		c := &core{fullnodeSet: set, backend: &authorBackend{author: author}}
		return c.checkLotteryAuthor(makeBlock(1), round)
	}
	assert.NoError(t, check(speaker(0), 0))
	assert.Equal(t, errWrongLotteryAuthor, check(speaker(later), 0), "a speaker of a later round")
	assert.NoError(t, check(speaker(later), later))
	assert.NoError(t, check(speaker(0), later), "a locked block of an earlier round")
	assert.Equal(t, errWrongLotteryAuthor, check(common.Address{9}, later), "not a validator")

	set = fullnode.NewFullnodeSet(addresses, sport.RoundRobin)
	assert.NoError(t, check(common.Address{9}, 0), "round robin has no such rule")
}
