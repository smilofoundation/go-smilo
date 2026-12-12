package fasthotstuff

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
)

// newSceneOn is a core of the validator idx of a network which a test shares with other cores.
func newSceneOn(t *testing.T, h *hub, idx int) *scene {
	rec := &recorder{fakeHost: h.hosts[idx]}
	c := NewCore(rec, Config{BlockPeriod: 0, RoundTimeout: time.Hour})
	require.NoError(t, c.Start(h.genesis))
	t.Cleanup(c.Stop)
	return &scene{t: t, h: h, rec: rec, c: c, byRound: map[uint64]*types.Block{0: h.genesis}}
}

// The safety attack of the Twins paper (Bano, Sonnino, Chursin, Perelman, Li, Ching, Malkhi, arXiv 2004.10617 v2, appendix
// F.2) on an earlier manuscript of Fast-HotStuff, which committed over rounds which are not one after the other: four honest
// validators and partitions only. Two branches grow from the block of round 3: R4 (and R5, R8, R9) which only B sees
// certified, and R6 (and R7, R10, R11) which only C sees certified. Every block passes the voting rule of the core: the
// TCs are real (the validators in the partitions timed out with the highest QC they had), and every vote of the figure is
// one the rule allows. What stops the violation is the commit rule: a certified block commits its parent only if the
// parent is of the round before (the direct chain of the pipelined protocol, Algorithm 3, lines 17 to 21 of v10).
//
// The rounds are led round robin here (the figure has its own schedule): the leader does not matter to what the commit
// rule does; the figure's blocks, QCs and TCs are the same.
//
//	R3 <- R4 <- R5            (B holds QC(R4) from R5)
//	R3 <- R6 <- R7            (C holds QC(R6) from R7)
//	R4 <- R8 <- R9            (TC of round 7 with the QC of round 4: B)
//	R6 <- R10 <- R11          (TC of round 9 with the QC of round 6: C)
func TestTwinsAttackOnTheEarlyFastHotStuffManuscript(t *testing.T) {
	h := newNetwork(t, 4) // A, B, C, D = 0, 1, 2, 3
	b := newSceneOn(t, h, 1)
	c := newSceneOn(t, h, 2)
	q := b.quorum()
	g := b.qc(h.genesis, 0)

	// round 2 carries the QC of the genesis block, as in the figure (round 1 timed out: the first round of the chain here)
	r2 := b.block(h.genesis, 2, g, b.tc(1, g, map[int]uint64{0: 0, 1: 0, 2: 0}))
	qc2 := b.qc(r2, 2, q...)
	r3 := b.block(r2, 3, qc2, nil)
	qc3 := b.qc(r3, 3, q...)
	r4 := b.block(r3, 4, qc3, nil)
	qc4 := b.qc(r4, 4, q...)
	r5 := b.block(r4, 5, qc4, nil)
	// A, C and D time out in round 5 with the QC of round 3 (the QC of round 4 is only in R5, with B)
	tc5 := b.tc(5, qc3, map[int]uint64{0: 3, 2: 3, 3: 3})
	r6 := b.block(r3, 6, qc3, tc5)
	qc6 := b.qc(r6, 6, q...)
	r7 := b.block(r6, 7, qc6, nil)
	// A, D and B time out in round 7: A and D with the QC of round 3, B with the one of round 4 (it holds R5)
	tc7 := b.tc(7, qc4, map[int]uint64{0: 3, 3: 3, 1: 4})
	r8 := b.block(r4, 8, qc4, tc7)
	qc8 := b.qc(r8, 8, q...)
	r9 := b.block(r8, 9, qc8, nil)
	// A, C and D time out in round 9: C with the QC of round 6 (it holds R7), A and D with the QC of round 4 (they got R8)
	tc9 := b.tc(9, qc6, map[int]uint64{0: 4, 3: 4, 2: 6})
	r10 := b.block(r6, 10, qc6, tc9)
	qc10 := b.qc(r10, 10, q...)
	r11 := b.block(r10, 11, qc10, nil)

	lastVote := func(s *scene) uint64 {
		s.c.mu.Lock()
		defer s.c.mu.Unlock()
		return s.c.lastVote
	}
	// what B saw: R2 R3 R4 R5, then R8 (after the TC of round 7), R9. The figure is a valid run of the voting rule: B votes
	// for each (a vote to this validator itself is not in the sent messages: the vote round says it)
	for _, blk := range []*types.Block{r2, r3, r4, r5, r8, r9} {
		b.propose(blk)
		assert.Equal(t, mustRound(blk), lastVote(b), "B votes for R%d", mustRound(blk))
	}
	// what C saw: R2 R3 R4, R6 R7, then R10 (after the TC of round 9), R11: C votes for each
	for _, blk := range []*types.Block{r2, r3, r4, r6, r7, r10, r11} {
		c.propose(blk)
		assert.Equal(t, mustRound(blk), lastVote(c), "C votes for R%d", mustRound(blk))
	}

	// the commit rule: R3 (block number 2) is committed by QC(R4) at B (rounds 3 and 4), R2 (number 1) by QC(R3), and
	// nothing else is, anywhere: QC(R8) (round 8 over R4), QC(R6) and QC(R10) (round 10 over R6) are not of the round
	// after their parent. With the rule of the manuscript B commits R4 and C commits R6: both are block number 3.
	assert.Equal(t, uint64(2), b.rec.finalized, "B commits R3, not R4 over R8")
	assert.LessOrEqual(t, c.rec.finalized, uint64(2), "C commits no block above R3: not R6 over R10")
	assert.Equal(t, uint64(1), c.rec.finalized, "C commits R2 by QC(R3) in R4")
	assert.Equal(t, uint64(3), r4.NumberU64())
	assert.Equal(t, uint64(3), r6.NumberU64())
}

func mustRound(b *types.Block) uint64 {
	e, _ := types.ExtractFastHotStuffExtra(b.Header())
	return e.Round
}
