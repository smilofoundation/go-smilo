package staking

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/params"
)

const oracleP = 10 // the blocks of a round in the tests

func oracleParams(mut func(*params.ZBFTOracleConfig)) *Params {
	p := *testParams
	p.UnbondingPeriod = 1000
	o := params.ZBFTOracleConfig{Symbols: []string{"AAA-USD", "BBB-USD"}, VotePeriod: oracleP}.Resolved()
	if mut != nil {
		mut(&o)
	}
	p.Oracle = &o
	return &p
}

// oFix is a chain with stakers who vote.
type oFix struct {
	t       *testing.T
	db      *memState
	p       *Params
	a       []actor
	pending map[int][]Report // the reports each voter committed in the round before
	salts   map[int]common.Hash
	round   uint64 // the last round which was closed
}

func newOFix(t *testing.T, seats []int64, p *Params) *oFix {
	f := &oFix{t: t, db: newMem(), p: p, pending: map[int][]Report{}, salts: map[int]common.Hash{}}
	for i, s := range seats {
		a := newActor(t, i)
		require.NoError(t, a.bond(t, f.db, p, s))
		f.a = append(f.a, a)
	}
	return f
}

func rp(price int64, conf uint8) Report { return Report{Price: big.NewInt(price), Confidence: conf} }

// reports of n symbols with the same price and confidence 100
func prices(vals ...int64) []Report {
	out := make([]Report, len(vals))
	for i, v := range vals {
		out[i] = rp(v, 100)
	}
	return out
}

// vote makes the vote of voter i in round r (a height of it): it reveals what it committed before and commits `next`.
func (f *oFix) vote(i int, r uint64, next []Report) error {
	f.t.Helper()
	height := (r-1)*oracleP + 1
	salt := common.BigToHash(big.NewInt(int64(1000*r + uint64(i))))
	commit := OracleCommit(f.p.ChainID, f.a[i].addr, salt, next)
	err := Vote(f.db, f.p, f.a[i].addr, height, commit, f.salts[i], f.pending[i])
	if err == nil {
		f.pending[i], f.salts[i] = next, salt
	}
	return err
}

// closeRound closes the round r (its last block).
func (f *oFix) closeRound(r uint64) {
	ProcessOracle(f.db, f.p, r*oracleP, 1000+r)
	f.round = r
}

func (f *oFix) price(sym string) PriceInfo {
	f.t.Helper()
	pi, err := Price(f.db, f.p, sym)
	require.NoError(f.t, err)
	return pi
}

// every voter votes the same reports in rounds 1 and 2 (the reveal of the round 1 is aggregated at the close of the round 2)
func (f *oFix) twoRounds(r1, r2 map[int][]Report) {
	f.t.Helper()
	for i, rep := range r1 {
		require.NoError(f.t, f.vote(i, 1, rep))
	}
	f.closeRound(1)
	for i, rep := range r2 {
		require.NoError(f.t, f.vote(i, 2, rep))
	}
	f.closeRound(2)
}

func TestOracleCommitRevealAggregatesTheReveal(t *testing.T) {
	f := newOFix(t, []int64{3, 3, 3, 3}, oracleParams(nil))
	all := map[int][]Report{}
	for i := range f.a {
		all[i] = prices(100, 2000)
	}
	f.twoRounds(all, all)
	// the round 1 had no reveal: no price, success false, price 0
	pi, ok := PriceOf(f.db, 0, 1)
	require.True(t, ok)
	require.False(t, pi.Success)
	require.Equal(t, int64(0), pi.Price.Int64())
	// the round 2 aggregated the reveals of the round 1
	require.Equal(t, uint64(2), OracleHead(f.db))
	a, b := f.price("AAA-USD"), f.price("BBB-USD")
	require.True(t, a.Success)
	require.Equal(t, uint64(2), a.Round)
	require.Equal(t, int64(100), a.Price.Int64())
	require.Equal(t, int64(2000), b.Price.Int64())
	require.Equal(t, uint64(1002), a.Time, "the time of the block which closed the round")
	// the votes of the round 1 are deleted at the close of the round 2, those of the round 2 stay for the round 3
	require.Equal(t, uint64(0), OracleVotes(f.db, 1))
	require.Equal(t, uint64(4), OracleVotes(f.db, 2))
	_, err := Price(f.db, f.p, "CCC-USD")
	requireIs(t, err, ErrOracleSymbol)
}

func TestOracleOnlyTheFirstVoteOfARoundCounts(t *testing.T) {
	f := newOFix(t, []int64{3, 3}, oracleParams(nil))
	require.NoError(t, f.vote(0, 1, prices(1, 1)))
	err := f.vote(0, 1, prices(1, 1))
	requireIs(t, err, ErrOracleVoted)
	require.Equal(t, uint64(1), OracleVotes(f.db, 1))
}

func TestOracleVoterNeedsSeatsAndNoJail(t *testing.T) {
	p := oracleParams(func(o *params.ZBFTOracleConfig) { o.MinSeats = 3 })
	f := newOFix(t, []int64{2, 3}, p)
	requireIs(t, f.vote(0, 1, prices(1, 1)), ErrOracleSeats)
	require.NoError(t, f.vote(1, 1, prices(1, 1)))
	// jailed (until the term 5; the chain has no terms in this fixture: the term of every block is 0)
	Eject(f.db, f.a[1].addr, 5)
	requireIs(t, f.vote(1, 2, prices(1, 1)), ErrOracleJailed)
	// a staker with no seats at all
	var nobody common.Address
	nobody[0] = 7
	requireIs(t, Vote(f.db, p, nobody, 1, common.Hash{1}, common.Hash{}, nil), ErrOracleSeats)
}

func TestOracleRoundIsFull(t *testing.T) {
	p := oracleParams(func(o *params.ZBFTOracleConfig) { o.MaxVoters = 2; o.MinReporters = 2 })
	f := newOFix(t, []int64{1, 1, 1}, p)
	require.NoError(t, f.vote(0, 1, prices(1, 1)))
	require.NoError(t, f.vote(1, 1, prices(1, 1)))
	requireIs(t, f.vote(2, 1, prices(1, 1)), ErrOracleFull)
	require.Equal(t, uint64(2), OracleVotes(f.db, 1))
}

