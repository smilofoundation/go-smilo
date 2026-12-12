package core

import (
	"encoding/binary"
	"testing"

	"go-smilo/src/blockchain/smilobft/core/forkid"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// The genesis blocks of Ethereum Classic and Mordor have the hashes of the real chains (the hashes of core-geth and of the nodes
// on the network, taken from the RPC of both on 2026-12-12), and their configs are valid.
func TestClassicGenesisHashes(t *testing.T) {
	for name, tt := range map[string]struct {
		genesis *Genesis
		want    string
	}{
		"classic": {DefaultClassicGenesisBlock(), params.ClassicGenesisHash.Hex()},
		"mordor":  {DefaultMordorGenesisBlock(), params.MordorGenesisHash.Hex()},
	} {
		block := tt.genesis.MustCommit(rawdb.NewMemoryDatabase(), triedb.NewDatabase(rawdb.NewMemoryDatabase(), nil))
		if got := block.Hash().Hex(); got != tt.want {
			t.Errorf("%s: genesis hash %s, the chain has %s", name, got, tt.want)
		}
		if err := tt.genesis.Config.CheckConfigForkOrder(); err != nil {
			t.Errorf("%s: fork order: %v", name, err)
		}
		if err := tt.genesis.Config.CheckPoW(); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		// committed to a database and read back by the hash, the node finds the config of the network
		db := rawdb.NewMemoryDatabase()
		if _, hash, err := SetupGenesisBlock(db, triedb.NewDatabase(db, nil), tt.genesis); err != nil || hash != block.Hash() {
			t.Errorf("%s: setup: %v %x", name, err, hash)
		}
	}
}

// The fork ids of Ethereum Classic and Mordor are the ones of core-geth (core/forkid/forkid_test.go of etclabscore/core-geth,
// saved in docs/local/research/etc): head, hash, next fork. A peer of the network refuses a node whose ids differ.
func TestClassicForkIDs(t *testing.T) {
	type row struct {
		head uint64
		hash uint32
		next uint64
	}
	for name, tt := range map[string]struct {
		genesis *Genesis
		rows    []row
	}{
		"classic": {DefaultClassicGenesisBlock(), []row{
			{0, 0xfc64ec04, 1150000},
			{1, 0xfc64ec04, 1150000},
			{2, 0xfc64ec04, 1150000},
			{3, 0xfc64ec04, 1150000},
			{9, 0xfc64ec04, 1150000},
			{10, 0xfc64ec04, 1150000},
			{1149999, 0xfc64ec04, 1150000},
			{1150000, 0x97c2c34c, 2500000},
			{1150001, 0x97c2c34c, 2500000},
			{2499999, 0x97c2c34c, 2500000},
			{2500000, 0xdb06803f, 3000000},
			{2500001, 0xdb06803f, 3000000},
			{2999999, 0xdb06803f, 3000000},
			{3000000, 0xaff4bed4, 5000000},
			{3000001, 0xaff4bed4, 5000000},
			{4999999, 0xaff4bed4, 5000000},
			{5000000, 0xf79a63c0, 5900000},
			{5000001, 0xf79a63c0, 5900000},
			{5899999, 0xf79a63c0, 5900000},
			{5900000, 0x744899d6, 8772000},
			{5900001, 0x744899d6, 8772000},
			{8771999, 0x744899d6, 8772000},
			{8772000, 0x518b59c6, 9573000},
			{8772001, 0x518b59c6, 9573000},
			{9572999, 0x518b59c6, 9573000},
			{9573000, 0x7ba22882, 10500839},
			{9573001, 0x7ba22882, 10500839},
			{10500838, 0x7ba22882, 10500839},
			{10500839, 0x9007bfcc, 11700000},
			{10500840, 0x9007bfcc, 11700000},
			{11699999, 0x9007bfcc, 11700000},
			{11700000, 0xdb63a1ca, 13189133},
			{11700001, 0xdb63a1ca, 13189133},
			{13189132, 0xdb63a1ca, 13189133},
			{13189133, 0x0f6bf187, 14525000},
			{13189134, 0x0f6bf187, 14525000},
			{14524999, 0x0f6bf187, 14525000},
			{14525000, 0x7fd1bb25, 19250000},
			{14525001, 0x7fd1bb25, 19250000},
			{19249999, 0x7fd1bb25, 19250000},
			{19250000, 0xbe46d57c, 0},
			{19250001, 0xbe46d57c, 0},
		}},
		"mordor": {DefaultMordorGenesisBlock(), []row{
			{0, 0x175782aa, 301243},
			{1, 0x175782aa, 301243},
			{2, 0x175782aa, 301243},
			{3, 0x175782aa, 301243},
			{9, 0x175782aa, 301243},
			{10, 0x175782aa, 301243},
			{301242, 0x175782aa, 301243},
			{301243, 0x604f6ee1, 999983},
			{301244, 0x604f6ee1, 999983},
			{999982, 0x604f6ee1, 999983},
			{999983, 0xf42f5539, 2520000},
			{999984, 0xf42f5539, 2520000},
			{2519999, 0xf42f5539, 2520000},
			{2520000, 0x66b5c286, 3985893},
			{3985892, 0x66b5c286, 3985893},
			{3985893, 0x92b323e0, 5520000},
			{3985894, 0x92b323e0, 5520000},
			{5519999, 0x92b323e0, 5520000},
			{5520000, 0x8c9b1797, 9957000},
			{5520001, 0x8c9b1797, 9957000},
			{9956999, 0x8c9b1797, 9957000},
			{9957000, 0x3a6b00d7, 0},
			{9957001, 0x3a6b00d7, 0},
		}},
	} {
		block := tt.genesis.MustCommit(rawdb.NewMemoryDatabase(), triedb.NewDatabase(rawdb.NewMemoryDatabase(), nil))
		for _, r := range tt.rows {
			id := forkid.NewID(tt.genesis.Config, block, r.head, 0)
			if got := binary.BigEndian.Uint32(id.Hash[:]); got != r.hash || id.Next != r.next {
				t.Errorf("%s head %d: id %08x next %d, core-geth has %08x next %d", name, r.head, got, id.Next, r.hash, r.next)
			}
		}
	}
}
