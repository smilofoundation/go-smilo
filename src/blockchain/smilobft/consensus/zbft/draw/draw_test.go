package draw

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"math"
	"math/rand"
	"sort"
	"testing"

	"github.com/ethereum/go-ethereum/crypto"
)

func keysN(n int) [][]byte {
	out := make([][]byte, n)
	for i := range out {
		out[i] = []byte(fmt.Sprintf("key-%05d", i))
	}
	return out
}

func seedOf(i uint64) Seed {
	var s Seed
	binary.BigEndian.PutUint64(s[:8], i)
	return Seed(crypto.Keccak256Hash(s[:]))
}

func TestCommitteeIsDeterministicAndIgnoresTheOrderOfTheKeys(t *testing.T) {
	keys := keysN(50)
	want, err := Committee(seedOf(1), keys, 10)
	if err != nil || len(want) != 10 {
		t.Fatalf("%v %d", err, len(want))
	}
	for trial := 0; trial < 20; trial++ {
		shuffled := append([][]byte{}, keys...)
		rand.New(rand.NewSource(int64(trial))).Shuffle(len(shuffled), func(i, j int) { shuffled[i], shuffled[j] = shuffled[j], shuffled[i] })
		got, err := Committee(seedOf(1), shuffled, 10)
		if err != nil {
			t.Fatal(err)
		}
		for i := range want {
			if !bytes.Equal(want[i], got[i]) {
				t.Fatalf("trial %d: the committee depends on the order of the keys", trial)
			}
		}
	}
	other, _ := Committee(seedOf(2), keys, 10)
	same := true
	for i := range want {
		same = same && bytes.Equal(want[i], other[i])
	}
	if same {
		t.Fatal("two seeds gave the same committee")
	}
	// the committee is in the canonical order and has no key twice
	if !sort.SliceIsSorted(want, func(i, j int) bool { return bytes.Compare(want[i], want[j]) < 0 }) {
		t.Fatal("not in the canonical order")
	}
	seen := map[string]bool{}
	for _, k := range want {
		if seen[string(k)] {
			t.Fatal("a key twice")
		}
		seen[string(k)] = true
	}
}

func TestCommitteeEdges(t *testing.T) {
	keys := keysN(5)
	for _, m := range []int{5, 6, 100} {
		got, err := Committee(seedOf(3), keys, m)
		if err != nil || len(got) != 5 {
			t.Fatalf("m=%d: %v %d", m, err, len(got))
		}
	}
	if got, err := Committee(seedOf(3), keys, 0); err != nil || len(got) != 0 {
		t.Fatalf("m=0: %v %d", err, len(got))
	}
	if got, err := Committee(seedOf(3), nil, 3); err != nil || len(got) != 0 {
		t.Fatalf("no keys: %v %d", err, len(got))
	}
	if _, err := Committee(seedOf(3), keys, -1); err != ErrSize {
		t.Fatalf("negative size: %v", err)
	}
	if _, err := Committee(seedOf(3), [][]byte{[]byte("a"), []byte("a")}, 1); err != ErrDuplicateKey {
		t.Fatalf("duplicate: %v", err)
	}
	if _, err := Committee(seedOf(3), [][]byte{[]byte("a"), {}}, 1); err != ErrEmptyKey {
		t.Fatalf("empty: %v", err)
	}
	// the input is not changed
	in := keysN(8)
	shuffled := append([][]byte{}, in[3:]...)
	shuffled = append(shuffled, in[:3]...)
	before := fmt.Sprint(shuffled)
	Committee(seedOf(9), shuffled, 4)
	if fmt.Sprint(shuffled) != before {
		t.Fatal("the input was reordered")
	}
}

// Every key has the same chance, also pairs: the frequency of each key and of each pair is the one of the model, within
// five standard deviations (the seeds are the numbers 0..n, so the test does not change from run to run).
func TestCommitteeIsUniform(t *testing.T) {
	const n, m, draws = 12, 4, 60000
	keys := keysN(n)
	idx := map[string]int{}
	for i, k := range keys {
		idx[string(k)] = i
	}
	single := make([]int, n)
	pair := map[[2]int]int{}
	for d := 0; d < draws; d++ {
		c, err := Committee(seedOf(uint64(d)), keys, m)
		if err != nil {
			t.Fatal(err)
		}
		for i, a := range c {
			single[idx[string(a)]]++
			for _, b := range c[i+1:] {
				pair[[2]int{idx[string(a)], idx[string(b)]}]++
			}
		}
	}
	p := float64(m) / n
	sd := math.Sqrt(float64(draws) * p * (1 - p))
	for i, got := range single {
		if math.Abs(float64(got)-float64(draws)*p) > 5*sd {
			t.Errorf("key %d chosen %d times, want %.0f +- %.0f", i, got, float64(draws)*p, 5*sd)
		}
	}
	pp := float64(m*(m-1)) / float64(n*(n-1))
	psd := math.Sqrt(float64(draws) * pp * (1 - pp))
	if len(pair) != n*(n-1)/2 {
		t.Errorf("%d pairs seen, want %d", len(pair), n*(n-1)/2)
	}
	for k, got := range pair {
		if math.Abs(float64(got)-float64(draws)*pp) > 5*psd {
			t.Errorf("pair %v chosen %d times, want %.0f +- %.0f", k, got, float64(draws)*pp, 5*psd)
		}
	}
}

