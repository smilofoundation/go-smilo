package core

import (
	"errors"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
)

// What a node needs of the history to know the committee of an old height is the epoch headers: nothing else (no bodies, no
// receipts, no state). These tests make the headers of a long chain and nothing more, in the key-value store and in a real
// freezer which is closed and opened again, and ask for the committee of every height.

const retentionPeriod = 10 // the blocks of an epoch of the test chains

// retentionMember is the committee of the epoch k: one member whose address says which epoch it is.
func retentionMember(k uint64) types.CommitteeMember {
	return types.CommitteeMember{Address: common.BigToAddress(new(big.Int).SetUint64(k + 1)), VotingPower: big.NewInt(1), ConsensusKeyBytes: retentionKey}
}

// a valid BLS public key (the header refuses a committee with a key which is not one)
var retentionKey = func() []byte {
	k, err := blst.RandKey()
	if err != nil {
		panic(err)
	}
	return k.PublicKey().Marshal()
}()

// retentionHeaders makes the chain of headers of `epochs` epochs: the block k*period carries the epoch which follows it.
func retentionHeaders(epochs uint64) []*types.Header {
	headers := make([]*types.Header, 0, epochs*retentionPeriod+1)
	var parent common.Hash
	for n := uint64(0); n <= epochs*retentionPeriod; n++ {
		h := &types.Header{ParentHash: parent, Number: new(big.Int).SetUint64(n), Difficulty: big.NewInt(1), Time: n, Extra: []byte{}, MixDigest: types.ZBFTDigest}
		if n > 0 {
			h.ProposerSeal = make([]byte, 65)
		}
		if n%retentionPeriod == 0 {
			k := n / retentionPeriod
			prev := uint64(0)
			if k > 0 {
				prev = n - retentionPeriod
			}
			h.Epoch = &types.Epoch{
				PreviousEpochBlock: new(big.Int).SetUint64(prev),
				NextEpochBlock:     new(big.Int).SetUint64(n + retentionPeriod),
				Committee:          &types.Committee{Members: []types.CommitteeMember{retentionMember(k)}},
				OmissionDelta:      big.NewInt(5),
				Eip1559:            zbftEip1559(),
			}
		}
		parent = h.Hash()
		headers = append(headers, h)
	}
	return headers
}

func retentionConfig() *params.ChainConfig {
	return &params.ChainConfig{ChainID: big.NewInt(61), ZBFT: &params.ZBFTConfig{EpochPeriod: retentionPeriod}}
}

// retentionChain writes the epoch headers only (the key-value store, no body, no receipt, no state) and returns the header chain with
// its head epoch header set.
func retentionChain(t testing.TB, headers []*types.Header) (*HeaderChain, ethdb.Database) {
	db := rawdb.NewMemoryDatabase()
	var last *types.Header
	for _, h := range headers {
		if h.Epoch == nil {
			continue
		}
		rawdb.WriteHeader(db, h)
		rawdb.WriteCanonicalHash(db, h.Hash(), h.Number.Uint64())
		last = h
	}
	hc, err := NewHeaderChain(db, retentionConfig(), ethash.NewFaker(), func() bool { return false })
	require.NoError(t, err)
	hc.SetCurrentHeadEpochHeader(last)
	return hc, db
}

func requireEpoch(t testing.TB, hc *HeaderChain, height uint64) {
	t.Helper()
	info, err := hc.EpochByHeight(height)
	require.NoError(t, err, "height %d", height)
	k := (height - 1) / retentionPeriod
	require.Equal(t, k*retentionPeriod, info.EpochBlock.Uint64(), "the epoch block of the height %d", height)
	require.Equal(t, (k+1)*retentionPeriod, info.Epoch.NextEpochBlock.Uint64())
	require.Equal(t, retentionMember(k).Address, info.Epoch.Committee.Members[0].Address, "the committee of the height %d", height)
}