func TestOracleBadRevealRevertsAndWritesNothing(t *testing.T) {
	f := newOFix(t, []int64{3, 3, 3}, oracleParams(nil))
	require.NoError(t, f.vote(0, 1, prices(100, 100)))
	// the voter commits to a price of zero: the commit is fine, the reveal in the next round is out of range
	bad := []Report{{Price: big.NewInt(0), Confidence: 100}, rp(1, 100)}
	f.pending[0] = bad
	salt := common.Hash{9}
	commit := OracleCommit(f.p.ChainID, f.a[0].addr, salt, bad)
	// pretend the round 1 vote committed to `bad`
	v := readVoter(f.db, f.a[0].addr)
	v.Commit = commit
	writeVoter(f.db, f.a[0].addr, v)
	before := len(f.db.storage)
	snapshot := map[common.Hash]common.Hash{}
	for k, val := range f.db.storage {
		snapshot[k] = val
	}
	err := Vote(f.db, f.p, f.a[0].addr, 11, common.Hash{5}, salt, bad)
	requireIs(t, err, ErrOracleReport)
	require.Equal(t, before, len(f.db.storage))
	require.Equal(t, snapshot, f.db.storage, "a vote which reverts leaves the state as it was")
	// the confidence is out of range too
	over := []Report{rp(1, 101), rp(1, 100)}
	commit = OracleCommit(f.p.ChainID, f.a[0].addr, salt, over)
	v.Commit = commit
	writeVoter(f.db, f.a[0].addr, v)
	requireIs(t, Vote(f.db, f.p, f.a[0].addr, 11, common.Hash{5}, salt, over), ErrOracleReport)
	// 2^120 is out of range
	big120 := []Report{{Price: new(big.Int).Lsh(big.NewInt(1), 120), Confidence: 5}, rp(1, 5)}
	commit = OracleCommit(f.p.ChainID, f.a[0].addr, salt, big120)
	v.Commit = commit
	writeVoter(f.db, f.a[0].addr, v)
	requireIs(t, Vote(f.db, f.p, f.a[0].addr, 11, common.Hash{5}, salt, big120), ErrOracleReport)
}

func TestOracleMismatchedCommitIsAMissedRevealNotARevert(t *testing.T) {
	f := newOFix(t, []int64{3, 3, 3}, oracleParams(nil))
	for i := range f.a {
		require.NoError(t, f.vote(i, 1, prices(100, 100)))
	}
	f.closeRound(1)
	// the voter 0 reveals other prices than it committed to
	salt := common.Hash{1}
	commit := OracleCommit(f.p.ChainID, f.a[0].addr, salt, prices(1, 1))
	require.NoError(t, Vote(f.db, f.p, f.a[0].addr, 11, commit, f.salts[0], prices(999, 999)))
	require.Equal(t, uint64(1), OracleVoter(f.db, f.a[0].addr).Missed)
	require.Equal(t, uint64(0), OracleVoter(f.db, f.a[0].addr).ReportRound, "the voter has no report of the round 2: it is not heard")
}

func TestOracleOutlierIsFinedOnceAndNotHeard(t *testing.T) {
	p := oracleParams(nil)
	f := newOFix(t, []int64{3, 3, 3, 3}, p)
	r := map[int][]Report{0: prices(100, 100), 1: prices(100, 100), 2: prices(100, 100), 3: prices(200, 100)}
	f.twoRounds(r, r)
	a, b := f.price("AAA-USD"), f.price("BBB-USD")
	require.True(t, a.Success)
	require.Equal(t, int64(100), a.Price.Int64(), "the outlier is not in the price")
	require.Equal(t, int64(100), b.Price.Int64())
	// ratio -100 percent, squared 10000: (10000-225)*100*10/10000 = 977 bps, below the cap of 1000: 9.77% of 3000
	require.Equal(t, int64(293), debtOf(f.db, f.a[3].addr, debtOracle).Int64())
	for i := 0; i < 3; i++ {
		require.Equal(t, int64(0), debtOf(f.db, f.a[i].addr, debtOracle).Int64())
	}
	// it is a debt below a seat: the seats are still there
	require.Equal(t, uint64(3), Seats(f.db, f.a[3].addr))
}

func TestOracleOutlierIsOutOfTheSymbolsToComeAndFinedOnce(t *testing.T) {
	// the voter 3 is far off in both symbols: it is fined for the first only, and is out of the second
	p := oracleParams(nil)
	f := newOFix(t, []int64{3, 3, 3, 3}, p)
	r := map[int][]Report{0: prices(100, 100), 1: prices(100, 100), 2: prices(100, 100), 3: prices(300, 500)}
	f.twoRounds(r, r)
	// the first symbol gives the fine (ratio -200: 40000-225 = 39775 * 100 * 10 / 10000 = 3977, capped to 1000): 10% of 3000
	require.Equal(t, int64(300), debtOf(f.db, f.a[3].addr, debtOracle).Int64())
	require.Equal(t, int64(100), f.price("BBB-USD").Price.Int64())
}

func TestOracleSmallDifferenceIsNotFinedAndSmallerStillCounts(t *testing.T) {
	p := oracleParams(func(o *params.ZBFTOracleConfig) { o.MinReporters = 4 })
	f := newOFix(t, []int64{3, 3, 3, 3}, p)
	// 108 is 8 percent from 100: not an outlier (the threshold is 10), counts in the mean; 112 is an outlier below the fine threshold
	// (12 percent squared = 144 < 225): out of the price, no fine
	r := map[int][]Report{0: prices(100, 100), 1: prices(100, 100), 2: prices(108, 100), 3: prices(112, 100)}
	f.twoRounds(r, r)
	// the median is the first by weight at half: sorted 100 100 108 112 each 3: cum 3, 6 >= 6: the second 100
	require.Equal(t, int64(0), debtOf(f.db, f.a[3].addr, debtOracle).Int64(), "12 percent squared is 144, under the 225 threshold of the fine")
	// mean of 100, 100, 108 (confidence 100 and 3 seats each) = 308/3 = 102 (floor)
	require.Equal(t, int64(102), f.price("AAA-USD").Price.Int64())
}

func TestOracleWeightedMedianByTheSeats(t *testing.T) {
	// the voters with 1, 1 and 8 seats: the median is the price of the big one (it holds more than half of the weight)
	p := oracleParams(func(o *params.ZBFTOracleConfig) { o.OutlierPercent = 100; o.SlashThreshold = 1 << 40 })
	f := newOFix(t, []int64{1, 1, 8}, p)
	r := map[int][]Report{0: prices(10, 10), 1: prices(20, 20), 2: prices(50, 50)}
	f.twoRounds(r, r)
	// the median 50 (the outliers' percent is 100: nothing is an outlier), the price is the mean weighted by seats and confidence:
	// (10*1 + 20*1 + 50*8)*100 / (10*100) = 43
	require.Equal(t, int64(43), f.price("AAA-USD").Price.Int64())
	// with the outlier percent at 10 the median 50 keeps only itself
	p2 := oracleParams(func(o *params.ZBFTOracleConfig) { o.SlashThreshold = 1 << 40 })
	f2 := newOFix(t, []int64{1, 1, 8}, p2)
	f2.twoRounds(r, r)
	require.Equal(t, int64(50), f2.price("AAA-USD").Price.Int64())
}

