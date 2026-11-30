package fullnode

import (
	"encoding/binary"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/sport"
)

func TestLotterySpeakerDraw(t *testing.T) {
	addresses := []common.Address{{1}, {2}, {3}, {4}}
	set := NewFullnodeSet(addresses, sport.Lottery)

	const draws = 8000
	won := map[common.Address]int{}
	for i := 0; i < draws; i++ {
		var n [8]byte
		binary.BigEndian.PutUint64(n[:], uint64(i))
		set.SetSeed(crypto.Keccak256(n[:]))
		set.CalcSpeaker(common.Address{}, 0)
		speaker := set.GetSpeaker().Address()
		won[speaker]++

		// the same seed and round give the same speaker, whoever spoke last
		copied := set.Copy()
		copied.CalcSpeaker(addresses[i%4], 0)
		require.Equal(t, speaker, copied.GetSpeaker().Address())
	}
	require.Len(t, won, len(addresses))
	for address, count := range won {
		assert.InDelta(t, draws/len(addresses), count, draws/40, "%v is not drawn fairly", address)
	}

	// the rounds of a height draw different speakers sooner or later
	rounds := map[common.Address]bool{}
	for round := uint64(0); round < 32; round++ {
		set.CalcSpeaker(common.Address{}, round)
		rounds[set.GetSpeaker().Address()] = true
	}
	assert.Len(t, rounds, len(addresses))
}
