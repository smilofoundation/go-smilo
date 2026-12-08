// Copyright 2020 The go-ethereum Authors
// This file is part of the go-ethereum library.
//
// The go-ethereum library is free software: you can redistribute it and/or modify
// it under the terms of the GNU Lesser General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// The go-ethereum library is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU Lesser General Public License for more details.
//
// You should have received a copy of the GNU Lesser General Public License
// along with the go-ethereum library. If not, see <http://www.gnu.org/licenses/>.

package gasprice

import (
	"context"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/event"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
)

const testHead = 32

type testBackend struct {
	chainHeadFeed event.Feed
	subs          []event.Subscription
	chain         *core.BlockChain
	pending       bool // pending block available
}

func (b *testBackend) HeaderByNumber(ctx context.Context, number rpc.BlockNumber) (*types.Header, error) {
	if number > testHead {
		return nil, nil
	}
	if number == rpc.EarliestBlockNumber {
		number = 0
	}
	if number == rpc.FinalizedBlockNumber {
		return b.chain.CurrentFinalBlock(), nil
	}
	if number == rpc.SafeBlockNumber {
		return b.chain.CurrentSafeBlock(), nil
	}
	if number == rpc.LatestBlockNumber {
		number = testHead
	}
	if number == rpc.PendingBlockNumber {
		if b.pending {
			number = testHead + 1
		} else {
			return nil, nil
		}
	}
	return b.chain.GetHeaderByNumber(uint64(number)), nil
}

func (b *testBackend) BlockByNumber(ctx context.Context, number rpc.BlockNumber) (*types.Block, error) {
	if number > testHead {
		return nil, nil
	}
	if number == rpc.EarliestBlockNumber {
		number = 0
	}
	if number == rpc.FinalizedBlockNumber {
		number = rpc.BlockNumber(b.chain.CurrentFinalBlock().Number.Uint64())
	}
	if number == rpc.SafeBlockNumber {
		number = rpc.BlockNumber(b.chain.CurrentSafeBlock().Number.Uint64())
	}
	if number == rpc.LatestBlockNumber {
		number = testHead
	}
	if number == rpc.PendingBlockNumber {
		if b.pending {
			number = testHead + 1
		} else {
			return nil, nil
		}
	}
	return b.chain.GetBlockByNumber(uint64(number)), nil
}

func (b *testBackend) GetReceipts(ctx context.Context, hash common.Hash) (types.Receipts, error) {
	return b.chain.GetReceiptsByHash(hash), nil
}

func (b *testBackend) PendingBlockAndReceipts() (*types.Block, types.Receipts) {
	if b.pending {
		block := b.chain.GetBlockByNumber(testHead + 1)
		return block, b.chain.GetReceiptsByHash(block.Hash())
	}
	return nil, nil
}

func (b *testBackend) ChainConfig() *params.ChainConfig {
	return b.chain.Config()
}

func (b *testBackend) SubscribeChainHeadEvent(ch chan<- core.ChainHeadEvent) event.Subscription {
	sub := b.chainHeadFeed.Subscribe(ch)
	b.subs = append(b.subs, sub)
	return sub
}

// closeSubscriptions ends the subscriptions to the chain head, as stopping the chain does.
func (b *testBackend) closeSubscriptions() {
	for _, sub := range b.subs {
		sub.Unsubscribe()
	}
}