func TestOracleMedianOfTwoEqualWeightsIsTheLowerOne(t *testing.T) {
	p := oracleParams(func(o *params.ZBFTOracleConfig) { o.MinReporters = 2; o.OutlierPercent = 1000 })
	f := newOFix(t, []int64{2, 2}, p)
	r := map[int][]Report{0: prices(10, 10), 1: prices(30, 30)}
	f.twoRounds(r, r)
	// the first whose cumulative weight is at least half: 10. Nobody is an outlier (percent 1000): the price is the mean, 20
	require.Equal(t, int64(20), f.price("AAA-USD").Price.Int64())
}

func TestOracleNeedsAQuorumOfTheBondedSeats(t *testing.T) {
	// the voters hold 3 of 12 seats: below a third, no price: the price of the round before stays and success is false
	f := newOFix(t, []int64{1, 1, 1, 9}, oracleParams(nil))
	r := map[int][]Report{0: prices(100, 100), 1: prices(100, 100), 2: prices(100, 100)}
	f.twoRounds(r, r)
	require.False(t, f.price("AAA-USD").Success)
	require.Equal(t, int64(0), f.price("AAA-USD").Price.Int64())
	for i := range f.a {
		require.Equal(t, int64(0), debtOf(f.db, f.a[i].addr, debtOracle).Int64(), "no fine without a quorum")
	}
	// with the big staker voting the quorum holds
	f = newOFix(t, []int64{1, 1, 1, 9}, oracleParams(nil))
	r[3] = prices(100, 100)
	f.twoRounds(r, r)
	require.True(t, f.price("AAA-USD").Success)
}

func TestOracleNeedsMinReportersForAPriceAndForAFine(t *testing.T) {
	// two voters hold all the weight but the oracle asks of three
	f := newOFix(t, []int64{5, 5}, oracleParams(nil))
	r := map[int][]Report{0: prices(100, 100), 1: prices(500, 500)}
	f.twoRounds(r, r)
	require.False(t, f.price("AAA-USD").Success)
	require.Equal(t, int64(0), debtOf(f.db, f.a[1].addr, debtOracle).Int64())
	require.Equal(t, int64(0), debtOf(f.db, f.a[0].addr, debtOracle).Int64())
}

func TestOracleLastPriceStaysWhenARoundHasNoQuorum(t *testing.T) {
	f := newOFix(t, []int64{3, 3, 3}, oracleParams(nil))
	r := map[int][]Report{0: prices(100, 100), 1: prices(100, 100), 2: prices(100, 100)}
	for i, rep := range r {
		require.NoError(t, f.vote(i, 1, rep))
	}
	f.closeRound(1)
	for i, rep := range r {
		require.NoError(t, f.vote(i, 2, rep))
	}
	f.closeRound(2)
	require.Equal(t, int64(100), f.price("AAA-USD").Price.Int64())
	// the round 3: nobody votes. The price of the round 2 stays, success false
	f.closeRound(3)
	pi := f.price("AAA-USD")
	require.Equal(t, uint64(3), pi.Round)
	require.False(t, pi.Success)
	require.Equal(t, int64(100), pi.Price.Int64())
}

func TestOracleSeatsWhichCountAreTheLeastOfTheCommitAndTheClose(t *testing.T) {
	f := newOFix(t, []int64{3, 3, 3, 1}, oracleParams(func(o *params.ZBFTOracleConfig) { o.OutlierPercent = 100; o.SlashThreshold = 1 << 40 }))
	for i := range f.a {
		require.NoError(t, f.vote(i, 1, prices(100, 100)))
	}
	f.closeRound(1)
	// the voter 3 bonds 8 seats between its commit and its next vote: they do not count for the reveal
	require.NoError(t, f.a[3].bondMore(t, f.db, f.p, 8))
	require.NoError(t, f.vote(3, 2, prices(100, 100)))
	require.Equal(t, uint64(1), OracleVoter(f.db, f.a[3].addr).RevealSeats)
	require.Equal(t, uint64(9), OracleVoter(f.db, f.a[3].addr).CommitSeats, "the new commit has the new seats")
	// the voter 0 unbonds 2 seats before the close: its weight is the 1 left
	for i := 0; i < 3; i++ {
		if i != 3 {
			require.NoError(t, f.vote(i, 2, prices(100, 100)))
		}
	}
	require.NoError(t, Unbond(f.db, f.p, f.a[0].addr, 2, 15))
	// price by the weights 1, 3, 3, 1 (the prices of the round 1 are all 100): 100 either way; the weights are seen in the scores
	f.closeRound(2)
	require.Equal(t, int64(100), f.price("AAA-USD").Price.Int64())
}

func (a actor) bondMore(t *testing.T, db StateDB, p *Params, seats int64) error {
	return Bond(db, p, a.addr, big.NewInt(seats*1000), nil, nil)
}

func TestOracleWeightsOfTheReveal(t *testing.T) {
	// the weight is seen in the price: 1 seat at 100 and 3 at 120 and 3 at 120 (the voter with 3 seats which unbonds 2 counts 1)
	p := oracleParams(func(o *params.ZBFTOracleConfig) { o.OutlierPercent = 100; o.SlashThreshold = 1 << 40; o.MinReporters = 2 })
	f := newOFix(t, []int64{3, 1}, p)
	r := map[int][]Report{0: prices(120, 120), 1: prices(100, 100)}
	for i, rep := range r {
		require.NoError(t, f.vote(i, 1, rep))
	}
	f.closeRound(1)
	for i, rep := range r {
		require.NoError(t, f.vote(i, 2, rep))
	}
	require.NoError(t, Unbond(f.db, f.p, f.a[0].addr, 2, 15)) // 1 seat left
	f.closeRound(2)
	// the weights are 1 and 1: (120 + 100) / 2 = 110
	require.Equal(t, int64(110), f.price("AAA-USD").Price.Int64())
}

