package eth

import (
	"math"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/consensus/reproposal/reproposaltest"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// A reply stops at its target of 2 MiB only after the item which passes it, so a large block behind small ones made a
// message above the limit, and the peer which asked dropped the connection. A reply which has items does not take one
// which would make it too long, and a large one is served alone.
func TestReplyFitsAMessage(t *testing.T) {
	db := rawdb.NewMemoryDatabase()
	(&core.Genesis{
		Config:   params.TestChainConfig,
		Alloc:    core.GenesisAlloc{testAddr: {Balance: new(big.Int).Lsh(common.Big1, 100)}},
		GasLimit: 1_000_000_000,
	}).MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	chain, err := core.NewBlockChain(db, nil, params.TestChainConfig, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer chain.Stop()

	// five blocks with about 400 KiB of call data and of logs each, then one with about 9 MiB of both
	signer := types.LatestSigner(params.TestChainConfig)
	blocks, _ := core.GenerateChain(params.TestChainConfig, chain.Genesis(), ethash.NewFaker(), db, 6, func(i int, gen *core.BlockGen) {
		data, times := 400<<10, byte(3)
		if i == 5 {
			data, times = 9<<20, 72
		}
		for _, tx := range []*types.Transaction{
			types.NewTransaction(gen.TxNonce(testAddr), common.Address{1}, new(big.Int), 100_000_000, gen.BaseFee(), make([]byte, data)),
			reproposaltest.LogTx(gen.TxNonce(testAddr)+1, times, gen.BaseFee()),
		} {
			signed, err := types.SignTx(tx, signer, testKey)
			if err != nil {
				t.Fatal(err)
			}
			gen.AddTx(signed)
		}
	})
	if _, err := chain.InsertChain(blocks); err != nil {
		t.Fatal(err)
	}
	var hashes []common.Hash
	for _, b := range blocks {
		hashes = append(hashes, b.Hash())
	}

	for name, serve := range map[string]func([]common.Hash) []rlp.RawValue{
		"bodies":          func(q []common.Hash) []rlp.RawValue { return ServiceGetBlockBodiesQuery(chain, q) },
		"receipts eth/68": func(q []common.Hash) []rlp.RawValue { return ServiceGetReceiptsQuery(chain, q) },
		"receipts eth/69": func(q []common.Hash) []rlp.RawValue { return serviceGetReceiptsQuery69(chain, q) },
	} {
		message := func(items []rlp.RawValue) int {
			data, err := rlp.EncodeToBytes([]interface{}{uint64(math.MaxUint64), items})
			if err != nil {
				t.Fatal(err)
			}
			return len(data)
		}
		var all []rlp.RawValue
		for _, h := range hashes {
			one := serve([]common.Hash{h})
			if len(one) != 1 {
				t.Fatalf("%s: a block alone: %d items", name, len(one))
			}
			all = append(all, one[0])
		}
		if message(all) <= MaxMessageSize {
			t.Fatalf("%s: the six together take %d bytes, the test needs more than a message", name, message(all))
		}
		reply := serve(hashes)
		if len(reply) != 5 || message(reply) > MaxMessageSize {
			t.Errorf("%s: the reply to all six has %d items and %d bytes", name, len(reply), message(reply))
		}
		if last := serve(hashes[5:]); message(last) > MaxMessageSize {
			t.Errorf("%s: the large block alone takes %d bytes", name, message(last))
		}
	}
}
