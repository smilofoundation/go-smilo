// Copyright 2017 The go-ethereum Authors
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

package core

import (
	"errors"
	"go-smilo/src/blockchain/smilobft/triedb"
	"math/big"
	"reflect"
	"testing"

	"github.com/davecgh/go-spew/spew"
	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/params"
)

func TestDefaultGenesisBlock(t *testing.T) {
	block := DefaultGenesisBlock().ToBlock(nil)
	if block.Hash() != params.MainnetGenesisHash {
		t.Errorf("wrong mainnet genesis hash, got %v, want %v", block.Hash().Hex(), params.MainnetGenesisHash.Hex())
	}
	block = DefaultTestnetGenesisBlock().ToBlock(nil)
	if block.Hash() != params.TestnetGenesisHash {
		t.Errorf("wrong testnet genesis hash, got %v, want %v", block.Hash().Hex(), params.TestnetGenesisHash.Hex())
	}
	// go-ethereum also checks the genesis blocks of Rinkeby and Goerli here. An account of go-smilo
	// has two more fields (SmiloPay and a block number), so the state root of their allocations is
	// another one: go-smilo does not join these networks (see the notes of the releases).
}

func TestInvalidCliqueConfig(t *testing.T) {
	block := DefaultGoerliGenesisBlock()
	block.ExtraData = []byte{}
	if _, err := block.Commit(nil, nil); err == nil {
		t.Fatal("Expected error on invalid clique config")
	}
}

func TestSetupGenesis(t *testing.T) {
	// Quorum: customized test cases for quorum
	var (
		customghash = common.HexToHash("0x908ba6a9d2fd4a243e12747bfcf3f5a28aaa51a792561b66ba5642e3ae246bdc")
		customg     = Genesis{
			Config: &params.ChainConfig{HomesteadBlock: big.NewInt(3)},
			Alloc: types.GenesisAlloc{
				{1}: {Balance: big.NewInt(1), Storage: map[common.Hash]common.Hash{{1}: {1}}},
			},
		}
		oldcustomg = customg
	)
	oldcustomg.Config = &params.ChainConfig{HomesteadBlock: big.NewInt(2)}
	tests := []struct {
		name       string
		fn         func(ethdb.Database) (*params.ChainConfig, common.Hash, error)
		wantConfig *params.ChainConfig
		wantHash   common.Hash
		wantErr    error
	}{
		{
			name: "genesis without ChainConfig",
			fn: func(db ethdb.Database) (*params.ChainConfig, common.Hash, error) {
				return SetupGenesisBlock(db, triedb.NewDatabase(db, nil), new(Genesis))
			},
			wantErr:    errGenesisNoConfig,
			wantConfig: params.AllEthashProtocolChanges,
		},
		{
			name: "no block in DB, genesis == nil",
			fn: func(db ethdb.Database) (*params.ChainConfig, common.Hash, error) {
				return SetupGenesisBlock(db, triedb.NewDatabase(db, nil), nil)
			},
			wantHash:   params.MainnetGenesisHash,
			wantConfig: params.MainnetChainConfig,
		},
		{
			name: "mainnet block in DB, genesis == nil",
			fn: func(db ethdb.Database) (*params.ChainConfig, common.Hash, error) {
				DefaultGenesisBlock().MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
				return SetupGenesisBlock(db, triedb.NewDatabase(db, nil), nil)
			},
			wantHash:   params.MainnetGenesisHash,
			wantConfig: params.MainnetChainConfig,
		},
		{
			name: "custom block in DB, genesis == nil",
			fn: func(db ethdb.Database) (*params.ChainConfig, common.Hash, error) {
				customg.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
				return SetupGenesisBlock(db, triedb.NewDatabase(db, nil), nil)
			},
			wantHash:   customghash,
			wantConfig: customg.Config,
		},
		{
			name: "custom block in DB, genesis == testnet",
			fn: func(db ethdb.Database) (*params.ChainConfig, common.Hash, error) {
				customg.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
				return SetupGenesisBlock(db, triedb.NewDatabase(db, nil), DefaultTestnetGenesisBlock())
			},
			wantErr:    &GenesisMismatchError{Stored: customghash, New: params.TestnetGenesisHash},
			wantHash:   params.TestnetGenesisHash,
			wantConfig: params.TestnetChainConfig,
		},
		{
			name: "compatible config in DB",
			fn: func(db ethdb.Database) (*params.ChainConfig, common.Hash, error) {
				oldcustomg.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
				return SetupGenesisBlock(db, triedb.NewDatabase(db, nil), &customg)
			},
			wantHash:   customghash,
			wantConfig: customg.Config,
		},
		{
			name: "incompatible config in DB",
			fn: func(db ethdb.Database) (*params.ChainConfig, common.Hash, error) {
				// Commit the 'old' genesis block with Homestead transition at #2.
				// Advance to block #4, past the homestead transition block of customg.
				genesis := oldcustomg.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))

				bc, _ := NewBlockChain(db, nil, oldcustomg.Config, ethash.NewFullFaker(), vm.Config{}, nil, nil, nil, nil)
				defer bc.Stop()

				blocks, _ := GenerateChain(oldcustomg.Config, genesis, ethash.NewFaker(), db, 4, nil)
				bc.InsertChain(blocks)
				bc.CurrentBlock()
				// This should return a compatibility error.
				return SetupGenesisBlock(db, triedb.NewDatabase(db, nil), &customg)
			},
			wantHash:   customghash,
			wantConfig: customg.Config,
			wantErr: &params.ConfigCompatError{
				What:          "Homestead fork block",
				StoredBlock:   big.NewInt(2),
				NewBlock:      big.NewInt(3),
				RewindToBlock: 1,
			},
		},
		{
			name: "genesis with incorrect CustomTransactionSizeLimit",
			fn: func(db ethdb.Database) (*params.ChainConfig, common.Hash, error) {
				customg.Config.CustomTransactionSizeLimit = 100000
				return SetupGenesisBlock(db, triedb.NewDatabase(db, nil), &customg)
			},
			wantErr:    errors.New("Genesis transaction size limit must be between 32 and 128"),
			wantConfig: customg.Config,
		},
	}

	for i, test := range tests {
		db := rawdb.NewMemoryDatabase()
		config, hash, err := test.fn(db)
		// Check the return values.
		if !reflect.DeepEqual(err, test.wantErr) {
			spew := spew.ConfigState{DisablePointerAddresses: true, DisableCapacities: true}
			t.Errorf("%s: returned error %#v, want %#v", test.name, spew.NewFormatter(err), spew.NewFormatter(test.wantErr))
		}
		if !reflect.DeepEqual(config, test.wantConfig) {
			t.Errorf("%s:\nreturned %v\nwant     %v", test.name, config, test.wantConfig)
		}
		if hash != test.wantHash {
			t.Errorf("%s: returned hash %s, want %s", test.name, hash.Hex(), test.wantHash.Hex())
		} else if err == nil {
			// Check database content.
			stored := rawdb.ReadBlock(db, test.wantHash, 0)
			if stored == nil {
				t.Fatalf("Test #%d %s: DB has nil block, want %s", i, test.name, test.wantHash.String())
			}
			if stored.Hash() != test.wantHash {
				t.Errorf("Test #%d %s: block in DB has hash %s, want %s", i, test.name, stored.Hash().String(), test.wantHash.String())
			}
		}
		db.Close()
	}
}

