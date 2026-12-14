package staking

import (
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/core/message"
)

// What the chain needs of the past to judge a fault, and nothing more. The evidence of an equivocation is checked against the state of
// the block which carries it (the registry of the term keys, the window of the unbonding period): the last block of the window is
// accepted and the one after is not, and no header or committee of the old height is asked for (CheckEvidence has no chain handle).
func TestEvidenceAtTheLastBlockOfTheWindowNeedsOnlyTheState(t *testing.T) {
	f := newEvFixture(t)
	good := func() *Equivocation {
		return &Equivocation{Seal: f.seal, A: vote(t, f.bk, message.PrevoteCode, 5, 1, hashA), B: vote(t, f.bk, message.PrevoteCode, 5, 1, hashB)}
	}
	last := 5 + slashParams.UnbondingPeriod // the statement is exactly UnbondingPeriod blocks old
	_, err := CheckEvidence(f.db, slashParams, good(), last+1)
	requireIs(t, err, ErrEvidenceWindow)
	key, err := CheckEvidence(f.db, slashParams, good(), last)
	require.NoError(t, err, "the last block of the window")
	require.Equal(t, f.seal, key.Seal)
	// it punishes at that block too, with the state alone
	penalty, err := ReportEquivocation(f.db, slashParams, common.Address{0xee}, good(), last)
	require.NoError(t, err)
	require.Equal(t, 1, penalty.Sign())
	require.True(t, Guilty(f.db, f.seal))
}

// ReportFault asks for the hash of the block of a height only to see that the accused message was not committed, and only for a height
// which is at most three quarters of the range old: the node needs the headers of the last 96 blocks (192 at the most the range allows),
// not older ones. The largest distance asked is the edge of that window.
func TestAccusationAsksForNoHashOlderThanThreeQuartersOfTheRange(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	rng := f.p.AccountabilityRange
	edge := rng - rng/4 // 96 for a range of 128
	acc, _ := f.po(5)
	var asked []uint64
	getHash := func(h uint64) common.Hash { asked = append(asked, h); return hashB }
	_, _, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 5+edge, getHash)
	require.NoError(t, err, "an accusation at the edge of the window")
	require.Equal(t, []uint64{5}, asked, "one hash, of the accused height")
	require.Equal(t, uint64(96), edge, "96 for a range of 128: the largest distance the chain asks for")

	// one block further is refused before any hash is asked for
	f2 := newFaultFixture(t, faultParams())
	acc2, _ := f2.po(5)
	asked = nil
	_, _, err = ReportFault(f2.db, f2.p, f2.reporter.addr, f2.report(acc2), 5+edge+1, getHash)
	requireIs(t, err, ErrFaultWindow)
	require.Empty(t, asked)

	// the other types never ask for a hash
	f3 := newFaultFixture(t, faultParams())
	asked = nil
	_, _, err = ReportFault(f3.db, f3.p, f3.reporter.addr, f3.report(f3.pn(5)), 10, getHash)
	require.NoError(t, err)
	require.Empty(t, asked, "a misbehaviour proof is checked from its own messages")
}

// A hash which the node does not have (history gone) is the zero hash, and then the accusation is not refused as committed: the check is
// skipped, on that node only. This is why a ZBFT node must keep the headers of the last blocks (the start check of the node: see
// eth.checkZBFTHistory): the test says what the code does, it does not make it a feature.
func TestAccusationWithAnUnknownHashIsNotRefusedAsCommitted(t *testing.T) {
	f := newFaultFixture(t, faultParams())
	acc, _ := f.po(5)
	_, _, err := ReportFault(f.db, f.p, f.reporter.addr, f.report(acc), 30, func(uint64) common.Hash { return common.Hash{} })
	require.NoError(t, err, "the zero hash is not the value of the message")
	// with the hash it has, it is refused
	f2 := newFaultFixture(t, faultParams())
	acc2, prop2 := f2.po(5)
	_, _, err = ReportFault(f2.db, f2.p, f2.reporter.addr, f2.report(acc2), 30, func(uint64) common.Hash { return prop2.Value() })
	requireIs(t, err, ErrCommitted)
}
