package jvals

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// fastExtract reads the vote fields of a Fast-HotStuff header, as the engine hands them to the votes.
func fastExtract(h *types.Header) (*types.JolteonExtra, error) {
	e, err := types.CanonicalFastHotStuffExtra(h)
	if err != nil {
		return nil, err
	}
	return e.VotesView(), nil
}

// nextFast is chain.next with the extra of Fast-HotStuff.
func (c *chain) nextFast(round uint64, proposer common.Address, vote *types.ValidatorVote) *types.Header {
	st, err := c.sets.At(c, c.tip, nil)
	require.NoError(c.t, err)
	v, key, proof, cp := c.sets.Prepare(st, round, proposer)
	if vote != nil {
		v, key, proof = vote, nil, nil
	}
	c.nonce++
	h := &types.Header{Number: new(big.Int).Add(c.tip.Number, big.NewInt(1)), ParentHash: c.tip.Hash(), Coinbase: proposer,
		Difficulty: big.NewInt(1), Time: c.nonce}
	require.NoError(c.t, types.SetFastHotStuffExtra(h, &types.FastHotStuffExtra{Round: round, Seal: []byte{1}, Vote: v, Key: key, Proof: proof, Checkpoint: cp}))
	got, err := fastExtract(h)
	require.NoError(c.t, err)
	require.NoError(c.t, c.sets.Verify(h, got, st), "number %d", h.Number)
	c.byHash[h.Hash()] = h
	c.tip = h
	return h
}

// The same votes give the same lists whatever the extra the headers are made with: the fold reads the Round and the vote fields
// through the function of the config.
func TestFastHotStuffExtraGivesTheStateOfTheJolteonOne(t *testing.T) {
	cfg := Config{Genesis: List{Addrs: addrs(4)}, Block: 1, Epoch: 8}
	jol := newChain(t, cfg)
	cfgFast := cfg
	cfgFast.Extract = fastExtract
	fast := newChain(t, cfgFast)
	round := uint64(0)
	for i := 0; i < 40; i++ {
		round++
		proposer := addrs(4)[i%4]
		var v *types.ValidatorVote
		if i < 3 {
			v = vote(addr(5), true)
		}
		jol.next(round, proposer, v)
		fast.nextFast(round, proposer, v)
	}
	a, b := jol.state(), fast.state()
	require.Equal(t, a.Number, b.Number)
	require.Equal(t, a.Rounds, b.Rounds)
	require.Equal(t, a.Committed, b.Committed)
	require.True(t, a.Eff.Equal(b.Eff), "%v %v", a.Eff, b.Eff)
	require.Equal(t, a.Pend == nil, b.Pend == nil)
	require.Contains(t, b.Latest().Addrs, addr(5), "the vote passed and the fifth is in a list")
	// a node which folds from the headers (no cache) gets the same state
	cold := New(cfgFast)
	st, err := cold.At(fast, fast.tip, nil)
	require.NoError(t, err)
	require.True(t, st.Eff.Equal(b.Eff) && st.Committed == b.Committed && st.Number == b.Number)
}
