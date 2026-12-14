package eth

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
)

const historyPeriod = 10

var historyKey = func() []byte {
	k, err := blst.RandKey()
	if err != nil {
		panic(err)
	}
	return k.PublicKey().Marshal()
}()

func historyConfig() *params.ChainConfig {
	return &params.ChainConfig{ChainID: big.NewInt(61), ZBFT: &params.ZBFTConfig{EpochPeriod: historyPeriod}}
}

// historyChain writes the headers of a chain of `blocks` blocks (the epoch headers at the multiples of the period) into the database.
func historyChain(t testing.TB, db ethdb.KeyValueWriter, blocks uint64) []*types.Header {
	return historyChainPeriod(t, db, blocks, historyPeriod)
}

func historyChainPeriod(t testing.TB, db ethdb.KeyValueWriter, blocks, period uint64) []*types.Header {
	var (
		headers []*types.Header
		parent  common.Hash
	)
	for n := uint64(0); n <= blocks; n++ {
		h := &types.Header{ParentHash: parent, Number: new(big.Int).SetUint64(n), Difficulty: big.NewInt(1), Time: n, Extra: []byte{}, MixDigest: types.ZBFTDigest}
		if n > 0 {
			h.ProposerSeal = make([]byte, 65)
		}
		if n%period == 0 {
			prev := uint64(0)
			if n > 0 {
				prev = n - period
			}
			h.Epoch = &types.Epoch{
				PreviousEpochBlock: new(big.Int).SetUint64(prev), NextEpochBlock: new(big.Int).SetUint64(n + period),
				Committee:     &types.Committee{Members: []types.CommitteeMember{{Address: common.Address{1}, VotingPower: big.NewInt(1), ConsensusKeyBytes: historyKey}}},
				OmissionDelta: big.NewInt(5),
				Eip1559: &types.Eip1559Params{MinBaseFee: new(big.Int), BaseFeeChangeDenominator: new(big.Int).SetUint64(params.DefaultBaseFeeChangeDenominator),
					ElasticityMultiplier: new(big.Int).SetUint64(params.DefaultElasticityMultiplier), GasLimitBoundDivisor: new(big.Int).SetUint64(params.DefaultGasLimitBoundDivisor)},
			}
		}
		parent = h.Hash()
		headers = append(headers, h)
		rawdb.WriteHeader(db, h)
		rawdb.WriteCanonicalHash(db, h.Hash(), n)
		if h.Epoch != nil {
			rawdb.WriteEpochHeaderHash(db, h.Hash())
		}
	}
	last := headers[len(headers)-1]
	rawdb.WriteHeadHeaderHash(db, last.Hash())
	rawdb.WriteHeadBlockHash(db, last.Hash())
	return headers
}

// withTail is a database which says its chain freezer starts at a block.
type withTail struct {
	ethdb.Database
	tail uint64
}

func (w withTail) Tail() (uint64, error) { return w.tail, nil }

func TestCheckZBFTHistory(t *testing.T) {
	const blocks = 700
	cfg := historyConfig()
	damage := map[string]struct {
		do   func(db ethdb.Database, h []*types.Header)
		want string
	}{
		"nothing is missing": {func(db ethdb.Database, h []*types.Header) {}, ""},
		"a hole in the old non epoch headers (not looked for)": {func(db ethdb.Database, h []*types.Header) {
			rawdb.DeleteHeader(db, h[333].Hash(), 333)
			rawdb.DeleteCanonicalHash(db, 333)
		}, ""},
		"the newest header": {func(db ethdb.Database, h []*types.Header) {
			rawdb.DeleteHeader(db, h[blocks-3].Hash(), blocks-3)
			rawdb.DeleteCanonicalHash(db, blocks-3)
		}, "block 697 is missing"},
		"the oldest of the recent 256": {func(db ethdb.Database, h []*types.Header) {
			rawdb.DeleteHeader(db, h[blocks-256].Hash(), blocks-256)
		}, "block 444 is missing"},
		"an old epoch header": {func(db ethdb.Database, h []*types.Header) {
			rawdb.DeleteHeader(db, h[300].Hash(), 300)
			rawdb.DeleteCanonicalHash(db, 300)
		}, "block 300 is missing"},
		"the genesis": {func(db ethdb.Database, h []*types.Header) {
			rawdb.DeleteHeader(db, h[0].Hash(), 0)
			rawdb.DeleteCanonicalHash(db, 0)
		}, "block 0 is missing"},
		"the head epoch pointer without its header": {func(db ethdb.Database, h []*types.Header) {
			rawdb.WriteEpochHeaderHash(db, common.Hash{0xaa})
		}, "head epoch header"},
		"the head epoch pointer with a number and no header": {func(db ethdb.Database, h []*types.Header) {
			rawdb.WriteHeaderNumber(db, common.Hash{0xaa}, 300)
			rawdb.WriteEpochHeaderHash(db, common.Hash{0xaa})
		}, "head epoch header"},
		"a hole just below the recent window (not looked for)": {func(db ethdb.Database, h []*types.Header) {
			rawdb.DeleteHeader(db, h[blocks-257].Hash(), blocks-257)
			rawdb.DeleteCanonicalHash(db, blocks-257)
		}, ""},
		"the head header without a number": {func(db ethdb.Database, h []*types.Header) {
			rawdb.WriteHeadHeaderHash(db, common.Hash{0xbb})
		}, "has no block number"},
	}
	for name, tc := range damage {
		t.Run(name, func(t *testing.T) {
			db := rawdb.NewMemoryDatabase()
			headers := historyChain(t, db, blocks)
			tc.do(db, headers)
			err := checkZBFTHistory(db, cfg)
			if tc.want == "" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				require.Contains(t, err.Error(), tc.want)
			}
			// a chain which is not ZBFT is not checked
			require.NoError(t, checkZBFTHistory(db, &params.ChainConfig{ChainID: big.NewInt(61)}))
			require.NoError(t, checkZBFTHistory(db, nil))
		})
	}
}