func TestOracleMissedRevealsAreFinedAfterTheThreshold(t *testing.T) {
	p := oracleParams(func(o *params.ZBFTOracleConfig) { o.RevealThreshold = 2; o.RevealReset = 10; o.MinReporters = 2 })
	f := newOFix(t, []int64{3, 3, 3}, p)
	// a voter is charged a missed reveal at the close of a round after one in which it committed and which it did not follow with a
	// vote (as the contract does: a voter which stops for good is charged once). The voter 2 votes every second round: it misses the
	// reveal of the rounds 2, 4 and 6
	for r := uint64(1); r <= 6; r++ {
		for i := 0; i < 2; i++ {
			require.NoError(t, f.vote(i, r, prices(100, 100)))
		}
		if r%2 == 1 {
			require.NoError(t, f.vote(2, r, prices(100, 100)))
		}
		f.closeRound(r)
		if r < 6 {
			require.Equal(t, int64(0), debtOf(f.db, f.a[2].addr, debtOracle).Int64(), "round %d", r)
		}
	}
	// 3 misses: more than the threshold 2: the cap penalty, 10% of 3000
	require.Equal(t, int64(300), debtOf(f.db, f.a[2].addr, debtOracle).Int64())
	require.Equal(t, uint64(0), OracleVoter(f.db, f.a[2].addr).Missed, "the count starts again")
	// the voters which were there are not fined
	require.Equal(t, int64(0), debtOf(f.db, f.a[0].addr, debtOracle).Int64())
}

func TestOracleAVoterWhichStopsForGoodIsChargedOnce(t *testing.T) {
	p := oracleParams(func(o *params.ZBFTOracleConfig) { o.RevealThreshold = 1; o.RevealReset = 10; o.MinReporters = 2 })
	f := newOFix(t, []int64{3, 3, 3}, p)
	for r := uint64(1); r <= 8; r++ {
		for i := 0; i < 2; i++ {
			require.NoError(t, f.vote(i, r, prices(100, 100)))
		}
		if r == 1 {
			require.NoError(t, f.vote(2, r, prices(100, 100)))
		}
		f.closeRound(r)
	}
	require.Equal(t, uint64(1), OracleVoter(f.db, f.a[2].addr).Missed)
	require.Equal(t, int64(0), debtOf(f.db, f.a[2].addr, debtOracle).Int64())
}

func TestOracleMissedRevealsOfAnotherWindowAreNotAdded(t *testing.T) {
	p := oracleParams(func(o *params.ZBFTOracleConfig) { o.RevealThreshold = 1; o.RevealReset = 3; o.MinReporters = 2 })
	f := newOFix(t, []int64{3, 3, 3}, p)
	step := func(r uint64) {
		for i := 0; i < 2; i++ {
			require.NoError(t, f.vote(i, r, prices(100, 100)))
		}
		if r%2 == 1 {
			require.NoError(t, f.vote(2, r, prices(100, 100)))
		}
		f.closeRound(r)
	}
	// misses at the close of the rounds 2 (window of the rounds 1..3) and 4 (window of 4..6): one in each, the threshold is 1
	for r := uint64(1); r <= 5; r++ {
		step(r)
	}
	require.Equal(t, int64(0), debtOf(f.db, f.a[2].addr, debtOracle).Int64())
	require.Equal(t, uint64(1), OracleVoter(f.db, f.a[2].addr).Missed, "one miss in the window of the round 4")
	// the miss of the round 6 is the second of its window: more than the threshold
	step(6)
	require.Equal(t, int64(300), debtOf(f.db, f.a[2].addr, debtOracle).Int64())
}

func TestOracleAFullRoundChargesNoMissedReveal(t *testing.T) {
	p := oracleParams(func(o *params.ZBFTOracleConfig) { o.MaxVoters = 2; o.MinReporters = 2; o.RevealThreshold = 1; o.RevealReset = 5 })
	f := newOFix(t, []int64{3, 3, 3}, p)
	require.NoError(t, f.vote(0, 1, prices(100, 100)))
	require.NoError(t, f.vote(2, 1, prices(100, 100)))
	f.closeRound(1)
	// the round 2 is filled by the voters 0 and 1; the voter 2 could not vote (the round is full), so it is not charged
	require.NoError(t, f.vote(0, 2, prices(100, 100)))
	require.NoError(t, f.vote(1, 2, prices(100, 100)))
	requireIs(t, f.vote(2, 2, prices(100, 100)), ErrOracleFull)
	f.closeRound(2)
	require.Equal(t, uint64(0), OracleVoter(f.db, f.a[2].addr).Missed)
}

func TestOracleSkippedRoundIsNoReveal(t *testing.T) {
	f := newOFix(t, []int64{3, 3, 3}, oracleParams(nil))
	for i := range f.a {
		require.NoError(t, f.vote(i, 1, prices(100, 100)))
	}
	f.closeRound(1)
	// the voter 0 skips the round 2 and votes in the 3: its reveal is for the round 2, not the 3; it is a first vote again
	for i := 1; i < 3; i++ {
		require.NoError(t, f.vote(i, 2, prices(100, 100)))
	}
	f.closeRound(2)
	require.Equal(t, uint64(1), OracleVoter(f.db, f.a[0].addr).Missed, "the skipped round is a missed reveal, counted at the close")
	require.NoError(t, f.vote(0, 3, prices(100, 100)))
	require.Equal(t, uint64(1), OracleVoter(f.db, f.a[0].addr).Missed, "the vote after a skipped round counts nothing more")
	require.Equal(t, uint64(0), OracleVoter(f.db, f.a[0].addr).ReportRound, "and has no report of the round 3")
}

func TestOracleHugeSpreadCannotOverflowOrFailTheBlock(t *testing.T) {
	// the median 1 and a price of 2^120-1: the ratio squared times the confidence times the base is beyond 256 bits in a naive code
	p := oracleParams(func(o *params.ZBFTOracleConfig) { o.SlashBaseBps = 10000; o.MinReporters = 4; o.SlashThreshold = 1 })
	f := newOFix(t, []int64{3, 3, 3, 3}, p)
	huge := new(big.Int).Sub(new(big.Int).Lsh(big.NewInt(1), 120), big.NewInt(1))
	r := map[int][]Report{0: prices(1, 1), 1: prices(1, 1), 2: prices(1, 1), 3: {{Price: huge, Confidence: 100}, rp(1, 100)}}
	f.twoRounds(r, r)
	// the cap is 10% of 3000
	require.Equal(t, int64(300), debtOf(f.db, f.a[3].addr, debtOracle).Int64())
	require.Equal(t, int64(1), f.price("AAA-USD").Price.Int64())
}

