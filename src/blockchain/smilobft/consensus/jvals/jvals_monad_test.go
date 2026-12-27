package jvals

import (
	"math/big"
	"math/rand"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// monadExtract reads the vote fields of a MonadBFT header, as the engine hands them to the votes: the round is the view of the QC the
// header carries.
func monadExtract(h *types.Header) (*types.JolteonExtra, error) {
	e, err := types.CanonicalMonadExtra(h)
	if err != nil {
		return nil, err
	}
	return e.VotesView(), nil
}

// nextMonad is chain.next with the extra of MonadBFT: the block is of view blockView and carries a QC of view qcView for its parent.
func (c *chain) nextMonad(blockView, qcView uint64, proposer common.Address, vote *types.ValidatorVote) *types.Header {
	st, err := c.sets.At(c, c.tip, nil)
	require.NoError(c.t, err)
	v, key, proof, cp := c.sets.Prepare(st, qcView, proposer)
	if vote != nil {
		v, key, proof = vote, nil, nil
	}
	c.nonce++
	h := &types.Header{Number: new(big.Int).Add(c.tip.Number, big.NewInt(1)), ParentHash: c.tip.Hash(), Coinbase: proposer,
		Difficulty: big.NewInt(1), Time: c.nonce}
	qc := &types.MonadQC{View: qcView, BlockHash: c.tip.Hash(), Sigs: [][]byte{{1}}}
	require.NoError(c.t, types.SetMonadExtra(h, &types.MonadExtra{BlockView: blockView, QC: qc, Seal: []byte{1}, Vote: v, Key: key, Proof: proof, Checkpoint: cp}))
	got, err := monadExtract(h)
	require.NoError(c.t, err)
	require.NoError(c.t, c.sets.Verify(h, got, st), "number %d", h.Number)
	c.byHash[h.Hash()] = h
	c.tip = h
	return h
}

// C of a header is what the core finalizes (consensus/monadbft commitLocked), never more and, on a chain of QCs which are of the view of
// their block or later (a block proposed again), exactly it: the core commits the parent of a block B when a QC for B is of the view of B
// and one above the view of the QC B carries; the header of the child of B carries that QC. The test plays a model of that rule (it does not
// run the core: the networks of consensus/monadbft and the processes of consensus/e2e check the engine against the rule of the checkpoint).
func TestOwnRoundCommitsWhatTheMonadCoreFinalizes(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for run := 0; run < 300; run++ {
		cfg := Config{Genesis: List{Addrs: addrs(4)}, Block: 1, Epoch: 8, Extract: monadExtract, OwnRound: true}
		c := newChain(t, cfg)
		type blk struct{ bv, qv uint64 }
		chainOf := []blk{{0, 0}} // the genesis: view 0, carries no QC
		var committed uint64     // what the core has finalized by the QCs the headers carry
		for i := 0; i < 40; i++ {
			parent := chainOf[len(chainOf)-1]
			qv := parent.bv // a QC of the view of the block
			if rng.Intn(3) == 0 {
				qv += uint64(1 + rng.Intn(3)) // the block was proposed again: its QC is of a later view
			}
			bv := qv + 1
			if rng.Intn(3) == 0 {
				bv += uint64(1 + rng.Intn(3)) // views which went by on a TC
			}
			// the QC this header carries is for the parent B: it commits B's parent when it is of the view of B and one above the QC B carries
			if n := uint64(len(chainOf) - 1); n >= 2 && qv == parent.bv && qv == parent.qv+1 && n-1 > committed {
				committed = n - 1
			}
			h := c.nextMonad(bv, qv, addrs(4)[i%4], nil)
			chainOf = append(chainOf, blk{bv, qv})
			st, err := c.sets.At(c, h, nil)
			require.NoError(t, err)
			require.Equal(t, committed, st.Committed, "run %d block %d (views %d, QC %d)", run, h.Number, bv, qv)
		}
	}
}