// The committee of every height back to the first block is found from the epoch headers alone, however old.
func TestZBFTCommitteeOfAnyOldHeightNeedsTheEpochHeadersOnly(t *testing.T) {
	const epochs = 600
	hc, db := retentionChain(t, retentionHeaders(epochs))
	// no body, no receipt and no state was written: only headers
	require.Nil(t, rawdb.ReadBody(db, hc.GetCanonicalHash(retentionPeriod), retentionPeriod))
	for h := uint64(1); h <= epochs*retentionPeriod; h += 3 {
		requireEpoch(t, hc, h)
	}
	for _, h := range []uint64{1, retentionPeriod, retentionPeriod + 1, epochs * retentionPeriod} { // the edges of the epochs
		requireEpoch(t, hc, h)
	}
	// the head epoch header holds the committee of the epoch which follows it: the heights of that epoch are known, a height beyond is not
	info, err := hc.EpochByHeight(epochs*retentionPeriod + 1)
	require.NoError(t, err)
	require.Equal(t, uint64(epochs*retentionPeriod), info.EpochBlock.Uint64())
	_, err = hc.EpochByHeight(epochs*retentionPeriod + retentionPeriod + 1)
	require.True(t, errors.Is(err, consensus.ErrOutOfEpochRange), "a height of the future is refused: %v", err)
}

// A missing epoch header is an error for the heights of its epoch, never another committee. On a ZBFT chain an epoch whose own header the
// node has is found without the walk, so a hole does not hide the others; a chain which is not ZBFT walks the previous epoch blocks and the
// hole stops the walk.
func TestZBFTMissingEpochHeaderFailsTheLookupClosed(t *testing.T) {
	const epochs = 60
	for name, zbft := range map[string]bool{"zbft": true, "walk": false} {
		t.Run(name, func(t *testing.T) {
			hc, db := retentionChain(t, retentionHeaders(epochs))
			if !zbft {
				hc.config = &params.ChainConfig{ChainID: big.NewInt(61)}
			}
			hole := hc.GetHeaderByNumber(30 * retentionPeriod)
			rawdb.DeleteHeader(db, hole.Hash(), hole.Number.Uint64())
			rawdb.DeleteCanonicalHash(db, hole.Number.Uint64())
			hc.headerCache.Purge()
			requireEpoch(t, hc, 59*retentionPeriod)   // above the hole: found
			requireEpoch(t, hc, 31*retentionPeriod+1) // the epoch just above the hole
			for _, h := range []uint64{30*retentionPeriod + 1, 30*retentionPeriod + 5, 31 * retentionPeriod} {
				_, err := hc.EpochByHeight(h) // the epoch of the missing header
				require.True(t, errors.Is(err, consensus.ErrOutOfEpochRange), "height %d: %v", h, err)
			}
			if zbft {
				requireEpoch(t, hc, 15*retentionPeriod+1) // its own header is there
				requireEpoch(t, hc, 1)
			} else {
				_, err := hc.EpochByHeight(15*retentionPeriod + 1) // the walk can not pass the hole
				require.True(t, errors.Is(err, consensus.ErrOutOfEpochRange), "walk: %v", err)
			}
		})
	}
}

