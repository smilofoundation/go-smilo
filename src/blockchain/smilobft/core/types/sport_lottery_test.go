package types_test

import (
	"bytes"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

func TestSportExtraLotteryProof(t *testing.T) {
	extra := &types.SportExtra{
		Fullnodes:     []common.Address{common.HexToAddress("0x1")},
		Seal:          []byte{1},
		CommittedSeal: [][]byte{{2}},
	}
	decode := func(data []byte) (*types.SportExtra, error) {
		return types.ExtractSportExtra(&types.Header{Extra: append(make([]byte, types.SportExtraVanity), data...)})
	}

	// without a proof the encoding is the one of earlier blocks
	without, err := rlp.EncodeToBytes(extra)
	require.NoError(t, err)
	old, err := rlp.EncodeToBytes([]interface{}{extra.Fullnodes, extra.Seal, extra.CommittedSeal})
	require.NoError(t, err)
	assert.Equal(t, old, without)
	decoded, err := decode(without)
	require.NoError(t, err)
	assert.Nil(t, decoded.LotteryProof)

	extra.LotteryProof = bytes.Repeat([]byte{3}, 81)
	with, err := rlp.EncodeToBytes(extra)
	require.NoError(t, err)
	decoded, err = decode(with)
	require.NoError(t, err)
	assert.Equal(t, extra, decoded)

	for name, fields := range map[string][]interface{}{
		"an empty proof": {extra.Fullnodes, extra.Seal, extra.CommittedSeal, []byte{}},
		"a fifth field":  {extra.Fullnodes, extra.Seal, extra.CommittedSeal, extra.LotteryProof, []byte{4}},
	} {
		data, err := rlp.EncodeToBytes(fields)
		require.NoError(t, err)
		_, err = decode(data)
		assert.Error(t, err, name)
	}
}