// TestGenesisHashes checks the congruity of default genesis data to
// corresponding hardcoded genesis hash values.
func TestGenesisHashes(t *testing.T) {
	cases := []struct {
		genesis *Genesis
		hash    common.Hash
	}{
		{
			genesis: DefaultGenesisBlock(),
			hash:    params.MainnetGenesisHash,
		},
		// go-ethereum has the Goerli and the Rinkeby genesis blocks here, with the hashes of
		// Ethereum's networks. An account of go-smilo has two more fields (SmiloPay and a block
		// number), so the state root of their allocations, and with it the hash, is another one:
		// these networks are not joined by go-smilo (`--goerli` and `--rinkeby` are known not to).
	}
	for i, c := range cases {
		db := rawdb.NewMemoryDatabase()
		b := c.genesis.MustCommit(db, triedb.NewDatabase(db, nil))
		if got := b.Hash(); got != c.hash {
			t.Errorf("case: %d, want: %s, got: %s", i, c.hash.Hex(), got.Hex())
		}
	}
}

func TestGenesis_Commit(t *testing.T) {
	genesis := &Genesis{
		BaseFee: big.NewInt(params.InitialBaseFee),
		Config:  params.TestChainConfig,
		// difficulty is nil
	}

	db := rawdb.NewMemoryDatabase()
	genesisBlock := genesis.MustCommit(db, triedb.NewDatabase(db, triedb.HashDefaults))
	if genesis.Difficulty != nil {
		t.Fatalf("assumption wrong")
	}

	// This value should have been set as default in the ToBlock method.
	if genesisBlock.Difficulty().Cmp(params.GenesisDifficulty) != 0 {
		t.Errorf("assumption wrong: want: %d, got: %v", params.GenesisDifficulty, genesisBlock.Difficulty())
	}

	// Expect the stored total difficulty to be the difficulty of the genesis block.
	stored := rawdb.ReadTd(db, genesisBlock.Hash(), genesisBlock.NumberU64())

	if stored.Cmp(genesisBlock.Difficulty()) != 0 {
		t.Errorf("inequal difficulty; stored: %v, genesisBlock: %v", stored, genesisBlock.Difficulty())
	}
}