func TestOracleFinePaysBySeatsAndCannotTakeMoreThanTheStake(t *testing.T) {
	// a cap of 100% on a voter with 3 seats: all its seats go (three seats of 1000), the coin is burned
	p := oracleParams(func(o *params.ZBFTOracleConfig) { o.SlashCapBps = 10000; o.SlashBaseBps = 10000; o.MinReporters = 4 })
	f := newOFix(t, []int64{3, 3, 3, 3}, p)
	r := map[int][]Report{0: prices(100, 100), 1: prices(100, 100), 2: prices(100, 100), 3: prices(900, 100)}
	f.twoRounds(r, r)
	require.Equal(t, uint64(0), Seats(f.db, f.a[3].addr))
	require.Equal(t, int64(0), debtOf(f.db, f.a[3].addr, debtOracle).Int64())
	require.Equal(t, int64(3000), counter(f.db, cBurned).Int64())
	require.Equal(t, int64(9000), counter(f.db, cBonded).Int64())
	// a second fine of the same voter finds no stake to take
	require.NotPanics(t, func() { AddDebt(f.db, f.p, f.a[3].addr, debtOracle, capToRoom(big.NewInt(500), Stake(f.db, f.p, f.a[3].addr), debtOf(f.db, f.a[3].addr, debtOracle))) })
}

func TestOracleFineBurnsTheQueueToo(t *testing.T) {
	p := oracleParams(func(o *params.ZBFTOracleConfig) { o.SlashCapBps = 10000; o.SlashBaseBps = 10000; o.MinReporters = 4 })
	f := newOFix(t, []int64{3, 3, 3, 4}, p)
	r := map[int][]Report{0: prices(100, 100), 1: prices(100, 100), 2: prices(100, 100), 3: prices(900, 100)}
	for i, rep := range r {
		require.NoError(t, f.vote(i, 1, rep))
	}
	f.closeRound(1)
	for i, rep := range r {
		require.NoError(t, f.vote(i, 2, rep))
	}
	require.NoError(t, Unbond(f.db, f.p, f.a[3].addr, 3, 15)) // 3 seats in the queue, 1 bonded
	f.closeRound(2)
	// all the stake of the voter (the bonded seat and the queued ones) is burned
	require.Equal(t, uint64(0), Seats(f.db, f.a[3].addr))
	require.Equal(t, uint64(0), QueuedSeats(f.db, f.a[3].addr))
	require.Equal(t, int64(4000), counter(f.db, cBurned).Int64())
	require.Equal(t, int64(0), counter(f.db, cUnbonding).Int64())
}

// burnSeats is the loop of burnSeat in one step.
func TestBurnSeatsIsTheLoopOfBurnSeat(t *testing.T) {
	build := func() (*memState, actor) {
		db := newMem()
		a := newActor(t, 0)
		require.NoError(t, a.bond(t, db, testParams, 7))
		require.NoError(t, Unbond(db, testParams, a.addr, 2, 10))
		require.NoError(t, Unbond(db, testParams, a.addr, 1, 11))
		return db, a
	}
	for _, n := range []uint64{0, 1, 3, 4, 5, 6, 7, 100} {
		d1, a1 := build()
		var loop uint64
		for i := uint64(0); i < n; i++ {
			if !burnSeat(d1, testParams, a1.addr, debtSilent) {
				break
			}
			loop++
		}
		d2, a2 := build()
		bulk := burnSeats(d2, testParams, a2.addr, debtSilent, n)
		require.Equal(t, loop, bulk, "n=%d", n)
		require.Equal(t, Seats(d1, a1.addr), Seats(d2, a2.addr), "n=%d", n)
		require.Equal(t, QueuedSeats(d1, a1.addr), QueuedSeats(d2, a2.addr), "n=%d", n)
		require.Equal(t, ReadTotals(d1), ReadTotals(d2), "n=%d", n)
		// the same words of the queue
		for i := uint64(0); i < 4; i++ {
			require.Equal(t, d1.storage[slot(kQueue, addrHash(a1.addr), i)], d2.storage[slot(kQueue, addrHash(a2.addr), i)], "n=%d i=%d", n, i)
		}
		require.Equal(t, counter(d1, cActive), counter(d2, cActive), "n=%d", n)
	}
}

func TestOracleClosesOnlyAtTheLastBlockOfARoundAndOnlyWithAnOracle(t *testing.T) {
	db, p := newMem(), oracleParams(nil)
	for h := uint64(0); h < 100; h++ {
		if h%oracleP != 0 || h == 0 {
			ProcessOracle(db, p, h, 1)
			require.Empty(t, db.storage, "block %d", h)
		}
	}
	require.Equal(t, uint64(1), p.OracleRound(1))
	require.Equal(t, uint64(1), p.OracleRound(10))
	require.Equal(t, uint64(2), p.OracleRound(11))
	require.Equal(t, uint64(0), p.OracleRound(0))
	require.True(t, p.OracleCloses(10))
	require.False(t, p.OracleCloses(11))
	// no oracle: nothing, also at a multiple of the period
	off := *testParams
	ProcessOracle(db, &off, 30, 1)
	require.Empty(t, db.storage)
	require.False(t, off.OracleCloses(30))
	requireIs(t, Vote(db, &off, common.Address{1}, 1, common.Hash{}, common.Hash{}, nil), ErrOracleOff)
	_, err := Price(db, &off, "AAA-USD")
	requireIs(t, err, ErrOracleOff)
}

func TestOraclePriceKeepsTheLastRoundsOnly(t *testing.T) {
	f := newOFix(t, []int64{3, 3, 3}, oracleParams(nil))
	for r := uint64(1); r <= 20; r++ {
		for i := range f.a {
			require.NoError(t, f.vote(i, r, prices(int64(100+r), 5)))
		}
		f.closeRound(r)
	}
	_, ok := PriceOf(f.db, 0, 20)
	require.True(t, ok)
	_, ok = PriceOf(f.db, 0, 5)
	require.True(t, ok, "within the last 16")
	_, ok = PriceOf(f.db, 0, 4)
	require.False(t, ok, "the slot of the round 4 is the one of the round 20")
	pi := f.price("AAA-USD")
	require.Equal(t, uint64(20), pi.Round)
	// the reveal of the round 19 is aggregated in the 20: the price of the round 19 commit is 100+19
	require.Equal(t, int64(119), pi.Price.Int64())
}

func TestOracleCommitBindsTheChainTheVoterAndTheReports(t *testing.T) {
	a, b := common.Address{1}, common.Address{2}
	salt := common.Hash{7}
	base := OracleCommit(big.NewInt(1), a, salt, prices(1, 2))
	require.NotEqual(t, base, OracleCommit(big.NewInt(2), a, salt, prices(1, 2)))
	require.NotEqual(t, base, OracleCommit(big.NewInt(1), b, salt, prices(1, 2)))
	require.NotEqual(t, base, OracleCommit(big.NewInt(1), a, common.Hash{8}, prices(1, 2)))
	require.NotEqual(t, base, OracleCommit(big.NewInt(1), a, salt, prices(1, 3)))
	require.NotEqual(t, base, OracleCommit(big.NewInt(1), a, salt, []Report{rp(1, 99), rp(2, 100)}))
	require.NotEqual(t, base, OracleCommit(big.NewInt(1), a, salt, prices(1)))
	require.Equal(t, base, OracleCommit(big.NewInt(1), a, salt, prices(1, 2)))
}

