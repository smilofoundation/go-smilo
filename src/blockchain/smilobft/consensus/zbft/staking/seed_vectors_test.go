package staking

import (
	"encoding/hex"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/draw"
)

// The seeds and the message of a reveal are the output of an independent implementation (draw/testdata/consensus_vectors.py), not of this
// code: the committee, the lottery and the beacon of a chain depend on every byte of them, and a platform which computes another value
// (a byte order, an integer width) would fork from the others.
func seedOf(t *testing.T, s string) draw.Seed {
	b, err := hex.DecodeString(s)
	require.NoError(t, err)
	var out draw.Seed
	require.Equal(t, len(out), copy(out[:], b))
	return out
}

func TestSeedVectors(t *testing.T) {
	bigChain, ok := new(big.Int).SetString("18446744073709551621", 10) // 2^64 + 5: more than 64 bits
	require.True(t, ok)
	for _, c := range []struct {
		chain *big.Int
		want  string
	}{
		{big.NewInt(0), "177495a2e409e4b0572796dd2fd0721b9756721a78e1b595caa16c52bb5672cf"},
		{big.NewInt(1), "6537ab58f905b56e0b9cfa7f3ab2cbb831c8acc9c9b2453ba487fc253705b65b"},
		{big.NewInt(1337), "eec9f9b88ebee9f2592f37538a398a14f6f5fb256fd3bba91c88e9312203faa8"},
		{bigChain, "96865f87d88a7d96a7aaff3fc3a9bda0165fa0e9a20cbe4aa3468072719da9ef"},
	} {
		require.Equal(t, seedOf(t, c.want), GenesisSeed(c.chain), "genesis seed of chain %s", c.chain)
	}

	g := GenesisSeed(big.NewInt(1337))
	for epoch, want := range map[uint64]string{
		0:       "85410bd740ca72b402f43316ab24a7ccc0a515f20e1c4873a8eae73d8f3cef1f",
		7:       "cdf39fc6f0e11f4060c8b118aaf8d8a490ef07e27456e6bb93a31f90aba18e42",
		1 << 40: "6314fad2785ae4edc6cedf9cd1f81e033687f58381ff6af548e386b379e42c87",
	} {
		require.Equal(t, seedOf(t, want), FallbackSeed(g, epoch), "fallback seed after epoch %d", epoch)
	}

	r := []common.Hash{
		common.HexToHash("d3408f7057268ed0ccf6572a4206f249be923b5c0c59383c8c1042317aecefdd"),
		common.HexToHash("5a9f1eebd8054cd4c37f6fcf893cfb58bb65715d9d8c716f39d40652f7bb1119"),
		common.HexToHash("b964abcd36954d59f589043d7e054e6d994708ce1bcf760cd71cb34c1746a459"),
	}
	require.Equal(t, seedOf(t, "a4c3a064d3fe87c349b8c4f6372000133e3aa45e0764c7ebbae46dc333bd5cb5"), seedWith(g, 3, nil, nil), "no reveal: the fallback")
	require.Equal(t, seedOf(t, "669855c4a2b90b53489579488429b81e66b5517ec7fba411f85bec9cf3e264a8"), seedWith(g, 3, []common.Hash{r[0], r[2]}, []uint64{0, 2}))
	require.Equal(t, seedOf(t, "dcbf16f25ad67c2bad54318078c64a1c9e76fbbf6d5274d24e45013055177682"), seedWith(g, 3, []common.Hash{r[2], r[0]}, []uint64{2, 0}), "the order of the reveals counts")
	require.Equal(t, seedOf(t, "680049b8178aa30d91360bc46d5e9092a14f1897144e3d49a83f103187556158"), seedWith(g, 11, r, []uint64{1, 4, 9}))

	seed := seedOf(t, "c0ef9d947b94f48d5b0e47e1d6988c79f582c709a75365b5ae73cb0ba70fc994")
	for _, c := range []struct {
		chain int64
		epoch uint64
		want  string
	}{
		{1337, 0, "0305b6cc9540668a328aac72462da43176e637d6a707c7b5454b450455324b1e"},
		{1337, 5, "1e9e6636bb9ad79cc7ff1886c6ba9b5c32dff6167df3f64f4a43b7803df22e91"},
		{1, 5, "3f65503007b41881b07d851ccbb407d675ea6802355c9c57843e1d890a5e114b"},
	} {
		require.Equal(t, common.HexToHash(c.want), RevealInput(big.NewInt(c.chain), c.epoch, seed), "reveal input of chain %d epoch %d", c.chain, c.epoch)
	}
}
