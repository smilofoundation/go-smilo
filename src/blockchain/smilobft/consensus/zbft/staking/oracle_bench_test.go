package staking

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
)

func actorOf(tb testing.TB) actor {
	nk, err := crypto.GenerateKey()
	if err != nil {
		tb.Fatal(err)
	}
	sk, err := blst.RandKey()
	if err != nil {
		tb.Fatal(err)
	}
	return actor{addr: crypto.PubkeyToAddress(nk.PublicKey), key: sk.PublicKey().Marshal(), secret: sk}
}

// closeFixture is a chain with `voters` stakers (1 to 5 seats) who revealed `symbols` prices in the round 2, ready for the close of that
// round. Every 50th voter reports three times the price: an outlier.
func closeFixture(tb testing.TB, voters, symbols int) (*memState, *Params, []actor) {
	syms := make([]string, symbols)
	for i := range syms {
		syms[i] = string(rune('A'+i)) + "AA-USD"
	}
	p := oracleParams(func(o *params.ZBFTOracleConfig) { o.Symbols = syms; o.MaxVoters = uint64(voters); o.MinReporters = 3 })
	db := newMem()
	var actors []actor
	for i := 0; i < voters; i++ {
		a := actorOf(tb)
		if err := Bond(db, p, a.addr, big.NewInt(int64(1+i%5)*1000), a.key, a.pop(p)); err != nil {
			tb.Fatal(err)
		}
		actors = append(actors, a)
	}
	reps := func(i int) []Report {
		out := make([]Report, symbols)
		for s := range out {
			price := int64(1000 + (i*7+s)%40)
			if i%50 == 0 {
				price *= 3
			}
			out[s] = Report{Price: big.NewInt(price), Confidence: 100}
		}
		return out
	}
	pending, salts := map[int][]Report{}, map[int]common.Hash{}
	for r := uint64(1); r <= 2; r++ {
		for i := range actors {
			next := reps(i)
			salt := common.BigToHash(big.NewInt(int64(1000*r) + int64(i)))
			commit := OracleCommit(p.ChainID, actors[i].addr, salt, next)
			if err := Vote(db, p, actors[i].addr, (r-1)*oracleP+1, commit, salts[i], pending[i]); err != nil {
				tb.Fatal(err)
			}
			pending[i], salts[i] = next, salt
		}
		if r == 1 {
			ProcessOracle(db, p, oracleP, 1)
		}
	}
	return db, p, actors
}

func copyMem(m *memState) *memState {
	c := &memState{storage: make(map[common.Hash]common.Hash, len(m.storage)), nonce: m.nonce}
	for k, v := range m.storage {
		c.storage[k] = v
	}
	return c
}

// The work of the close of a round of the biggest oracle (256 voters, 8 symbols): once for each vote period, in no other block.
func BenchmarkOracleClose256x8(b *testing.B) {
	base, p, _ := closeFixture(b, 256, 8)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		db := copyMem(base)
		b.StartTimer()
		ProcessOracle(db, p, 2*oracleP, 2)
	}
}

func TestOracleCloseOfTheBiggestRound(t *testing.T) {
	db, p, actors := closeFixture(t, 256, 8)
	ProcessOracle(db, p, 2*oracleP, 2)
	require.Equal(t, uint64(2), OracleHead(db))
	for s := 0; s < 8; s++ {
		pi, ok := PriceOf(db, s, 2)
		require.True(t, ok)
		require.True(t, pi.Success, "symbol %d", s)
		require.True(t, pi.Price.Cmp(big.NewInt(1000)) >= 0 && pi.Price.Cmp(big.NewInt(1040)) < 0, "the outliers are not in the price of %d: %s", s, pi.Price)
	}
	// the outliers (every 50th voter) are fined, the others are not
	for i, a := range actors {
		if i%50 == 0 {
			require.True(t, debtOf(db, a.addr, debtOracle).Sign() > 0 || Seats(db, a.addr) < uint64(1+i%5), "the outlier %d is fined", i)
		} else {
			require.Equal(t, 0, debtOf(db, a.addr, debtOracle).Sign(), "the voter %d is not", i)
			require.Equal(t, uint64(1+i%5), Seats(db, a.addr))
		}
	}
	require.Equal(t, uint64(0), OracleVotes(db, 1), "the votes of the round before are deleted")
}