// The direct lookup gives what the walk gives: every height of a chain with a recovery fork, the head epoch and the genesis epoch.
func TestZBFTDirectEpochLookupEqualsTheWalk(t *testing.T) {
	const epochs = 120
	hc, _ := retentionChain(t, retentionHeaders(epochs))
	cfg := retentionConfig()
	cfg.ZBFT.RecoveryForks = []params.ZBFTRecoveryFork{{Block: 331, Members: []params.ZBFTRecoveryMember{{Address: common.Address{9}, ConsensusKey: retentionKey}}}}
	hc.config = cfg
	for h := uint64(1); h <= epochs*retentionPeriod+retentionPeriod; h++ {
		got, err := hc.EpochByHeight(h)
		require.NoError(t, err, "height %d", h)
		head, err := hc.walkEpochHeaders(hc.CurrentHeadEpochHeader(), h)
		require.NoError(t, err, "height %d", h)
		want, err := ZBFTRecoveryEpoch(cfg, &types.EpochInfo{EpochBlock: new(big.Int).Set(head.Number), Epoch: *head.Epoch.Copy()}, h)
		require.NoError(t, err)
		require.Equal(t, want.EpochBlock.Uint64(), got.EpochBlock.Uint64(), "height %d", h)
		require.Equal(t, want.Epoch.NextEpochBlock.Uint64(), got.Epoch.NextEpochBlock.Uint64(), "height %d", h)
		require.Equal(t, want.Epoch.PreviousEpochBlock.Uint64(), got.Epoch.PreviousEpochBlock.Uint64(), "height %d", h)
		require.Equal(t, want.Epoch.Committee.Members[0].Address, got.Epoch.Committee.Members[0].Address, "height %d", h)
	}
	// a period in the config which is not the one of the headers: the direct header does not hold the height, the walk answers
	cfg.ZBFT.EpochPeriod = retentionPeriod * 2
	hc.config = cfg
	for _, h := range []uint64{1, 55, 333, 777} {
		info, err := hc.EpochByHeight(h)
		require.NoError(t, err)
		require.Less(t, info.EpochBlock.Uint64(), h)
		require.GreaterOrEqual(t, info.Epoch.NextEpochBlock.Uint64(), h)
	}
}

// A head epoch pointer which points at a header the node does not have: the header chain starts from the genesis epoch, and a height
// beyond it is refused (the lookup does not invent a committee).
func TestZBFTHeadEpochPointerWithoutItsHeaderFailsClosed(t *testing.T) {
	headers := retentionHeaders(60)
	db := rawdb.NewMemoryDatabase()
	for _, h := range headers {
		if h.Epoch != nil && h.Number.Uint64() != 60*retentionPeriod {
			rawdb.WriteHeader(db, h)
			rawdb.WriteCanonicalHash(db, h.Hash(), h.Number.Uint64())
		}
	}
	rawdb.WriteEpochHeaderHash(db, headers[60*retentionPeriod].Hash()) // its header was never stored
	hc, err := NewHeaderChain(db, retentionConfig(), ethash.NewFaker(), func() bool { return false })
	require.NoError(t, err)
	_, err = hc.EpochByHeight(45 * retentionPeriod)
	require.True(t, errors.Is(err, consensus.ErrOutOfEpochRange), "out of range: %v", err)
	requireEpoch(t, hc, 1) // the genesis epoch is the head epoch of that header chain: its own heights are right
}

// The same, with the headers in a freezer on disk (the way a node keeps old history), closed and opened again: the old committees
// come back, and the freezer has no tail (nothing below the genesis was removed).
func TestZBFTCommitteesOfAFrozenChainSurviveARestart(t *testing.T) {
	const epochs = 300
	headers := retentionHeaders(epochs)
	dir := t.TempDir()
	open := func() ethdb.Database {
		db, err := rawdb.NewLevelDBDatabaseWithFreezer(dir+"/chaindata", 16, 16, dir+"/ancient", "", false)
		require.NoError(t, err)
		return db
	}
	db := open()
	blocks := make([]*types.Block, len(headers))
	receipts := make([]types.Receipts, len(headers))
	for i, h := range headers {
		blocks[i] = types.NewBlockWithHeader(h)
	}
	_, err := rawdb.WriteAncientBlocks(db, blocks, receipts, big.NewInt(1))
	require.NoError(t, err)
	last := headers[len(headers)-1]
	for _, h := range headers { // the numbers stay in the key-value store, as they do after the freezer moved a block
		rawdb.WriteHeaderNumber(db, h.Hash(), h.Number.Uint64())
	}
	rawdb.WriteHeadHeaderHash(db, last.Hash())
	rawdb.WriteHeadBlockHash(db, last.Hash())
	rawdb.WriteCanonicalHash(db, headers[0].Hash(), 0) // the genesis stays in the key-value store
	for _, h := range headers {
		if h.Epoch != nil && h.Number.Sign() > 0 {
			rawdb.WriteEpochHeaderHash(db, h.Hash()) // the last one written is the head epoch
		}
	}
	require.NoError(t, db.Close())

	db = open()
	defer db.Close()
	tail, err := db.Tail()
	require.NoError(t, err)
	require.Zero(t, tail, "no header was removed")
	hc, err := NewHeaderChain(db, retentionConfig(), ethash.NewFaker(), func() bool { return false })
	require.NoError(t, err)
	require.Equal(t, last.Hash(), hc.CurrentHeadEpochHeader().Hash())
	for h := uint64(1); h <= epochs*retentionPeriod; h += 7 {
		requireEpoch(t, hc, h)
	}
	requireEpoch(t, hc, epochs*retentionPeriod)
	requireEpoch(t, hc, 1)
}