func newTestBackend(t *testing.T, londonBlock *big.Int, pending bool) *testBackend {
	var (
		key, _ = crypto.HexToECDSA("b71c71a67e1177ad4e901695e1b4b9ee17ae16c6668d313eac2f96dbcda3f291")
		addr   = crypto.PubkeyToAddress(key.PublicKey)
		// a copy: the test sets the London fork on it, which must not reach the other tests
		config = *params.TestChainConfig
		gspec  = &core.Genesis{
			Config: &config,
			// Gas is paid with SmiloPay, which grows with the balance: a balance of
			// 1e6 coins earns what the 32 blocks of the test spend.
			Alloc: core.GenesisAlloc{addr: {Balance: new(big.Int).Mul(big.NewInt(1e6), big.NewInt(params.Ether))}},
		}
		signer = types.LatestSigner(gspec.Config)
	)
	if londonBlock != nil {
		// the fork order of the config: London needs Berlin, which no network of go-smilo has
		gspec.Config.BerlinBlock = big.NewInt(0)
		gspec.Config.LondonBlock = londonBlock
		signer = types.LatestSigner(gspec.Config)
	} else {
		gspec.Config.BerlinBlock = nil
		gspec.Config.LondonBlock = nil
	}
	engine := ethash.NewFaker()
	db := rawdb.NewMemoryDatabase()
	genesis, gerr := gspec.Commit(db)
	if gerr != nil {
		t.Fatalf("genesis: %v", gerr)
	}

	// Generate testing blocks
	blocks, _ := core.GenerateChain(gspec.Config, genesis, engine, db, testHead+1, func(i int, b *core.BlockGen) {
		b.SetCoinbase(common.Address{1})

		var txdata types.TxData
		if londonBlock != nil && b.Number().Cmp(londonBlock) >= 0 {
			txdata = &types.DynamicFeeTx{
				ChainID:   gspec.Config.ChainID,
				Nonce:     b.TxNonce(addr),
				To:        &common.Address{},
				Gas:       30000,
				GasFeeCap: big.NewInt(100 * params.GWei),
				GasTipCap: big.NewInt(int64(i+1) * params.GWei),
				Data:      []byte{},
			}
		} else {
			txdata = &types.LegacyTx{
				Nonce:    b.TxNonce(addr),
				To:       &common.Address{},
				Gas:      21000,
				GasPrice: big.NewInt(int64(i+1) * params.GWei),
				Value:    big.NewInt(100),
				Data:     []byte{},
			}
		}
		b.AddTx(types.MustSignNewTx(key, signer, txdata))
	})
	// Construct testing chain
	diskdb := rawdb.NewMemoryDatabase()
	gspec.Commit(diskdb)
	chain, err := core.NewBlockChain(diskdb, &core.CacheConfig{TrieCleanNoPrefetch: true}, gspec.Config, engine, vm.Config{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatalf("Failed to create local chain, %v", err)
	}
	chain.InsertChain(blocks)
	chain.SetFinalized(chain.GetBlockByNumber(25).Header())
	chain.SetSafe(chain.GetBlockByNumber(25).Header())
	return &testBackend{chain: chain, pending: pending}
}

func (b *testBackend) CurrentHeader() *types.Header {
	return b.chain.CurrentHeader()
}

func (b *testBackend) GetBlockByNumber(number uint64) *types.Block {
	return b.chain.GetBlockByNumber(number)
}

func TestSuggestTipCap(t *testing.T) {
	config := Config{
		Blocks:     3,
		Percentile: 60,
		Default:    big.NewInt(params.GWei),
	}
	var cases = []struct {
		fork   *big.Int // London fork number
		expect *big.Int // Expected gasprice suggestion
	}{
		// {nil, big.NewInt(params.GWei * int64(30))},
		{big.NewInt(0), big.NewInt(params.GWei * int64(30))},  // Fork point in genesis
		{big.NewInt(1), big.NewInt(params.GWei * int64(30))},  // Fork point in first block
		{big.NewInt(32), big.NewInt(params.GWei * int64(30))}, // Fork point in last block
		{big.NewInt(33), big.NewInt(params.GWei * int64(30))}, // Fork point in the future
	}
	for _, c := range cases {
		backend := newTestBackend(t, c.fork, false)
		oracle := NewOracle(backend, config)

		// The gas price sampled is: 32G, 31G, 30G, 29G, 28G, 27G
		got, err := oracle.SuggestTipCap(context.Background())
		if err != nil {
			t.Fatalf("Failed to retrieve recommended gas price: %v", err)
		}
		if got.Cmp(c.expect) != 0 {
			t.Fatalf("Gas price mismatch, want %d, got %d", c.expect, got)
		}
	}
}

// A config without an ignore price (the config files of the release before have no such key, and the
// defaults of go-smilo leave it out) gets the default one, and an invalid one is replaced by it.
func TestIgnorePriceDefault(t *testing.T) {
	backend := newTestBackend(t, nil, false)
	for name, price := range map[string]*big.Int{"unset": nil, "zero": big.NewInt(0), "negative": big.NewInt(-1)} {
		oracle := NewOracle(backend, Config{Blocks: 3, Percentile: 60, Default: big.NewInt(params.GWei), IgnorePrice: price})
		if oracle.ignorePrice.Cmp(DefaultIgnorePrice) != 0 {
			t.Errorf("%s: ignore price %v, want the default %v", name, oracle.ignorePrice, DefaultIgnorePrice)
		}
	}
	set := NewOracle(backend, Config{Blocks: 3, Percentile: 60, Default: big.NewInt(params.GWei), IgnorePrice: big.NewInt(7)})
	if set.ignorePrice.Cmp(big.NewInt(7)) != 0 {
		t.Errorf("a set ignore price is kept: have %v", set.ignorePrice)
	}
}

// go-ethereum 1.10.8 sanitizes a limit of 0 of the fee history to 1, so a node whose config sets
// none would answer eth_feeHistory with at most one block. go-smilo's config files have no such
// keys (the release before refuses a key it does not know), so an unset limit is the default.
func TestFeeHistoryLimitsDefault(t *testing.T) {
	backend := newTestBackend(t, nil, false)
	unset := NewOracle(backend, Config{Blocks: 3, Percentile: 60, Default: big.NewInt(params.GWei)})
	if unset.maxHeaderHistory != DefaultMaxHeaderHistory || unset.maxBlockHistory != DefaultMaxBlockHistory {
		t.Errorf("unset limits: header %d, block %d, want %d and %d", unset.maxHeaderHistory, unset.maxBlockHistory, DefaultMaxHeaderHistory, DefaultMaxBlockHistory)
	}
	set := NewOracle(backend, Config{Blocks: 3, Percentile: 60, Default: big.NewInt(params.GWei), MaxHeaderHistory: 300, MaxBlockHistory: 5})
	if set.maxHeaderHistory != 300 || set.maxBlockHistory != 5 {
		t.Errorf("set limits: header %d, block %d, want 300 and 5", set.maxHeaderHistory, set.maxBlockHistory)
	}
	negative := NewOracle(backend, Config{Blocks: 3, Percentile: 60, Default: big.NewInt(params.GWei), MaxHeaderHistory: -3, MaxBlockHistory: -3})
	if negative.maxHeaderHistory != 1 || negative.maxBlockHistory != 1 {
		t.Errorf("invalid limits: header %d, block %d, want 1 and 1", negative.maxHeaderHistory, negative.maxBlockHistory)
	}
}