// below has no modulo bias: for a bound which does not divide 2^64 every residue gets the same number of accepted values.
func TestBelowIsUniform(t *testing.T) {
	s := newStream(seedOf(77))
	const n, draws = 6, 120000
	var count [n]int
	for i := 0; i < draws; i++ {
		count[s.below(n)]++
	}
	sd := math.Sqrt(float64(draws) / n * (1 - 1.0/n))
	for v, c := range count {
		if math.Abs(float64(c)-float64(draws)/n) > 5*sd {
			t.Errorf("value %d seen %d times, want %d +- %.0f", v, c, draws/n, 5*sd)
		}
	}
	// a bound close to 2^64 (where the modulo bias would be large) still stays below the bound
	big := uint64(math.MaxUint64/2 + 3)
	for i := 0; i < 1000; i++ {
		if s.below(big) >= big {
			t.Fatal("above the bound")
		}
	}
	if s.below(1) != 0 {
		t.Fatal("below(1)")
	}
}

// The committees of fixed seeds and keys are pinned: the draw is integer only, so every platform gets these. They are
// also the output of an independent implementation (testdata/crosscheck.py: its own Keccak-256 and sampling).
func TestCommitteeFixtures(t *testing.T) {
	keys := keysN(100)
	for _, tt := range []struct {
		seed uint64
		m    int
		want string
	}{
		{0, 5, "key-00016 key-00047 key-00060 key-00064 key-00090"},
		{1, 5, "key-00000 key-00008 key-00080 key-00087 key-00095"},
		{42, 7, "key-00012 key-00020 key-00034 key-00048 key-00057 key-00082 key-00086"},
	} {
		got, err := Committee(seedOf(tt.seed), keys, tt.m)
		if err != nil {
			t.Fatal(err)
		}
		var names string
		for i, k := range got {
			if i > 0 {
				names += " "
			}
			names += string(k)
		}
		if names != tt.want {
			t.Errorf("seed %d, m %d: %s, want %s", tt.seed, tt.m, names, tt.want)
		}
	}
}

func TestDeriveSeed(t *testing.T) {
	prev := seedOf(5)
	w := []Contribution{[]byte("a"), nil, []byte("c")}
	base := DeriveSeed(1, 7, prev, w)
	if base != DeriveSeed(1, 7, prev, w) {
		t.Fatal("not deterministic")
	}
	for name, other := range map[string]Seed{
		"chain":        DeriveSeed(2, 7, prev, w),
		"epoch":        DeriveSeed(1, 8, prev, w),
		"previous":     DeriveSeed(1, 7, seedOf(6), w),
		"one output":   DeriveSeed(1, 7, prev, []Contribution{[]byte("a"), nil, []byte("d")}),
		"order":        DeriveSeed(1, 7, prev, []Contribution{[]byte("c"), nil, []byte("a")}),
		"missing":      DeriveSeed(1, 7, prev, []Contribution{[]byte("a"), []byte("b"), []byte("c")}),
		"empty":        DeriveSeed(1, 7, prev, []Contribution{[]byte("a"), []byte{}, []byte("c")}),
		"shorter":      DeriveSeed(1, 7, prev, w[:2]),
		"extra absent": DeriveSeed(1, 7, prev, append(append([]Contribution{}, w...), nil)),
	} {
		if other == base {
			t.Errorf("%s: the seed did not change", name)
		}
	}
	// the place of a contribution matters: [x, nil] and [nil, x] differ
	if DeriveSeed(1, 1, prev, []Contribution{[]byte("x"), nil}) == DeriveSeed(1, 1, prev, []Contribution{nil, []byte("x")}) {
		t.Fatal("the place of a contribution does not matter")
	}
	if len(base.String()) != 64 {
		t.Fatal("string")
	}
}

// The odds of the issue (252), reproduced: a committee of n members, each adversarial with the probability p, is bad when
// at least a third of it is. 17,520 epochs a year (30 minute epochs).
func TestOddsOfTheIssue(t *testing.T) {
	const epoch = 1800.0
	for _, tt := range []struct {
		n       int
		a, b    uint64
		perYear float64
	}{
		{100, 1, 5, 12.9}, {200, 1, 5, 0.093}, {400, 1, 5, 3.1e-6},
		{100, 1, 4, 483}, {200, 1, 4, 76.5}, {400, 1, 4, 1.52}, {600, 1, 4, 0.052},
	} {
		got := PerYear(BadCommitteeBinomial(tt.n, tt.a, tt.b), epoch)
		if math.Abs(got-tt.perYear)/tt.perYear > 0.03 {
			t.Errorf("n=%d p=%d/%d: %.4g a year, want %.4g", tt.n, tt.a, tt.b, got, tt.perYear)
		}
	}
	// without replacement the odds are lower the smaller the number of seats is (25%, 200 members)
	for _, tt := range []struct {
		seeds   uint64
		perYear float64
	}{{10000, 70}, {2000, 49}, {1000, 28}} {
		got := PerYear(BadCommitteeHypergeometric(200, tt.seeds, tt.seeds/4), epoch)
		if math.Abs(got-tt.perYear)/tt.perYear > 0.06 {
			t.Errorf("%d seats: %.4g a year, want %.4g", tt.seeds, got, tt.perYear)
		}
	}
	// a committee of three needs one adversarial member: all the same arithmetic
	if q := BadCommitteeBinomial(3, 1, 2); math.Abs(q-0.875) > 1e-12 {
		t.Errorf("n=3 p=1/2: %v", q)
	}
	if !math.IsNaN(BadCommitteeBinomial(0, 1, 2)) || !math.IsNaN(BadCommitteeBinomial(3, 3, 2)) || !math.IsNaN(BadCommitteeHypergeometric(5, 3, 1)) {
		t.Fatal("bad arguments are NaN")
	}
}