func TestDecodeOracleVote(t *testing.T) {
	commit, salt := common.Hash{1}, common.Hash{2}
	in := EncodeOracleVote(0x07, commit, salt, prices(5, 6))
	c, s, reps, err := DecodeOracleVote(in[1:], 2)
	require.NoError(t, err)
	require.Equal(t, commit, c)
	require.Equal(t, salt, s)
	require.Equal(t, 2, len(reps))
	require.Equal(t, int64(6), reps[1].Price.Int64())
	require.Equal(t, uint8(100), reps[1].Confidence)
	// no reveal
	_, _, reps, err = DecodeOracleVote(EncodeOracleVote(0x07, commit, salt, nil)[1:], 2)
	require.NoError(t, err)
	require.Empty(t, reps)
	// a wrong count of reports, a short input, an input with a tail
	_, _, _, err = DecodeOracleVote(EncodeOracleVote(0x07, commit, salt, prices(5))[1:], 2)
	requireIs(t, err, ErrOracleInput)
	_, _, _, err = DecodeOracleVote(in[1:len(in)-1], 2)
	requireIs(t, err, ErrOracleInput)
	_, _, _, err = DecodeOracleVote(append(append([]byte{}, in[1:]...), 0), 2)
	requireIs(t, err, ErrOracleInput)
	_, _, _, err = DecodeOracleVote(in[1:20], 2)
	requireIs(t, err, ErrOracleInput)
}

// the rewards

func oracleRewardFixture(t *testing.T, seats []int64, keys int, mut func(*params.ZBFTOracleConfig)) *oFix {
	p := partParams()
	o := params.ZBFTOracleConfig{Symbols: []string{"AAA-USD", "BBB-USD"}, VotePeriod: oracleP, ShareBps: 2000, MinReporters: 3, MaxVoters: 8}.Resolved()
	if mut != nil {
		mut(&o)
	}
	p.Oracle = &o
	p.UnbondingPeriod = 100
	f := newOFix(t, seats, p)
	for i := 0; i < keys; i++ {
		bls := make([]byte, 48)
		bls[0], bls[1] = 0xb1, byte(i)
		addTermKey(f.db, f.a[i].addr, 0, sealsOf(keys)[i], bls)
	}
	return f
}

// the voters vote the rounds 1 to 4 (all in the term 0), the pool of the term 0 has 1000
func TestOracleScoresPayAShareOfThePoolAtTheSettlement(t *testing.T) {
	f := oracleRewardFixture(t, []int64{3, 3, 3, 3}, 4, nil)
	AddToRewardPool(f.db, f.p, 5, big.NewInt(1000))
	// the voter 3 has a price 100 off, so it is an outlier from the first reveal and earns no score
	r := map[int][]Report{0: prices(100, 100), 1: prices(100, 100), 2: prices(100, 100), 3: prices(100, 100)}
	for round := uint64(1); round <= 3; round++ {
		for i, rep := range r {
			require.NoError(t, f.vote(i, round, rep))
		}
		f.closeRound(round)
	}
	// the rounds 2 and 3 aggregated: each voter has 3 seats x 100 confidence x 2 symbols = 600 a round: 1200
	term := uint64(0)
	require.Equal(t, uint64(4), scorerCount(f.db, term))
	require.Equal(t, int64(1200), OracleScore(f.db, term, f.a[0].addr).Int64())
	require.Equal(t, int64(4800), scoreTotal(f.db, term).Int64())
	// the measure of the keys: all active
	for h := uint64(1); h <= 10; h++ {
		Measure(f.db, f.p, h, sealsOf(4), func(int) bool { return true })
	}
	FoldEpoch(f.db, f.p, 10, sealsOf(4))
	totalBefore := new(big.Int).Add(counter(f.db, cRewards), counter(f.db, cKeyRewards))
	for h := uint64(201); h <= 210; h++ {
		PruneKeys(f.db, f.p, h)
	}
	// the cut is 20% of 1000 = 200, 50 each by the scores; the keys share the 800: 200 each
	for i := range f.a {
		require.Equal(t, int64(250), KeyReward(f.db, f.a[i].addr).Int64(), "staker %d: 200 of the keys and 50 of the oracle", i)
	}
	require.Equal(t, int64(0), counter(f.db, cRewards).Int64(), "the pool is paid")
	require.Equal(t, int64(1000), counter(f.db, cKeyRewards).Int64())
	require.Equal(t, totalBefore, new(big.Int).Add(counter(f.db, cRewards), counter(f.db, cKeyRewards)), "the coin only moves")
	require.Equal(t, uint64(1), KeysPruned(f.db))
	// the scores are deleted
	require.Equal(t, uint64(0), scorerCount(f.db, term))
	require.Equal(t, int64(0), OracleScore(f.db, term, f.a[0].addr).Int64())
	require.Equal(t, int64(0), scoreTotal(f.db, term).Int64())
	require.Equal(t, int64(0), db0(f.db, slot(kPrune, common.Hash{}, slotOracleCut)).Int64())
	// a claim pays the reward
	paid, _, err := Claim(f.db, f.p, f.a[0].addr, 300)
	require.NoError(t, err)
	require.Equal(t, int64(250), paid.Int64())
}

func db0(db StateDB, k common.Hash) *big.Int { return db.GetState(Address, k).Big() }

func TestOracleScoresAreWeightedBySeatsNotByStakers(t *testing.T) {
	// one staker with 6 seats and six stakers... the score is by seats: 6 seats earn what 2 stakers of 3 earn
	f := oracleRewardFixture(t, []int64{6, 3, 3, 3}, 4, nil)
	r := map[int][]Report{0: prices(100, 100), 1: prices(100, 100), 2: prices(100, 100), 3: prices(100, 100)}
	for round := uint64(1); round <= 2; round++ {
		for i, rep := range r {
			require.NoError(t, f.vote(i, round, rep))
		}
		f.closeRound(round)
	}
	require.Equal(t, 2*OracleScore(f.db, 0, f.a[1].addr).Int64(), OracleScore(f.db, 0, f.a[0].addr).Int64())
}

