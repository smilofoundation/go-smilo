package core

import (
	"go-smilo/src/blockchain/smilobft/triedb"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/holiman/uint256"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb/pathdb"
)

// Tests that a chain inserts blocks, stops, and starts again with its state in both state schemes. The
// hash-based scheme is the one which go-smilo runs; the path-based scheme is in the tree (go-ethereum 1.13.0)
// but refused by the node (see ethconfig.CheckStateScheme), this test is what is known to work of it: the
// public state, without a private transaction.
func TestChainRestartInStateSchemes(t *testing.T) {
	for _, scheme := range []string{rawdb.HashScheme, rawdb.PathScheme} {
		scheme := scheme
		t.Run(scheme, func(t *testing.T) {
			var (
				key, _  = crypto.HexToECDSA("b71c71a67e1177ad4e901695e1b4b9ee17ae16c6668d313eac2f96dbcda3f291")
				address = crypto.PubkeyToAddress(key.PublicKey)
				to      = common.Address{0x42}
				funds   = big.NewInt(100000000000000000)
				gspec   = &Genesis{Config: params.TestChainConfig, Alloc: GenesisAlloc{address: {Balance: funds}}}
				signer  = types.LatestSigner(gspec.Config)
				engine  = ethash.NewFaker()
			)
			// The blocks are generated in a database of the hash-based scheme.
			gendb := rawdb.NewMemoryDatabase()
			genesis := gspec.MustCommit(gendb, triedb.NewDatabase(gendb, triedb.HashDefaults))
			blocks, _ := GenerateChain(gspec.Config, genesis, engine, gendb, 8, func(i int, block *BlockGen) {
				tx, err := types.SignTx(types.NewTransaction(block.TxNonce(address), to, big.NewInt(1000), params.TxGas, block.header.BaseFee, nil), signer, key)
				if err != nil {
					panic(err)
				}
				block.AddTx(tx)
			})

			// The chain is made in a database of the scheme under test.
			db := rawdb.NewMemoryDatabase()
			config := &triedb.Config{HashDB: nil}
			if scheme == rawdb.PathScheme {
				config = &triedb.Config{PathDB: pathdb.Defaults}
			}
			triedb := triedb.NewDatabase(db, config)
			if _, err := gspec.Commit(db, triedb); err != nil {
				t.Fatal(err)
			}
			triedb.Close()

			chain, err := NewBlockChain(db, DefaultCacheConfigWithScheme(scheme), gspec.Config, engine, vm.Config{}, nil, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			if have := chain.TrieDB().Scheme(); have != scheme {
				t.Fatalf("scheme mismatch: have %s, want %s", have, scheme)
			}
			if n, err := chain.InsertChain(blocks); err != nil {
				t.Fatalf("block %d: %v", n, err)
			}
			head := chain.CurrentBlock()
			if head.Number.Uint64() != 8 {
				t.Fatalf("head mismatch: %d", head.Number)
			}
			chain.Stop()

			// It starts again with the state of the head.
			chain, err = NewBlockChain(db, DefaultCacheConfigWithScheme(scheme), gspec.Config, engine, vm.Config{}, nil, nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer chain.Stop()
			if have := chain.CurrentBlock(); have.Hash() != head.Hash() {
				t.Fatalf("head after restart mismatch: have %d, want %d", have.Number, head.Number)
			}
			state, _, err := chain.State()
			if err != nil {
				t.Fatalf("the state of the head is missing: %v", err)
			}
			if have, want := state.GetBalance(to), big.NewInt(8000); have.Cmp(uint256.MustFromBig(want)) != 0 {
				t.Fatalf("balance mismatch: have %v, want %v", have, want)
			}
		})
	}
}
