// Copyright 2019 The go-smilo Authors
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

package backend

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"go-smilo/src/blockchain/smilobft/consensus/reproposal/reproposaltest"
	"go-smilo/src/blockchain/smilobft/triedb"
	"math/big"

	"go-smilo/src/blockchain/smilobft/core/rawdb"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/consensus/sport"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/params"
)

// in this test, we can set n to 1, and it means we can process Sport and commit a
// block by one node. Otherwise, if n is larger than 1, we have to generate
// other fake events to process Sport.
func newBlockChain(n int) (*core.BlockChain, *backend) {
	return newBlockChainOf(n, func(*core.Genesis) {})
}

// newBlockChainOf is newBlockChain with a change of the genesis.
func newBlockChainOf(n int, setup func(*core.Genesis)) (*core.BlockChain, *backend) {
	genesis, nodeKeys := getGenesisAndKeys(n)
	setup(genesis)
	memDB := rawdb.NewMemoryDatabase()
	config := sport.DefaultConfig
	// Use the first key as private key
	b, _ := New(config, nodeKeys[0], memDB).(*backend)
	genesis.MustCommit(memDB, triedb.NewDatabase(memDB, triedb.HashDefaults))
	blockchain, err := core.NewBlockChain(memDB, nil, genesis.Config, b, vm.Config{}, nil, nil, nil, nil)
	if err != nil {
		panic(err)
	}
	b.Start(context.Background(), blockchain, blockchain.CurrentFullBlock, blockchain.HasBadBlock)
	snap, err := b.snapshot(blockchain, 0, common.Hash{}, nil)
	if err != nil {
		panic(err)
	}
	if snap == nil {
		panic("failed to get snapshot")
	}
	speakerAddr := snap.FullnodeSet.GetSpeaker().Address()

	// find speaker key
	for _, key := range nodeKeys {
		addr := crypto.PubkeyToAddress(key.PublicKey)
		if addr.String() == speakerAddr.String() {
			b.privateKey = key
			b.address = addr
		}
	}

	return blockchain, b
}

func getGenesisAndKeys(n int) (*core.Genesis, []*ecdsa.PrivateKey) {
	// Setup fullnodes
	var nodeKeys = make([]*ecdsa.PrivateKey, n)
	var addrs = make([]common.Address, n)
	for i := 0; i < n; i++ {
		nodeKeys[i], _ = crypto.GenerateKey()
		addrs[i] = crypto.PubkeyToAddress(nodeKeys[i].PublicKey)
	}

	// generate genesis block
	genesis := core.DefaultGenesisBlock()
	// These tests need the validators, not the thousands of accounts of the default genesis. The snapshot
	// generator of go-ethereum 1.10.3 clears the old storage of every account, and the iterator of the
	// memory database walks the whole database for each: 4 seconds for each chain the tests create.
	genesis.Alloc = core.GenesisAlloc{}
	genesis.Config = params.TestChainConfig
	// force enable Sport engine
	genesis.Config.Sport = &params.SportConfig{}
	genesis.Config.Ethash = nil
	genesis.Difficulty = defaultDifficulty
	genesis.Nonce = emptyNonce.Uint64()
	genesis.Mixhash = types.SportDigest
	genesis.GasLimit = 2 * reproposaltest.LogGas // enough for the transactions of the tests: a block can not jump there

	appendFullnodes(genesis, addrs)
	return genesis, nodeKeys
}

func appendFullnodes(genesis *core.Genesis, addrs []common.Address) {

	if len(genesis.ExtraData) < types.SportExtraVanity {
		genesis.ExtraData = append(genesis.ExtraData, bytes.Repeat([]byte{0x00}, types.SportExtraVanity)...)
	}
	genesis.ExtraData = genesis.ExtraData[:types.SportExtraVanity]

	ist := &types.SportExtra{
		Fullnodes:     addrs,
		Seal:          []byte{},
		CommittedSeal: [][]byte{},
	}

	istPayload, err := rlp.EncodeToBytes(&ist)
	if err != nil {
		panic("failed to encode sport extra")
	}
	genesis.ExtraData = append(genesis.ExtraData, istPayload...)
}

func makeHeader(parent *types.Block, config *sport.Config) *types.Header {
	header := &types.Header{
		ParentHash: parent.Hash(),
		Number:     parent.Number().Add(parent.Number(), common.Big1),
		GasLimit:   core.CalcGasLimit(parent.GasUsed(), parent.GasLimit(), 9223372036854775807, 9223372036854775807),
		GasUsed:    0,
		Extra:      parent.Extra(),
		Time:       new(big.Int).Add(new(big.Int).SetUint64(parent.Time()), new(big.Int).SetUint64(config.BlockPeriod)).Uint64(),
		Difficulty: defaultDifficulty,
	}
	return header
}

// rewardAddress is the coinbase of the blocks of the tests: any but the zero address, and no fullnode. A node has
// its own address there, which with the zero nonce of a block without a vote counted as a vote to drop itself before
// #300: the only fullnode of these chains removed itself with its first block. The tests of the votes use the own address.
var rewardAddress = common.Address{0x5e}

func makeBlock(chain *core.BlockChain, engine *backend, parent *types.Block) *types.Block {
	block := makeBlockWithoutSeal(chain, engine, parent)
	block, _ = engine.Seal(chain, block, nil)
	return block
}

func makeBlockWithoutSeal(chain *core.BlockChain, engine *backend, parent *types.Block) *types.Block {
	header := makeHeader(parent, engine.config)
	header.Coinbase = rewardAddress
	engine.Prepare(chain, header)
	state, _, _ := chain.StateAt(parent.Root())
	block, _ := engine.Finalize(chain, header, state, nil, nil, nil, nil)
	// the state of the block, for a block built on it: its reward changes it
	root, err := state.Commit(header.Number.Uint64(), chain.Config().IsEIP158(header.Number))
	if err != nil {
		panic(err)
	}
	if err := state.Database().TrieDB().Commit(root, false); err != nil {
		panic(err)
	}
	return block
}