func TestOracleOutlierEarnsNoScoreForTheSymbolItWasOutIn(t *testing.T) {
	f := oracleRewardFixture(t, []int64{3, 3, 3, 3}, 4, nil)
	r := map[int][]Report{0: prices(100, 100), 1: prices(100, 100), 2: prices(100, 100), 3: prices(300, 100)}
	for round := uint64(1); round <= 2; round++ {
		for i, rep := range r {
			require.NoError(t, f.vote(i, round, rep))
		}
		f.closeRound(round)
	}
	require.Equal(t, int64(0), OracleScore(f.db, 0, f.a[3].addr).Int64())
	require.Equal(t, int64(600), OracleScore(f.db, 0, f.a[0].addr).Int64())
}

func TestOracleSettlementWithNoKeysStillPaysTheScorers(t *testing.T) {
	// the term has no keys (n = 0) and scorers: the scorers are paid before the term ends
	f := oracleRewardFixture(t, []int64{3, 3, 3}, 0, nil)
	AddToRewardPool(f.db, f.p, 5, big.NewInt(900))
	r := map[int][]Report{0: prices(100, 100), 1: prices(100, 100), 2: prices(100, 100)}
	for round := uint64(1); round <= 2; round++ {
		for i, rep := range r {
			require.NoError(t, f.vote(i, round, rep))
		}
		f.closeRound(round)
	}
	require.Equal(t, uint64(3), scorerCount(f.db, 0))
	for h := uint64(201); h <= 205; h++ {
		PruneKeys(f.db, f.p, h)
	}
	// the cut is 20% of 900 = 180, 60 each; no key was active: the other 720 roll to the term 1
	for i := range f.a {
		require.Equal(t, int64(60), KeyReward(f.db, f.a[i].addr).Int64())
	}
	require.Equal(t, int64(720), RewardPool(f.db, 1).Int64())
	require.Equal(t, int64(720), counter(f.db, cRewards).Int64())
	require.Equal(t, int64(180), counter(f.db, cKeyRewards).Int64())
	require.Equal(t, uint64(1), KeysPruned(f.db))
}

func TestOracleSettlementWithTooLittlePoolPaysFloorsAndRollsTheDust(t *testing.T) {
	f := oracleRewardFixture(t, []int64{3, 3, 3}, 0, nil)
	AddToRewardPool(f.db, f.p, 5, big.NewInt(7)) // the cut is 1 coin for scores of hundreds
	r := map[int][]Report{0: prices(100, 100), 1: prices(100, 100), 2: prices(100, 100)}
	for round := uint64(1); round <= 2; round++ {
		for i, rep := range r {
			require.NoError(t, f.vote(i, round, rep))
		}
		f.closeRound(round)
	}
	for h := uint64(201); h <= 205; h++ {
		PruneKeys(f.db, f.p, h)
	}
	// 1 coin shared by three equal scores: 0 each (floor); nothing is lost: the pool rolls on whole
	paid := new(big.Int)
	for i := range f.a {
		paid.Add(paid, KeyReward(f.db, f.a[i].addr))
	}
	require.Equal(t, int64(0), paid.Int64())
	require.Equal(t, int64(7), RewardPool(f.db, 1).Int64())
	require.Equal(t, int64(7), counter(f.db, cRewards).Int64())
}

func TestOracleWithoutShareKeepsNoScores(t *testing.T) {
	f := oracleRewardFixture(t, []int64{3, 3, 3}, 3, func(o *params.ZBFTOracleConfig) { o.ShareBps = 0 })
	r := map[int][]Report{0: prices(100, 100), 1: prices(100, 100), 2: prices(100, 100)}
	for round := uint64(1); round <= 2; round++ {
		for i, rep := range r {
			require.NoError(t, f.vote(i, round, rep))
		}
		f.closeRound(round)
	}
	require.Equal(t, uint64(0), scorerCount(f.db, 0))
	for k := range f.db.storage {
		_ = k
	}
	require.Equal(t, int64(0), OracleScore(f.db, 0, f.a[0].addr).Int64())
}

func TestSettlementIsTheSameWithTheOracleOff(t *testing.T) {
	// the settlement of the keys without an oracle is what it was: the same state as the fixture of the rewards
	f := newRewardFixture(t, 4, 1000, []int{3}, 8)
	f.settle(201)
	for i := 0; i < 3; i++ {
		require.Equal(t, int64(333), KeyReward(f.db, f.stakers[i].addr).Int64())
	}
	require.Equal(t, int64(1), RewardPool(f.db, 1).Int64())
}

// the boundaries

func TestOracleAReportAtTheThresholdIsNotAnOutlier(t *testing.T) {
	// the median 100; 90 is 10 percent off: not an outlier at the threshold 10 (more than it is); 89 is 11
	run := func(low int64) *oFix {
		f := newOFix(t, []int64{3, 3, 3, 3}, oracleParams(nil))
		r := map[int][]Report{0: prices(100, 100), 1: prices(100, 100), 2: prices(100, 100), 3: prices(low, 100)}
		f.twoRounds(r, r)
		return f
	}
	f := run(90)
	// the mean of 100, 100, 100 and 90: (300 + 90) / 4 = 97 (floor of 97.5)
	require.Equal(t, int64(97), f.price("AAA-USD").Price.Int64(), "90 counts: it is not an outlier")
	f = run(89)
	require.Equal(t, int64(100), f.price("AAA-USD").Price.Int64(), "89 is an outlier")
}

func TestOracleDifferenceIsTruncatedTowardZero(t *testing.T) {
	// the median 1000, a report 1105: 10.5 percent above, truncated to 10: not an outlier. A floor would make it 11
	f := newOFix(t, []int64{3, 3, 3, 3}, oracleParams(nil))
	r := map[int][]Report{0: prices(1000, 100), 1: prices(1000, 100), 2: prices(1000, 100), 3: prices(1105, 100)}
	f.twoRounds(r, r)
	// the mean of 1000 x 3 and 1105: 4105 / 4 = 1026
	require.Equal(t, int64(1026), f.price("AAA-USD").Price.Int64())
	// and a report 10.5 percent below the median is not one either: median 1000, report 895 (10.5 percent below: the ratio is +10.5)
	f = newOFix(t, []int64{3, 3, 3, 3}, oracleParams(nil))
	r = map[int][]Report{0: prices(1000, 100), 1: prices(1000, 100), 2: prices(1000, 100), 3: prices(895, 100)}
	f.twoRounds(r, r)
	require.Equal(t, int64(973), f.price("AAA-USD").Price.Int64(), "(3000 + 895) / 4")
}

