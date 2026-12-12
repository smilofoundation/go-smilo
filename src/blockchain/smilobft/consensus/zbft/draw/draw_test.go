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
		"shorter":      DeriveSeed(1, 7, prev, w[:2]),
		"extra absent": DeriveSeed(1, 7, prev, append(append([]Contribution{}, w...), nil)),
	} {
		if other == base {
			t.Errorf("%s: the seed did not change", name)
		}
	}
	// nil and empty are the same thing: nothing
	if DeriveSeed(1, 7, prev, []Contribution{[]byte("a"), []byte{}, []byte("c")}) != base {
		t.Fatal("an empty contribution is not the same as a missing one")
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

// A bound for which the modulo bias is large: n = 3 * 2^62, so the residues below 2^62 can be reached twice by a plain
// x % n and the others once. Uniform: a third of the values is below 2^62.
func TestBelowHasNoBiasForALargeBound(t *testing.T) {
	s := newStream(seedOf(99))
	const n = uint64(3) << 62
	const draws = 30000
	low := 0
	for i := 0; i < draws; i++ {
		if s.below(n) < uint64(1)<<62 {
			low++
		}
	}
	sd := math.Sqrt(float64(draws) * (1.0 / 3) * (2.0 / 3))
	if math.Abs(float64(low)-float64(draws)/3) > 5*sd {
		t.Fatalf("%d of %d below 2^62, want %d +- %.0f: modulo bias", low, draws, draws/3, 5*sd)
	}
}

// The input of the seed hash is read one way only: every window of up to three contributions out of a set which has
// the absent, the empty, short ones, and ones which look like the framing, has its own seed.
func TestDeriveSeedIsInjectiveOnSmallWindows(t *testing.T) {
	idx1 := []byte{0, 0, 0, 0, 0, 0, 0, 1}
	look := func(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
	pool := []Contribution{nil, []byte("a"), []byte("ab"), {0}, {0, 0, 0, 0, 0, 0, 0, 1, 0}, {0, 0, 0, 0, 0, 0, 0, 0, 1}, look([]byte("b"), idx1, []byte{1}, []byte("c")), look([]byte("a"), idx1, []byte{1}, []byte("b"))}
	// the framing look-alikes: [a, b|idx1|1|c] and [a|idx1|1|b, c] must not meet (they do without the length prefix)
	if DeriveSeed(1, 1, seedOf(1), []Contribution{[]byte("a"), look([]byte("b"), idx1, []byte{1}, []byte("c"))}) ==
		DeriveSeed(1, 1, seedOf(1), []Contribution{look([]byte("a"), idx1, []byte{1}, []byte("b")), []byte("c")}) {
		t.Fatal("the framing is ambiguous")
	}
	prev := seedOf(1)
	seen := map[Seed]string{}
	var walk func(w []Contribution)
	walk = func(w []Contribution) {
		key := fmt.Sprintf("%q/%v", w, func() []bool {
			b := make([]bool, len(w))
			for i, c := range w {
				b[i] = c == nil
			}
			return b
		}())
		s := DeriveSeed(1, 1, prev, w)
		if old, ok := seen[s]; ok {
			t.Fatalf("two windows, one seed: %s and %s", old, key)
		}
		seen[s] = key
		if len(w) == 3 {
			return
		}
		for _, c := range pool {
			walk(append(append([]Contribution{}, w...), c))
		}
	}
	walk(nil)
	if want := 1 + 8 + 64 + 512; len(seen) != want {
		t.Fatalf("%d windows walked", len(seen))
	}
}

// Exact values, computed independently with Python fractions (Fraction, math.comb): the sums are exact, so the floats agree
// to 1e-12.
func TestOddsExactValues(t *testing.T) {
	for _, tt := range []struct {
		name string
		got  float64
		want float64
	}{
		{"binomial n=600 p=1/4", BadCommitteeBinomial(600, 1, 4), 2.971821966910835e-06},
		{"binomial n=200 p=1/5", BadCommitteeBinomial(200, 1, 5), 5.323933363539384e-06},
		{"binomial n=7 p=3/10", BadCommitteeBinomial(7, 3, 10), 0.3529305},
		{"hypergeometric n=200 s=10000 adv=2500", BadCommitteeHypergeometric(200, 10000, 2500), 0.0040191055304488795},
		{"hypergeometric n=50 s=173 adv=40", BadCommitteeHypergeometric(50, 173, 40), 0.02662236067595696},
		{"hypergeometric n=600 s=10000 adv=2500", BadCommitteeHypergeometric(600, 10000, 2500), 1.4370419751934122e-06},
	} {
		if math.Abs(tt.got-tt.want)/tt.want > 1e-12 {
			t.Errorf("%s: %.17g, want %.17g", tt.name, tt.got, tt.want)
		}
	}
	if PerYear(1, 1800) != 17520 || PerYear(0.5, 3600) != 4380 || !math.IsNaN(PerYear(1, 0)) {
		t.Fatal("PerYear")
	}
	if !math.IsNaN(BadCommitteeBinomial(MaxOddsN+1, 1, 2)) || !math.IsNaN(BadCommitteeHypergeometric(5, math.MaxUint64, 3)) || !math.IsNaN(BadCommitteeHypergeometric(5, 1<<63, 1<<62)) {
		t.Fatal("the limits are NaN")
	}
	if BadCommitteeBinomial(3000, 1, 1000) != 0 {
		t.Fatal("a probability below the float range is 0")
	}
}

// The words of the stream: the counter is eight bytes, so it is pinned past 255 and past 65535 (a counter of one or two
// bytes would pass the fixtures which need two hashes). The same words are in testdata/crosscheck.py.
func TestStreamWords(t *testing.T) {
	s := newStream(seedOf(0))
	got := map[int]uint64{}
	for i := 0; i <= 262144; i++ {
		w := s.next64()
		switch i {
		case 0, 1, 4, 1020, 1024, 262144:
			got[i] = w
		}
	}
	for i, w := range pinnedWords {
		if got[i] != w {
			t.Errorf("word %d: %#x, want %#x", i, got[i], w)
		}
	}
}

// A committee which needs more than 255 hashes of the stream (1,200 members of 2,000 keys: about 1,200 words): the
// result is pinned by its keccak, and it is the output of the independent implementation too.
func TestLargeCommitteeFixture(t *testing.T) {
	c, err := Committee(seedOf(5), keysN(2000), 1200)
	if err != nil || len(c) != 1200 {
		t.Fatalf("%v %d", err, len(c))
	}
	h := crypto.NewKeccakState()
	for _, k := range c {
		h.Write(k)
	}
	var sum [32]byte
	h.Read(sum[:])
	if got := fmt.Sprintf("%x", sum[:]); got != largeCommitteeHash {
		t.Fatalf("committee hash %s, want %s", got, largeCommitteeHash)
	}
}

// The input is not aliased: changing a key after the draw does not change the committee.
func TestCommitteeCopiesTheKeys(t *testing.T) {
	keys := [][]byte{[]byte("x"), []byte("y"), []byte("z")}
	c, _ := Committee(seedOf(1), keys, 2)
	first := string(c[0])
	keys[0][0] = 'q'
	keys[1][0] = 'q'
	keys[2][0] = 'q'
	if string(c[0]) != first {
		t.Fatal("the committee aliases the input")
	}
	all, _ := Committee(seedOf(1), [][]byte{[]byte("x")}, 5)
	all[0][0] = 'q'
	// (no panic and no shared memory with the caller)
	_ = all
}

// Small exact cases of the odds, worked by hand: four members need two adversarial ones (ceil(4/3) = 2).
func TestOddsSmallCases(t *testing.T) {
	// binomial n=4, p=1/2: P(X >= 2) = (6+4+1)/16
	if q := BadCommitteeBinomial(4, 1, 2); math.Abs(q-11.0/16) > 1e-12 {
		t.Errorf("binomial: %v", q)
	}
	// hypergeometric: 4 drawn from 8 seats of which 2 are adversarial: P(X >= 2) = C(2,2)*C(6,2)/C(8,4) = 15/70
	if q := BadCommitteeHypergeometric(4, 8, 2); math.Abs(q-15.0/70) > 1e-12 {
		t.Errorf("hypergeometric: %v", q)
	}
	// ceil(100/3) = 34, not 33
	if q := BadCommitteeBinomial(100, 1, 3); !(q < 0.5 && q > 0.4) {
		t.Errorf("n=100 p=1/3: %v", q)
	}
}

// The words of the stream at the counters 0, 0 (word 1), 1 (word 4), 255 (word 1020), 256 (word 1024) and 65536 (word 262144)
// for the seed of the number 0, from the independent implementation.
var pinnedWords = map[int]uint64{
	0: 0x1f136f22add79bc4, 1: 0xfccb6335ac403041, 4: 0x3d16213bdbc8d076, 1020: 0xac6723cdbc05d9f3, 1024: 0xcf6cee684dee5b07, 262144: 0x9f46b9ee0424b389,
}

const largeCommitteeHash = "4ce4ec5fe54d07d8a126e24c786a2291d78aa78974ffe81c4d5802be0ab782cc"

func TestKeccakVectors(t *testing.T) {
	// the vectors which testdata/crosscheck.py asserts for its own Keccak-256
	for in, want := range map[string]string{
		"":    "c5d2460186f7233c927e7db2dcc703c0e500b653ca82273b7bfad8045d85a470",
		"abc": "4e03657aea45a94fc7d47ba826c8d667c0d1e6e33a64a036ec44f58fa12d6c45",
	} {
		if got := fmt.Sprintf("%x", crypto.Keccak256([]byte(in))); got != want {
			t.Errorf("%q: %s", in, got)
		}
	}
	b := make([]byte, 200)
	for i := range b {
		b[i] = byte(i)
	}
	if got := fmt.Sprintf("%x", crypto.Keccak256(b)); got != "bfb0aa97863e797943cf7c33bb7e880bb4543f3d2703c0923c6901c2af57b890" {
		t.Errorf("200 bytes: %s", got)
	}
}
