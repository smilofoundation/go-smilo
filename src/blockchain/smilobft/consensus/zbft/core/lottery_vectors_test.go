package core

import (
	"encoding/hex"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
)

// The input of the VRF of a round and the threshold of the lottery are the output of an independent implementation
// (draw/testdata/consensus_vectors.py), not of this code: every node must find the same winners, on any platform.
func TestLotteryAlphaVectors(t *testing.T) {
	parent := common.HexToHash("095962db8023b9a5d8bc413058e6fc30552a2c59fb9e16717e9bdffd5b10ca32")
	for _, c := range []struct {
		height uint64
		round  int64
		want   string
	}{
		{1, 0, "84b93896670099c76c14fb2d39b7b93346c0291aa53b6dc4c5f6bed2894eacec"},
		{1, 1, "a200af6e3f7f00464a3b3608b7ddb3134c8bf2a22c4e8daf8a4eaef9e80b2179"},
		{123456789, 0, "21f861d75e880f75b7d318ad5ee6ca6b39e24eea43399df1e7cf848e8a7d16ec"},
		{1 << 40, 7, "85a438621ba640dd1d5f6846c72228487655086399c9473ed147b05601c2db12"},
		{5, -1, "f75f80d8d248931dd25aa376f9f54f65502d8be2c06434f822ec81c9359be180"}, // a round which is not one: its 64 bits, not a sign
	} {
		require.Equal(t, c.want, hex.EncodeToString(lotteryAlpha(parent, c.height, c.round)), "height %d round %d", c.height, c.round)
	}
}

func TestLotteryWinsVectors(t *testing.T) {
	beta := func(v *big.Int) []byte { return common.BigToHash(v).Bytes() }
	for _, c := range []struct {
		n       int
		winners uint64
		limit   string // floor(2^256 * winners / n), from the independent implementation
	}{
		{7, 3, "6db6db6db6db6db6db6db6db6db6db6db6db6db6db6db6db6db6db6db6db6db6"},
		{100, 24, "3d70a3d70a3d70a3d70a3d70a3d70a3d70a3d70a3d70a3d70a3d70a3d70a3d70"},
		{3, 1, "5555555555555555555555555555555555555555555555555555555555555555"},
		{1000, 1, "4189374bc6a7ef9db22d0e5604189374bc6a7ef9db22d0e5604189374bc6a7"},
		{1 << 10, 3, "c0000000000000000000000000000000000000000000000000000000000000"},
	} {
		limit, ok := new(big.Int).SetString(c.limit, 16)
		require.True(t, ok)
		below, above := new(big.Int).Sub(limit, big.NewInt(1)), new(big.Int).Add(limit, big.NewInt(1))
		require.True(t, lotteryWins(beta(below), c.n, c.winners), "n=%d winners=%d: the ticket under the limit wins", c.n, c.winners)
		require.False(t, lotteryWins(beta(limit), c.n, c.winners), "n=%d winners=%d: the limit itself does not", c.n, c.winners)
		require.False(t, lotteryWins(beta(above), c.n, c.winners), "n=%d winners=%d: above does not", c.n, c.winners)
	}
	max := make([]byte, 32)
	for i := range max {
		max[i] = 0xff
	}
	require.True(t, lotteryWins(max, 4, 4), "everybody wins when the winners are all the members")
	require.True(t, lotteryWins(max, 4, 9))
	require.False(t, lotteryWins(nil, 0, 1), "nobody wins with no member")
}