func TestCheckZBFTHistoryFreezerTail(t *testing.T) {
	db := rawdb.NewMemoryDatabase()
	historyChain(t, db, 100)
	require.NoError(t, checkZBFTHistory(withTail{db, 0}, historyConfig()))
	err := checkZBFTHistory(withTail{db, 40}, historyConfig())
	require.Error(t, err)
	require.Contains(t, err.Error(), "starts at block 40")
	err = checkZBFTHistory(withTail{db, 1}, historyConfig())
	require.Error(t, err, "a chain which lost only the genesis is not whole")
	require.Contains(t, err.Error(), "starts at block 1")
	require.NoError(t, checkZBFTHistory(withTail{db, 40}, &params.ChainConfig{ChainID: big.NewInt(61)}), "another engine: not our rule")
}

func TestCheckZBFTHistoryNewChainAndShortChain(t *testing.T) {
	db := rawdb.NewMemoryDatabase()
	require.NoError(t, checkZBFTHistory(db, historyConfig()), "no head header: a new chain")
	db = rawdb.NewMemoryDatabase()
	historyChain(t, db, 5) // shorter than the recent window and than an epoch
	require.NoError(t, checkZBFTHistory(db, historyConfig()))
}

// The headers in a freezer on disk, after a restart: what a real node has.
func TestCheckZBFTHistoryOnAFreezerAfterARestart(t *testing.T) {
	dir := t.TempDir()
	open := func() ethdb.Database {
		db, err := rawdb.NewLevelDBDatabaseWithFreezer(dir+"/chaindata", 16, 16, dir+"/ancient", "", false)
		require.NoError(t, err)
		return db
	}
	scratch := rawdb.NewMemoryDatabase()
	headers := historyChain(t, scratch, 900)
	db := open()
	blocks := make([]*types.Block, len(headers))
	for i, h := range headers {
		blocks[i] = types.NewBlockWithHeader(h)
	}
	_, err := rawdb.WriteAncientBlocks(db, blocks[:800], make([]types.Receipts, 800), big.NewInt(1))
	require.NoError(t, err)
	for _, h := range headers { // the numbers and the newest 100 headers stay in the key-value store, as after the freezer moved the rest
		rawdb.WriteHeaderNumber(db, h.Hash(), h.Number.Uint64())
	}
	for _, h := range headers[800:] {
		rawdb.WriteHeader(db, h)
		rawdb.WriteCanonicalHash(db, h.Hash(), h.Number.Uint64())
	}
	rawdb.WriteCanonicalHash(db, headers[0].Hash(), 0)
	last := headers[len(headers)-1]
	rawdb.WriteHeadHeaderHash(db, last.Hash())
	rawdb.WriteHeadBlockHash(db, last.Hash())
	rawdb.WriteEpochHeaderHash(db, headers[900].Hash())
	require.NoError(t, db.Close())

	db = open()
	defer db.Close()
	tail, err := db.Tail()
	require.NoError(t, err)
	require.Zero(t, tail)
	require.NoError(t, checkZBFTHistory(db, historyConfig()))
}

