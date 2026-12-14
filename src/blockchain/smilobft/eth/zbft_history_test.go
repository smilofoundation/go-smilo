package eth

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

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
	var (
		headers []*types.Header
		parent  common.Hash
	)
	for n := uint64(0); n <= blocks; n++ {
		h := &types.Header{ParentHash: parent, Number: new(big.Int).SetUint64(n), Difficulty: big.NewInt(1), Time: n, Extra: []byte{}, MixDigest: types.ZBFTDigest}
		if n > 0 {
			h.ProposerSeal = make([]byte, 65)
		}
		if n%historyPeriod == 0 {
			prev := uint64(0)
			if n > 0 {
				prev = n - historyPeriod
			}
			h.Epoch = &types.Epoch{
				PreviousEpochBlock: new(big.Int).SetUint64(prev), NextEpochBlock: new(big.Int).SetUint64(n + historyPeriod),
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
