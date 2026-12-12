package ethash

import (
	"bytes"
	"math/big"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/params"
)

func fork(n uint64) *uint64 { return &n }

// ECIP-1099: the epoch has 30000 blocks before the fork block and 60000 from it on.
func TestEpochLengthSwitchesAtTheForkBlock(t *testing.T) {
	f := fork(11_700_000)
	for _, tt := range []struct {
		block, length uint64
		ecip          *uint64
	}{
		{0, 30000, nil}, {11_699_999, 30000, f}, {11_700_000, 60000, f}, {11_700_001, 60000, f}, {50_000_000, 60000, f}, {50_000_000, 30000, nil},
	} {
		if got := calcEpochLength(tt.block, tt.ecip); got != tt.length {
			t.Errorf("block %d: length %d, want %d", tt.block, got, tt.length)
		}
	}
	// the numbers of the ECIP: the epoch 390 of 30000 blocks becomes the epoch 195 of 60000
	if calcEpoch(11_699_999, 30000) != 389 || calcEpoch(11_700_000, 60000) != 195 {
		t.Fatal("epochs at the fork block")
	}
	// Mordor: block 2,520,000 is epoch 84 before and 42 after
	if calcEpoch(2_520_000, 30000) != 84 || calcEpoch(2_520_000, 60000) != 42 {
		t.Fatal("Mordor epochs")
	}
}

// The seed of an epoch of 60000 blocks is the seed of the two epochs of 30000 blocks it covers: it is hashed 2*epoch
// times (ECIP-1099: "keep using the old epoch length here so seeds don't overlap"), the size is the one of its number.
func TestSeedHashDoesNotChangeItsDivisor(t *testing.T) {
	if !bytes.Equal(seedHash(195, 60000), seedHash(390, 30000)) {
		t.Fatal("the seed of epoch 195 of 60000 blocks is not the seed of epoch 390 of 30000 blocks")
	}
	if bytes.Equal(seedHash(195, 60000), seedHash(195, 30000)) {
		t.Fatal("the seeds of the two epoch 195 must differ: they are not the same epoch")
	}
	if !bytes.Equal(seedHash(0, 30000), make([]byte, 32)) || !bytes.Equal(seedHash(0, 60000), make([]byte, 32)) {
		t.Fatal("the seed of epoch 0 is zero")
	}
	// SeedHash of a block is the seed of its epoch, whatever block of the epoch it is
	f := fork(60000)
	if !bytes.Equal(SeedHash(60000, f), SeedHash(119999, f)) || bytes.Equal(SeedHash(119999, f), SeedHash(120000, f)) {
		t.Fatal("SeedHash is by epoch")
	}
	if !bytes.Equal(SeedHash(30000, f), seedHash(1, 30000)) {
		t.Fatal("before the fork the seed is the one of Ethash")
	}
	// the sizes come from the epoch number, so they grow half as fast: the DAG at the fork is smaller
	if cacheSize(195) != cacheSizes[195] || datasetSize(195) != datasetSizes[195] || datasetSize(195) >= datasetSize(389) {
		t.Fatal("sizes by epoch")
	}
}

// The caches and datasets are kept by epoch number AND length: the epoch 195 of 30000 blocks and the one of 60000 blocks are
// two items, and the epoch after the last of the old length is the first of the new length.
func TestEpochKeysAcrossTheFork(t *testing.T) {
	e := &Ethash{config: Config{ECIP1099Block: fork(11_700_000)}}
	cur, next := e.epochOf(11_699_999)
	if cur != (epochKey{389, 30000}) || next != (epochKey{195, 60000}) {
		t.Fatalf("before the fork: %v %v", cur, next)
	}
	cur, next = e.epochOf(11_700_000)
	if cur != (epochKey{195, 60000}) || next != (epochKey{196, 60000}) {
		t.Fatalf("at the fork: %v %v", cur, next)
	}
	l := newlru("cache", 4, newCache)
	a, _ := l.get(epochKey{195, 30000}, epochKey{196, 30000})
	b, _ := l.get(epochKey{195, 60000}, epochKey{196, 60000})
	if a == b {
		t.Fatal("two epochs of the same number are one item")
	}
	// the future item is generated again when the epoch number drops at the fork
	l = newlru("cache", 4, newCache)
	_, f1 := l.get(epochKey{389, 30000}, epochKey{195, 60000})
	if f1 == nil {
		t.Fatal("no future item before the fork")
	}
	item, _ := l.get(epochKey{195, 60000}, epochKey{196, 60000})
	if item != f1 {
		t.Fatal("the future item is not the one used at the fork")
	}
	// an older epoch asked later does not bring the future item back
	_, f2 := l.get(epochKey{10, 30000}, epochKey{11, 30000})
	if f2 != nil {
		t.Fatal("an old epoch made a new future item")
	}
}

