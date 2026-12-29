package eth

import (
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/eth/downloader"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// The handler of a stage B chain gives its fetcher the rate: a peer which sends more anonymous operations than its bucket holds has the
// rest left out of the pool; a chain without stage B has no limit at all.
func TestHandlerLimitsAnonymousOperationsOfAStageBChain(t *testing.T) {
	for name, stageB := range map[string]bool{"stage B": true, "stage A": false} {
		t.Run(name, func(t *testing.T) {
			cfg := *params.TestChainConfig
			cfg.ZBFT = &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 30, TermLength: 240, TermFreeze: 60, UnbondingPeriod: 10, SeatSize: big.NewInt(1000), RewardShareBps: 10000, MinSample: 8}
			if stageB {
				cfg.ZBFT.StageB = &params.ZBFTStageB{RelayFee: big.NewInt(10), SeatFloorBps: 8000, RegMargin: 10, SettleBlocks: 20}
				for i := 0; i < 7; i++ {
					cfg.ZBFT.StageB.Notes = append(cfg.ZBFT.StageB.Notes, params.ZBFTStageBNote{Commit: common.BigToHash(big.NewInt(int64(100 + i))).Bytes()})
				}
			}
			db := rawdb.NewMemoryDatabase()
			(&core.Genesis{Config: params.TestChainConfig, Alloc: core.GenesisAlloc{testAddr: {Balance: big.NewInt(1000000)}}}).MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
			chain, err := core.NewBlockChain(db, nil, &cfg, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
			require.NoError(t, err)
			defer chain.Stop()
			pool := newTestTxPool()
			h, err := newHandler(&handlerConfig{Database: db, Chain: chain, TxPool: pool, Network: 1, Sync: downloader.SnapSync, BloomCache: 1})
			require.NoError(t, err)
			if stageB {
				// the bucket refills with time (twice a block of both lanes each second): on a loaded machine the 400 operations take long enough
				// to get a token back and the pool holds 257 (found by the local gate). The test keeps the clock still.
				b := cfg.ZBFT.StageB
				frozen := time.Now()
				h.anonLimit = txpool.NewAnonLimiter(txpool.AnonPolicyOf(b.AnonRegistersOrDefault(), b.AnonOtherOrDefault()), func() time.Time { return frozen })
				h.txFetcher.SetAnonLimit(func(tx *types.Transaction) bool { return vm.IsAnonymousTx(h.chain.Config(), tx) }, h.anonLimit, nil)
			}
			h.Start(1000)
			defer h.Stop()

			// 400 register operations: a bucket holds 256 with the lanes by default
			txs := make([]*types.Transaction, 400)
			for i := range txs {
				txs[i] = types.NewTx(&types.LegacyTx{Nonce: uint64(i), Gas: 3_000_000, GasPrice: big.NewInt(1), To: &params.ZBFTStakingAddress, Data: []byte{0x11, 1}})
			}
			require.NoError(t, h.txFetcher.Enqueue("peer", txs, false))
			pool.lock.Lock()
			got := len(pool.pool)
			pool.lock.Unlock()
			if stageB {
				require.Equal(t, 256, got, "the bucket of a peer holds 256 anonymous operations, the rest was left out")
			} else {
				require.Equal(t, 400, got, "a chain without stage B has no limit")
			}
		})
	}
}
