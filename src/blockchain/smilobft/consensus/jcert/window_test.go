package jcert

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// window of the first four validators and a fifth one (quorums 3 and 4): the lists of a pending change
func (g *net) window(t testing.TB, bls bool, i int) *Certifier {
	four, five := g.vals[:4], g.vals[:5]
	var keyOf func(common.Address) []byte
	if bls {
		keyOf = func(a common.Address) []byte { return g.bls[a].Key }
	}
	c, err := NewWindow([][]common.Address{four, five}, keyOf, g.genesis, "test", chainID, g.vals[i], g.secrets[i])
	require.NoError(t, err)
	return c
}

// A certificate of a window needs a quorum in every list: 3 of 4 is a QC of the list of four, and not of the window.
func TestWindowQCNeedsEveryList(t *testing.T) {
	g := newNet(t, 5)
	hash := common.HexToHash("0xab")
	for _, bls := range []bool{false, true} {
		c := g.window(t, bls, 0)
		require.Equal(t, bls, c.BLS())
		build := func(who ...int) *types.JolteonQC {
			votes := map[common.Address][]byte{}
			for _, i := range who {
				if bls {
					votes[g.vals[i]] = g.window(t, true, i).SignVote(7, hash)
				} else {
					sig, err := crypto.Sign(types.JolteonVoteHash(7, hash).Bytes(), g.key(t, i))
					require.NoError(t, err)
					votes[g.vals[i]] = sig
				}
			}
			qc, err := c.BuildQC(7, hash, votes)
			require.NoError(t, err)
			return qc
		}
		require.Error(t, c.VerifyQC(build(0, 1, 2)), "bls=%v: 3 signers: a quorum of the four, not of the five", bls)
		require.Error(t, c.VerifyQC(build(1, 2, 4)), "bls=%v: 3 signers", bls)
		require.NoError(t, c.VerifyQC(build(0, 1, 2, 4)), "bls=%v: four signers hold both", bls)
		require.NoError(t, c.VerifyQC(build(0, 1, 2, 3)), "bls=%v", bls)
		require.NoError(t, c.VerifyQC(build(0, 1, 2, 3, 4)), "bls=%v", bls)
		// the fifth alone with two of the four: 3 signers, 2 in the list of four
		require.Error(t, c.VerifyQC(build(0, 1, 4)), "bls=%v", bls)
		require.True(t, c.IsValidator(g.vals[4]))
		require.Equal(t, g.vals[:5], c.vals, "the index space is the union, the first list first")
	}
	// the plain certifier of the five alone has quorum 4: a window with one list is what it was
	one, err := NewWindow([][]common.Address{g.vals[:4]}, nil, g.genesis, "test", chainID, common.Address{}, nil)
	require.NoError(t, err)
	require.Equal(t, 3, one.minQuorum())
}

func TestWindowTC(t *testing.T) {
	g := newNet(t, 5)
	for _, bls := range []bool{false, true} {
		c := g.window(t, bls, 0)
		tc := func(who ...int) *types.JolteonTC {
			var ts []Timeout
			for _, i := range who {
				var sig []byte
				if bls {
					sig = g.window(t, true, i).SignTimeout(9, 0)
				} else {
					var err error
					sig, err = crypto.Sign(types.JolteonTimeoutHash(g.genesis, 9, 0).Bytes(), g.key(t, i))
					require.NoError(t, err)
				}
				ts = append(ts, Timeout{Signer: g.vals[i], HighQCRound: 0, Sig: sig})
			}
			out, err := c.BuildTC(9, ts, &types.JolteonQC{Round: 0, Hash: g.genesis})
			require.NoError(t, err)
			return out
		}
		require.Error(t, c.VerifyTCOnly(tc(0, 1, 2)), "bls=%v", bls)
		require.NoError(t, c.VerifyTCOnly(tc(0, 1, 2, 4)), "bls=%v", bls)
		require.NoError(t, c.VerifyTCOnly(tc(0, 1, 2, 3)), "bls=%v", bls)
	}
}