// A recovery fork of an old epoch is applied from the headers alone: its epoch has the committee of the fork, the others are not touched.
func TestZBFTRecoveryForkOfAnOldEpochNeedsTheHeadersOnly(t *testing.T) {
	hc, _ := retentionChain(t, retentionHeaders(200))
	cfg := retentionConfig()
	member := common.Address{9}
	cfg.ZBFT.RecoveryForks = []params.ZBFTRecoveryFork{{Block: 41, Members: []params.ZBFTRecoveryMember{{Address: member, ConsensusKey: retentionKey}}}}
	hc.config = cfg
	info, err := hc.EpochByHeight(45) // the epoch 40 to 50 holds the fork block
	require.NoError(t, err)
	require.Equal(t, member, info.Epoch.Committee.Members[0].Address)
	requireEpoch(t, hc, 35) // the epochs before and after the fork are the ones of the headers
	requireEpoch(t, hc, 61)
	requireEpoch(t, hc, 1)
}

// The cost of the lookup of the committee of an old height (height 1, with no header in the cache): "direct" is EpochByHeight, which reads
// the epoch header at its number; "walk" is the way before this release (the epoch headers followed back from the head), still the fallback.
func BenchmarkEpochByHeightOfAnOldHeight(b *testing.B) {
	for _, epochs := range []uint64{10, 1000, 10000} {
		headers := retentionHeaders(epochs)
		hc, _ := retentionChain(b, headers)
		head := headers[len(headers)-1]
		b.Run(big.NewInt(int64(epochs)).String()+"epochs/direct", func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				hc.headerCache.Purge() // no header in the cache: what a lookup of an height long ago costs
				if _, err := hc.EpochByHeight(1); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(big.NewInt(int64(epochs)).String()+"epochs/walk", func(b *testing.B) {
			for i := 0; i < b.N; i++ {
				hc.headerCache.Purge()
				if _, err := hc.walkEpochHeaders(head, 1); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// The default period of the helper is the one of the config's own method (the genesis and the checks of the config use that one).
func TestZBFTDefaultEpochPeriodIsOne(t *testing.T) {
	require.Equal(t, uint64(DefaultZBFTEpochPeriod), (&params.ZBFTConfig{}).EpochPeriodBlocks())
}

// The helper alone, at the edges of an epoch: the heights 1 + k*period .. (k+1)*period are in the header of the block k*period, the head
// epoch header holds the next epoch, a header above the head is not an epoch the chain has.
func TestZBFTEpochHeaderOfAHeightAtTheEdges(t *testing.T) {
	headers := retentionHeaders(5) // epoch headers at 0, 10 .. 50; the head epoch header is 50
	hc, _ := retentionChain(t, headers)
	head := headers[50]
	for height, want := range map[uint64]uint64{
		1: 0, 10: 0, // the last height of the first epoch is the next epoch block of its header
		11: 10, 20: 10, 21: 20, 40: 30, 41: 40, 50: 40,
		51: 50, 60: 50, // the head epoch header holds the heights up to the next epoch block
	} {
		got := hc.zbftEpochHeader(head, height)
		require.NotNil(t, got, "height %d", height)
		require.Equal(t, want, got.Number.Uint64(), "height %d", height)
	}
	require.Nil(t, hc.zbftEpochHeader(head, 0), "no height 0")
	require.Nil(t, hc.zbftEpochHeader(head, 61), "an epoch above the head epoch header is not there")
	require.Nil(t, hc.zbftEpochHeader(headers[30], 41), "an epoch above the head given")
	require.NotNil(t, hc.zbftEpochHeader(headers[30], 31))

	// not ZBFT: never
	other := &HeaderChain{config: &params.ChainConfig{ChainID: big.NewInt(61)}}
	require.Nil(t, other.zbftEpochHeader(head, 15))
}

// A config with no epoch period is the default period: the epoch headers are at the multiples of DefaultZBFTEpochPeriod.
func TestZBFTDirectEpochLookupWithTheDefaultPeriod(t *testing.T) {
	db := rawdb.NewMemoryDatabase()
	var last *types.Header
	for k := uint64(0); k <= 3; k++ {
		n := k * DefaultZBFTEpochPeriod
		prev := uint64(0)
		if k > 0 {
			prev = n - DefaultZBFTEpochPeriod
		}
		h := &types.Header{Number: new(big.Int).SetUint64(n), Difficulty: big.NewInt(1), Time: n, Extra: []byte{}, MixDigest: types.ZBFTDigest,
			Epoch: &types.Epoch{PreviousEpochBlock: new(big.Int).SetUint64(prev), NextEpochBlock: new(big.Int).SetUint64(n + DefaultZBFTEpochPeriod),
				Committee:     &types.Committee{Members: []types.CommitteeMember{retentionMember(k)}},
				OmissionDelta: big.NewInt(5), Eip1559: zbftEip1559()}}
		if n > 0 {
			h.ProposerSeal = make([]byte, 65)
		}
		rawdb.WriteHeader(db, h)
		rawdb.WriteCanonicalHash(db, h.Hash(), n)
		last = h
	}
	cfg := retentionConfig()
	cfg.ZBFT.EpochPeriod = 0
	hc, err := NewHeaderChain(db, cfg, ethash.NewFaker(), func() bool { return false })
	require.NoError(t, err)
	hc.SetCurrentHeadEpochHeader(last)
	for height, k := range map[uint64]uint64{1: 0, DefaultZBFTEpochPeriod: 0, DefaultZBFTEpochPeriod + 1: 1, 2 * DefaultZBFTEpochPeriod: 1, 2*DefaultZBFTEpochPeriod + 5: 2} {
		info, err := hc.EpochByHeight(height)
		require.NoError(t, err, "height %d", height)
		require.Equal(t, k*DefaultZBFTEpochPeriod, info.EpochBlock.Uint64(), "height %d", height)
		require.Equal(t, retentionMember(k).Address, info.Epoch.Committee.Members[0].Address)
		direct := hc.zbftEpochHeader(last, height)
		require.NotNil(t, direct, "height %d goes the direct way", height)
		require.Equal(t, k*DefaultZBFTEpochPeriod, direct.Number.Uint64())
	}
}

// A header at the number of an epoch which holds no epoch (the database was changed): the direct way does not use it, and the walk
// decides.
func TestZBFTEpochHeaderWithoutAnEpochIsNotUsed(t *testing.T) {
	headers := retentionHeaders(5)
	_, db := retentionChain(t, headers)
	plain := &types.Header{ParentHash: headers[19].Hash(), Number: big.NewInt(20), Difficulty: big.NewInt(1), Time: 20, Extra: []byte{}, MixDigest: types.ZBFTDigest, ProposerSeal: make([]byte, 65)}
	rawdb.WriteHeader(db, plain)
	rawdb.WriteCanonicalHash(db, plain.Hash(), 20)
	hc, err := NewHeaderChain(db, retentionConfig(), ethash.NewFaker(), func() bool { return false })
	require.NoError(t, err)
	hc.SetCurrentHeadEpochHeader(headers[50])
	got := hc.GetHeaderByNumber(20)
	require.NotNil(t, got, "the header is readable")
	require.Nil(t, got.Epoch)
	require.Nil(t, hc.zbftEpochHeader(headers[50], 25), "no epoch in it: not used")
	require.NotNil(t, hc.zbftEpochHeader(headers[50], 15), "the others are")
}