// The head header which is not an epoch header and is in the recent window: the check of the newest headers must include the head itself.
func TestCheckZBFTHistoryHeadHeaderIsRequired(t *testing.T) {
	db := rawdb.NewMemoryDatabase()
	headers := historyChain(t, db, 705)
	require.NoError(t, checkZBFTHistory(db, historyConfig()))
	rawdb.DeleteHeader(db, headers[705].Hash(), 705)
	rawdb.WriteHeaderNumber(db, headers[705].Hash(), 705) // the number stays (it is a record of its own), the header is gone
	err := checkZBFTHistory(db, historyConfig())
	require.Error(t, err)
	require.Contains(t, err.Error(), "block 705 is missing")
}

// An epoch longer than the recent window: the last epoch header is older than the newest 256 headers, so only the epoch grid finds it.
func TestCheckZBFTHistoryLastEpochHeaderOlderThanTheRecentWindow(t *testing.T) {
	const period = 400
	cfg := &params.ChainConfig{ChainID: big.NewInt(61), ZBFT: &params.ZBFTConfig{EpochPeriod: period}}
	db := rawdb.NewMemoryDatabase()
	headers := historyChainPeriod(t, db, 1199, period) // head 1199: the last epoch header is 800, 399 blocks back
	require.NoError(t, checkZBFTHistory(db, cfg))
	rawdb.DeleteHeader(db, headers[800].Hash(), 800)
	err := checkZBFTHistory(db, cfg)
	require.Error(t, err)
	require.Contains(t, err.Error(), "block 800 is missing")
}

// A config with no epoch period means the default one: the epoch headers are at the multiples of core.DefaultZBFTEpochPeriod, and the
// other old headers are not looked for.
func TestCheckZBFTHistoryDefaultEpochPeriod(t *testing.T) {
	cfg := &params.ChainConfig{ChainID: big.NewInt(61), ZBFT: &params.ZBFTConfig{}}
	db := rawdb.NewMemoryDatabase()
	headers := historyChainPeriod(t, db, 2500, core.DefaultZBFTEpochPeriod)
	require.NoError(t, checkZBFTHistory(db, cfg))
	rawdb.DeleteHeader(db, headers[777].Hash(), 777) // an old header which is not an epoch header
	require.NoError(t, checkZBFTHistory(db, cfg))
	rawdb.DeleteHeader(db, headers[core.DefaultZBFTEpochPeriod].Hash(), core.DefaultZBFTEpochPeriod)
	err := checkZBFTHistory(db, cfg)
	require.Error(t, err)
	require.Contains(t, err.Error(), "block 1800 is missing")
}

// A real freezer whose tail was cut: what a database pruned by another program looks like.
func TestCheckZBFTHistoryRealFreezerAfterTruncateTail(t *testing.T) {
	dir := t.TempDir()
	db, err := rawdb.NewLevelDBDatabaseWithFreezer(dir+"/chaindata", 16, 16, dir+"/ancient", "", false)
	require.NoError(t, err)
	headers := historyChain(t, rawdb.NewMemoryDatabase(), 300)
	blocks := make([]*types.Block, len(headers))
	for i, h := range headers {
		blocks[i] = types.NewBlockWithHeader(h)
	}
	_, err = rawdb.WriteAncientBlocks(db, blocks[:200], make([]types.Receipts, 200), big.NewInt(1))
	require.NoError(t, err)
	for _, h := range headers {
		rawdb.WriteHeaderNumber(db, h.Hash(), h.Number.Uint64())
	}
	for _, h := range headers[200:] {
		rawdb.WriteHeader(db, h)
		rawdb.WriteCanonicalHash(db, h.Hash(), h.Number.Uint64())
	}
	rawdb.WriteCanonicalHash(db, headers[0].Hash(), 0)
	rawdb.WriteHeadHeaderHash(db, headers[300].Hash())
	rawdb.WriteHeadBlockHash(db, headers[300].Hash())
	rawdb.WriteEpochHeaderHash(db, headers[300].Hash())
	require.NoError(t, checkZBFTHistory(db, historyConfig()))
	if _, err := db.TruncateTail(50); err != nil {
		t.Skipf("this freezer does not truncate its tail: %v", err)
	}
	tail, err := db.Tail()
	require.NoError(t, err)
	require.EqualValues(t, 50, tail)
	err = checkZBFTHistory(db, historyConfig())
	require.Error(t, err)
	require.Contains(t, err.Error(), "starts at block 50")
	require.NoError(t, db.Close())
}