// The files of the old epochs are removed whatever their length is, the files of the current ones stay.
func TestRemoveOldFilesOfEveryLength(t *testing.T) {
	dir := t.TempDir()
	names := []string{
		"cache-R23-30000-5-aaaaaaaaaaaaaaaa", "cache-R23-30000-380-bbbbbbbbbbbbbbbb", "cache-R23-30000-389-cccccccccccccccc",
		"cache-R23-60000-195-dddddddddddddddd", "cache-R23-60000-196-eeeeeeeeeeeeeeee", "cache-R23-60000-196-eeeeeeeeeeeeeeee.tmp123",
		"full-R23-30000-5-aaaaaaaaaaaaaaaa", "cache-R22-30000-5-old", "notours",
		"cache-R23-1-1-my-notes.txt", "cache-R23-30000-18446744073709551615-ffffffffffffffff", "cache-R23-60000-194-ffffffffffffffff",
	}
	// 194*60000 = 11,640,000 is exactly the horizon: it goes (the epochs which start at or before it)
	if err := os.Mkdir(filepath.Join(dir, "cache-R23-30000-2-adir"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// the epoch 196 of 60000 blocks starts at block 11,760,000; two epochs are kept: the files which start at or below
	// 11,760,000 - 2*60000 = 11,640,000 go (epoch 5 and 380 of 30000: 150000 and 11,400,000)
	removeOld(dir, "cache", epochKey{196, 60000}, 2)
	left := map[string]bool{}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		left[e.Name()] = true
	}
	for n, want := range map[string]bool{
		"cache-R23-30000-5-aaaaaaaaaaaaaaaa": false, "cache-R23-30000-380-bbbbbbbbbbbbbbbb": false,
		"cache-R23-30000-389-cccccccccccccccc": true, "cache-R23-60000-195-dddddddddddddddd": true, "cache-R23-60000-196-eeeeeeeeeeeeeeee": true,
		"cache-R23-60000-196-eeeeeeeeeeeeeeee.tmp123": true, "full-R23-30000-5-aaaaaaaaaaaaaaaa": true, "cache-R22-30000-5-old": true, "notours": true,
		// not made by the engine: a name with a short seed, a directory, an epoch which overflows, a file at the horizon
		"cache-R23-1-1-my-notes.txt": true, "cache-R23-30000-2-adir": true, "cache-R23-30000-18446744073709551615-ffffffffffffffff": true,
		"cache-R23-60000-194-ffffffffffffffff": false,
	} {
		if left[n] != want {
			t.Errorf("%s: kept %v, want %v", n, left[n], want)
		}
	}
}

// The seal hash which the miner works on is the one the verifier checks, also for a header with a base fee (London): the
// light verification used HashNoNonce, which leaves the base fee out, and refused every mined block.
func TestSealVerifiesWithABaseFee(t *testing.T) {
	e := NewTester()
	defer e.Close()
	header := &types.Header{
		Number: big.NewInt(1), Difficulty: big.NewInt(100), BaseFee: big.NewInt(7), GasLimit: 1, Time: 1,
		ParentHash: common.Hash{1}, Coinbase: common.Address{2},
	}
	block := types.NewBlockWithHeader(header)
	results := make(chan *types.Block, 1)
	stop := make(chan struct{})
	sealed, err := e.Seal(nil, block, stop)
	if err != nil || sealed == nil {
		t.Fatalf("seal: %v %v", sealed, err)
	}
	_ = results
	if err := e.verifySeal(nil, sealed.Header(), false); err != nil {
		t.Fatalf("a sealed header with a base fee does not verify: %v", err)
	}
	if err := e.verifySeal(nil, sealed.Header(), true); err != nil {
		t.Fatalf("the full dataset path: %v", err)
	}
	// and the base fee is in the work: another base fee is another seal
	other := sealed.Header()
	other.BaseFee = big.NewInt(8)
	if err := e.verifySeal(nil, other, false); err == nil {
		t.Fatal("a header with another base fee passed")
	}
}

// The real engine checks the seal of a chain with isSmilo; the shims (fakers, tester) do not, as before.
func TestRealEngineChecksTheSealOfAnIsSmiloChain(t *testing.T) {
	cfg := &params.ChainConfig{IsSmilo: true}
	chain := fixedConfigChain{cfg: cfg}
	header := &types.Header{Number: big.NewInt(1), Difficulty: big.NewInt(1 << 20), Time: 1}
	if err := NewTester().verifySeal(chain, header, false); err != nil {
		t.Fatalf("the tester skips the checks of an isSmilo chain: %v", err)
	}
	real := New(Config{CachesInMem: 1, CachesOnDisk: 0, DatasetsInMem: 1})
	defer real.Close()
	if err := real.verifySeal(chain, header, false); err == nil {
		t.Fatal("the real engine accepted an unsealed header of an isSmilo chain")
	}
}

// fixedConfigChain is a chain reader which only has a config: the seal checks ask for nothing else.
type fixedConfigChain struct {
	consensus.ChainHeaderReader
	cfg *params.ChainConfig
}

func (c fixedConfigChain) Config() *params.ChainConfig { return c.cfg }