func TestGenesis_InitialNewton_Bindings(t *testing.T) {

	key, _ := crypto.GenerateKey()

	address := crypto.PubkeyToAddress(key.PublicKey)

	config := params.TestChainConfig
	//config.AutonityContractConfig.Operator = params.DeployerAddress

	genesis := &Genesis{
		BaseFee: big.NewInt(params.InitialBaseFee),
		Config:  config,
		Alloc: GenesisAlloc{
			address: GenesisAccount{
				NewtonBalance: big.NewInt(1_000),
				Balance:       big.NewInt(1_000),
			},
		},
	}

	db := rawdb.NewMemoryDatabase()
	_, err := genesis.Commit(db, triedb.NewDatabase(db, nil))
	if err != nil {
		t.Fatal(err)
	}

}

func TestReadWriteGenesisAlloc(t *testing.T) {
	var (
		db    = rawdb.NewMemoryDatabase()
		alloc = &types.GenesisAlloc{
			{1}: {Balance: big.NewInt(1), Storage: map[common.Hash]common.Hash{{1}: {1}}},
			{2}: {Balance: big.NewInt(2), Storage: map[common.Hash]common.Hash{{2}: {2}}},
		}
		hash = common.Hash{0x42}
	)
	if err := writeAlloc(alloc, db, hash); err != nil {
		t.Fatalf("Failed to write genesis state %v", err)
	}

	var reload types.GenesisAlloc
	err := reload.UnmarshalJSON(rawdb.ReadGenesisStateSpec(db, hash))
	if err != nil {
		t.Fatalf("Failed to load genesis state %v", err)
	}
	if len(reload) != len(*alloc) {
		t.Fatal("Unexpected genesis allocation")
	}
	for addr, account := range reload {
		want, ok := (*alloc)[addr]
		if !ok {
			t.Fatal("Account is not found")
		}
		if !reflect.DeepEqual(want, account) {
			t.Fatal("Unexpected account")
		}
	}
}

// With no SmiloPay (params.ChainConfig.NoSmiloPay) the state of a chain is Ethereum's, so a genesis block of an
// Ethereum network has the hash of that network: the mainnet one (8893 accounts) and the Rinkeby one are the proof
// that the state roots are go-ethereum's. (params.MainnetGenesisHash is not Ethereum's: the genesis of go-smilo has
// the SmiloPay accounts. The Goerli genesis of this tree has the allocation of Rinkeby, so it is not checked.)
// Not parallel: the encoding of the accounts is a setting of the process.
func TestGenesisHashesWithoutSmiloPay(t *testing.T) {
	defer types.SetPlainAccounts(types.SetPlainAccounts(false))

	for _, c := range []struct {
		name    string
		genesis *Genesis
		hash    common.Hash
	}{
		{"mainnet", DefaultGenesisBlock(), common.HexToHash("0xd4e56740f876aef8c010b86a40d5f56745a118d0906a34e69aec8c0db1cb8fa3")},
		{"rinkeby", DefaultRinkebyGenesisBlock(), params.RinkebyGenesisHash},
	} {
		config := *c.genesis.Config
		config.NoSmiloPay = true
		c.genesis.Config = &config

		db := rawdb.NewMemoryDatabase()
		block := c.genesis.MustCommit(db, triedb.NewDatabase(db, nil))
		if block.Hash() != c.hash {
			t.Errorf("%s: want %s, got %s", c.name, c.hash.Hex(), block.Hash().Hex())
		}
		// and the chain has the same hash: the setting is that of its genesis
		chain, err := NewBlockChain(db, nil, &config, ethash.NewFaker(), vm.Config{}, nil, nil, nil, nil)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if chain.Genesis().Hash() != c.hash {
			t.Errorf("%s: the chain has genesis %s", c.name, chain.Genesis().Hash().Hex())
		}
		chain.Stop()
	}
}

// The encoding of the accounts follows the genesis block and the chain, and a chain of go-smilo is the default.
func TestGenesisSetsTheAccountEncoding(t *testing.T) {
	defer types.SetPlainAccounts(types.SetPlainAccounts(false))

	plain := *params.TestChainConfig
	plain.NoSmiloPay = true
	(&Genesis{Config: &plain}).ToBlock(nil)
	if !types.PlainAccounts() {
		t.Error("a genesis with noSmiloPay does not set the Ethereum accounts")
	}
	(&Genesis{Config: params.TestChainConfig}).ToBlock(nil)
	if types.PlainAccounts() {
		t.Error("a genesis without noSmiloPay does not set the accounts of go-smilo")
	}
}

// The setting of a chain which has blocks does not change: the state roots would not match.
func TestNoSmiloPayCannotChangeWithBlocks(t *testing.T) {
	stored := *params.TestChainConfig
	changed := stored
	changed.NoSmiloPay = true
	if err := stored.CheckCompatible(&changed, 0, 0, false); err != nil {
		t.Errorf("at genesis the setting may change: %v", err)
	}
	if err := stored.CheckCompatible(&changed, 5, 0, false); err == nil {
		t.Error("with blocks the setting may not change")
	}
}