func TestOracleQuorumAtTheBoundaryHolds(t *testing.T) {
	// the quorum is half of the bonded seats: the voters hold exactly half (6 of 12): it holds (at least)
	p := oracleParams(func(o *params.ZBFTOracleConfig) { o.QuorumBps = 5000; o.MinReporters = 2 })
	f := newOFix(t, []int64{3, 3, 3, 3}, p)
	r := map[int][]Report{0: prices(100, 100), 1: prices(100, 100)}
	f.twoRounds(r, r)
	require.True(t, f.price("AAA-USD").Success, "exactly the quorum is a quorum")
	// one seat less is not
	f = newOFix(t, []int64{3, 2, 3, 4}, p)
	r = map[int][]Report{0: prices(100, 100), 1: prices(100, 100)}
	f.twoRounds(r, r)
	require.False(t, f.price("AAA-USD").Success, "5 of 12 is not half")
}

func TestOracleAReportOfAnotherRoundIsNotHeard(t *testing.T) {
	// the voter 3 reveals in the round 2 and not in the round 3 (its reveal does not open its commit): its report of the round 2 is not
	// used in the round 3. With four voters asked for, the round 3 has no price
	p := oracleParams(func(o *params.ZBFTOracleConfig) { o.MinReporters = 4 })
	f := newOFix(t, []int64{3, 3, 3, 3}, p)
	for r := uint64(1); r <= 3; r++ {
		for i := 0; i < 3; i++ {
			require.NoError(t, f.vote(i, r, prices(100, 100)))
		}
		if r < 3 {
			require.NoError(t, f.vote(3, r, prices(100, 100)))
		} else {
			// a wrong reveal: another price than the commit
			commit := OracleCommit(f.p.ChainID, f.a[3].addr, common.Hash{3}, prices(100, 100))
			require.NoError(t, Vote(f.db, f.p, f.a[3].addr, (r-1)*oracleP+1, commit, f.salts[3], prices(7, 7)))
		}
		f.closeRound(r)
		if r == 2 {
			require.True(t, f.price("AAA-USD").Success, "four heard in the round 2")
		}
	}
	require.False(t, f.price("AAA-USD").Success, "three heard in the round 3: no price")
	require.Equal(t, int64(100), f.price("AAA-USD").Price.Int64(), "the price of the round before stays")
}

func TestOracleMissedRevealsAtTheVoteDoNotCrossAWindow(t *testing.T) {
	p := oracleParams(func(o *params.ZBFTOracleConfig) { o.RevealThreshold = 2; o.RevealReset = 3; o.MinReporters = 2 })
	f := newOFix(t, []int64{3, 3, 3}, p)
	wrong := func(i int, r uint64) {
		commit := OracleCommit(f.p.ChainID, f.a[i].addr, common.Hash{byte(r)}, prices(100, 100))
		require.NoError(t, Vote(f.db, f.p, f.a[i].addr, (r-1)*oracleP+1, commit, common.Hash{0xee}, prices(1, 1)))
	}
	require.NoError(t, f.vote(0, 1, prices(100, 100)))
	wrong(0, 2) // the round 2: window 0
	require.Equal(t, uint64(1), OracleVoter(f.db, f.a[0].addr).Missed)
	wrong(0, 3) // the round 3: window 0
	require.Equal(t, uint64(2), OracleVoter(f.db, f.a[0].addr).Missed)
	wrong(0, 4) // the round 4: window 1: the count starts again
	require.Equal(t, uint64(1), OracleVoter(f.db, f.a[0].addr).Missed)
}

// more scorers than a chunk of the settlement: the term ends only when all of them are paid
func TestOracleSettlementOfMoreScorersThanAChunk(t *testing.T) {
	const voters = SettleChunk + 6
	f := oracleRewardFixture(t, make([]int64, 0), 0, func(o *params.ZBFTOracleConfig) { o.MaxVoters = 128 })
	for i := 0; i < voters; i++ {
		a := newActor(t, i)
		require.NoError(t, a.bond(t, f.db, f.p, 3))
		f.a = append(f.a, a)
	}
	AddToRewardPool(f.db, f.p, 5, big.NewInt(1_000_000))
	for round := uint64(1); round <= 2; round++ {
		for i := range f.a {
			require.NoError(t, f.vote(i, round, prices(100, 100)))
		}
		f.closeRound(round)
	}
	require.Equal(t, uint64(voters), scorerCount(f.db, 0))
	PruneKeys(f.db, f.p, 201)
	require.Equal(t, uint64(0), KeysPruned(f.db), "a chunk of the scorers is paid, the term is not over")
	paid := 0
	for i := range f.a {
		if KeyReward(f.db, f.a[i].addr).Sign() > 0 {
			paid++
		}
	}
	require.Equal(t, SettleChunk, paid, "a chunk of the scorers is paid in a block")
	PruneKeys(f.db, f.p, 202)
	require.Equal(t, uint64(1), KeysPruned(f.db), "the term ends with the last scorer")
	for i := range f.a {
		require.Equal(t, int64(200000/voters), KeyReward(f.db, f.a[i].addr).Int64(), "voter %d", i)
	}
	// the coin only moves: the pool of the term is the key rewards and the rest in the pool of the next term
	require.Equal(t, int64(1_000_000), new(big.Int).Add(counter(f.db, cRewards), counter(f.db, cKeyRewards)).Int64())
	require.Equal(t, int64(0), scoreTotal(f.db, 0).Int64())
}

// the debts of the oracle are in the room which a penalty is capped to, and in what a claim nets

func TestSilentPenaltyIsCappedByTheOracleDebtToo(t *testing.T) {
	f := newRewardFixture(t, 4, 1000, []int{3}, 8)
	// the silent staker owes the oracle 2980 of its stake of 3000: the silent penalty (50) has room for 20
	setDebt(f.db, f.stakers[3].addr, debtOracle, big.NewInt(2980))
	f.settle(201)
	require.Equal(t, int64(20), SilentDebt(f.db, f.stakers[3].addr).Int64())
}

func TestClaimNetsTheOracleDebt(t *testing.T) {
	db, a := newMem(), newActor(t, 0)
	require.NoError(t, a.bond(t, db, testParams, 3))
	require.NoError(t, Unbond(db, testParams, a.addr, 1, 10))
	setDebt(db, a.addr, debtOracle, big.NewInt(300)) // less than a seat: it waits for a claim
	paid, _, err := Claim(db, testParams, a.addr, 10+testParams.UnbondingPeriod)
	require.NoError(t, err)
	require.Equal(t, int64(700), paid.Int64(), "the seat minus the debt")
	require.Equal(t, int64(0), debtOf(db, a.addr, debtOracle).Int64())
	require.Equal(t, int64(300), counter(db, cBurned).Int64(), "the debt is burned")
}
