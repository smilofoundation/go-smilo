package monadcert

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// window is the certifier of the lists of the window (indexes into the validators of the net), for the node self: five validators, the list
// in effect is the first four and the pending one has the fifth in the place of the fourth.
func (g *net) window(t testing.TB, lists [][]int, self int) *Certifier {
	var ls [][]common.Address
	for _, l := range lists {
		var one []common.Address
		for _, i := range l {
			one = append(one, g.vals[i])
		}
		ls = append(ls, one)
	}
	c, err := NewWindow(ls, func(a common.Address) []byte { return g.bls[a].Key }, g.genesis, chainID, g.vals[self], g.secrets[self])
	require.NoError(t, err)
	return c
}

func TestWindowQCNeedsAQuorumInEveryList(t *testing.T) {
	g := newNet(t, 5)
	w := g.window(t, [][]int{{0, 1, 2, 3}, {0, 1, 2, 4}}, 0)
	hash := common.Hash{9}
	chain := types.MonadChain{Validators: w.Lists()[0], Lists: w.Lists(), Genesis: g.genesis, Certs: w}
	for name, tc := range map[string]struct {
		who []int
		ok  bool
	}{
		"three which are in both lists":     {[]int{0, 1, 2}, true},
		"all five":                          {[]int{0, 1, 2, 3, 4}, true},
		"three in each, other members":      {[]int{1, 2, 3, 4}, true},
		"a quorum of the first list only":   {[]int{0, 1, 3}, false},
		"a quorum of the pending list only": {[]int{0, 1, 4}, false},
		"two of five":                       {[]int{0, 1}, false},
	} {
		qc, err := w.BuildQC(5, hash, g.votes(t, 5, hash, tc.who...))
		require.NoError(t, err, name)
		before := w.Pairings()
		err = chain.VerifyQC(qc)
		if tc.ok {
			assert.NoError(t, err, name)
			assert.Equal(t, before+1, w.Pairings(), "%s: one pairing for a certificate which holds", name)
		} else {
			assert.Error(t, err, name)
			assert.Equal(t, before, w.Pairings(), "%s: a certificate which cannot hold costs no pairing", name)
		}
	}
}

// A window of one list is the certifier of the genesis: what New makes, a window verifies, and the other way round.
func TestWindowOfOneListIsTheFlatCertifier(t *testing.T) {
	g := newNet(t, 4)
	flat := g.certifier(t, 0)
	one := g.window(t, [][]int{{0, 1, 2, 3}}, 0)
	hash := common.Hash{7}
	qc := g.qc(t, 3, hash, 0, 1, 2)
	require.NoError(t, one.VerifyQC(qc))
	qc2, err := one.BuildQC(3, hash, g.votes(t, 3, hash, 1, 2, 3))
	require.NoError(t, err)
	require.NoError(t, flat.VerifyQC(qc2))
	short := g.qc(t, 3, hash, 0, 1)
	require.Error(t, one.VerifyQC(short))
	require.Equal(t, g.vals, one.Union())
}

func TestWindowNECAndTimeouts(t *testing.T) {
	g := newNet(t, 5)
	w := g.window(t, [][]int{{0, 1, 2, 3}, {0, 1, 2, 4}}, 0)
	nes := func(who ...int) map[common.Address][]byte {
		out := map[common.Address][]byte{}
		for _, i := range who {
			// the key of validator i signs, not the one of the certifier of 0
			out[g.vals[i]] = g.window(t, [][]int{{0, 1, 2, 3}, {0, 1, 2, 4}}, i).SignNE(6, 3)
		}
		return out
	}
	good, err := w.BuildNEC(6, 3, nes(0, 1, 2))
	require.NoError(t, err)
	require.NoError(t, w.VerifyNEC(good))
	bad, err := w.BuildNEC(6, 3, nes(0, 1, 3))
	require.NoError(t, err)
	before := w.Pairings()
	require.Error(t, w.VerifyNEC(bad))
	require.Equal(t, before, w.Pairings(), "an NEC with no quorum in the pending list costs no pairing")

	// a TC: the timeouts of the window's validators in two groups
	timeouts := func(per map[int][2]uint64) []Timeout {
		var out []Timeout
		for i, v := range per {
			c := g.window(t, [][]int{{0, 1, 2, 3}, {0, 1, 2, 4}}, i)
			out = append(out, Timeout{Signer: g.vals[i], TipView: v[0], QCView: v[1], Sig: c.SignTimeout(8, v[0], v[1])})
		}
		return out
	}
	tc, err := w.BuildTC(8, timeouts(map[int][2]uint64{0: {0, 5}, 1: {0, 5}, 2: {0, 4}}))
	require.NoError(t, err)
	kinds, err := w.VerifyTimeouts(tc)
	require.NoError(t, err)
	assert.Len(t, kinds, 2)
	tc, err = w.BuildTC(8, timeouts(map[int][2]uint64{0: {0, 5}, 1: {0, 5}, 3: {0, 4}}))
	require.NoError(t, err)
	before = w.Pairings()
	_, err = w.VerifyTimeouts(tc)
	require.Error(t, err, "three timeouts which are a quorum of the first list and not of the pending one")
	require.Equal(t, before, w.Pairings(), "and cost no pairing")
}

func TestWindowCertifiersShareOneCount(t *testing.T) {
	g := newNet(t, 5)
	a := g.window(t, [][]int{{0, 1, 2, 3}}, 0)
	b := g.window(t, [][]int{{0, 1, 2, 3}, {0, 1, 2, 4}}, 0).ShareCount(a)
	hash := common.Hash{1}
	qc, err := b.BuildQC(2, hash, g.votes(t, 2, hash, 0, 1, 2))
	require.NoError(t, err)
	require.NoError(t, b.VerifyQC(qc))
	require.Equal(t, uint64(1), a.Pairings())
	require.Equal(t, a.Pairings(), b.Pairings())
}

func TestNewWindowRefusesWhatCannotWork(t *testing.T) {
	g := newNet(t, 5)
	keyOf := func(a common.Address) []byte { return g.bls[a].Key }
	_, err := NewWindow(nil, keyOf, g.genesis, chainID, g.vals[0], g.secrets[0])
	assert.Error(t, err, "no list")
	_, err = NewWindow([][]common.Address{g.vals[:4]}, nil, g.genesis, chainID, g.vals[0], g.secrets[0])
	assert.Error(t, err, "no keys")
	_, err = NewWindow([][]common.Address{g.vals[:4]}, keyOf, g.genesis, nil, g.vals[0], g.secrets[0])
	assert.Error(t, err, "no chain id")
	_, err = NewWindow([][]common.Address{g.vals[:4]}, func(a common.Address) []byte {
		if a == g.vals[2] {
			return nil
		}
		return g.bls[a].Key
	}, g.genesis, chainID, g.vals[0], g.secrets[0])
	assert.Error(t, err, "a validator without a key")
	// a node signs only with the key registered for it
	w, err := NewWindow([][]common.Address{g.vals[:4]}, keyOf, g.genesis, chainID, g.vals[0], g.secrets[1])
	require.NoError(t, err)
	assert.False(t, w.CanSign(), "the secret key of another validator")
}
