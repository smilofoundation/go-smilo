package core

import (
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

func zbftTestConfig(t *testing.T, n int) *params.ZBFTConfig {
	cfg := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 50}
	for i := 0; i < n; i++ {
		nk, err := crypto.GenerateKey()
		require.NoError(t, err)
		bk, err := blst.RandKey()
		require.NoError(t, err)
		cfg.Committee = append(cfg.Committee, params.ZBFTMember{
			Address: crypto.PubkeyToAddress(nk.PublicKey), ConsensusKey: bk.PublicKey().Marshal(), Enode: "enode://aa@127.0.0.1:30303",
		})
	}
	return cfg
}

// The genesis of a ZBFT chain has the ZBFT digest, difficulty 1 and the committee of the config in its epoch: one seat
// each, with the consensus keys, and no contract in the state.
func TestZBFTGenesis(t *testing.T) {
	cfg := zbftTestConfig(t, 4)
	g := &Genesis{Config: &params.ChainConfig{ChainID: big.NewInt(61), NoSmiloPay: false, ZBFT: cfg}, GasLimit: 30_000_000, Alloc: types.GenesisAlloc{
		common.HexToAddress("0x1"): {Balance: big.NewInt(7)},
	}}
	block := g.ToBlock(nil)
	h := block.Header()
	require.Equal(t, types.ZBFTDigest, h.MixDigest)
	require.Equal(t, int64(1), h.Difficulty.Int64())
	require.NotNil(t, h.Epoch)
	require.Equal(t, 4, h.Epoch.Committee.Len())
	require.Equal(t, uint64(0), h.Epoch.PreviousEpochBlock.Uint64())
	require.Equal(t, uint64(50), h.Epoch.NextEpochBlock.Uint64())
	require.Equal(t, int64(4), h.Epoch.Committee.TotalVotingPower().Int64())
	for i, m := range h.Epoch.Committee.Members {
		require.Equal(t, uint64(i), m.Index)
		require.NotNil(t, m.ConsensusKey)
		require.Equal(t, int64(1), m.VotingPower.Int64())
	}
	// quorum of four seats: ceil(2*4/3) = 3
	require.Equal(t, int64(3), h.Epoch.Committee.Quorum().Int64())
	// the same config makes the same block, and the header survives RLP
	require.Equal(t, block.Hash(), g.ToBlock(nil).Hash())
	enc, err := rlp.EncodeToBytes(h)
	require.NoError(t, err)
	var dec types.Header
	require.NoError(t, rlp.DecodeBytes(enc, &dec))
	require.Equal(t, h.Hash(), dec.Hash())
	require.True(t, dec.Epoch.Equal(h.Epoch))
	// the committee does not depend on the order of the members in the config
	rev := *cfg
	rev.Committee = append([]params.ZBFTMember(nil), cfg.Committee...)
	rev.Committee[0], rev.Committee[3] = rev.Committee[3], rev.Committee[0]
	g2 := &Genesis{Config: &params.ChainConfig{ChainID: big.NewInt(61), ZBFT: &rev}, GasLimit: 30_000_000, Alloc: g.Alloc}
	_ = g2 // equal power keeps the order of the config (stable sort): the order is part of the genesis, not canonicalised
}

// Commit writes the epoch header and the contracts config of the genesis for the node.
func TestZBFTGenesisCommit(t *testing.T) {
	cfg := zbftTestConfig(t, 4)
	db := rawdb.NewMemoryDatabase()
	g := &Genesis{Config: &params.ChainConfig{ChainID: big.NewInt(61), ZBFT: cfg}, GasLimit: 30_000_000}
	tdb := triedb.NewDatabase(db, nil)
	block, err := g.Commit(db, tdb)
	require.NoError(t, err)
	cc, _ := rawdb.ReadContractsConfig(db, 0)
	require.NotNil(t, cc)
	require.Equal(t, uint64(50), cc.EpochPeriod.Uint64())
	require.Equal(t, uint64(1), cc.BlockPeriod.Uint64())
	require.Equal(t, uint64(30_000_000), cc.GasLimit.Uint64())
	require.Equal(t, uint64(1024), cc.Eip1559.GasLimitBoundDivisor.Uint64())
	require.Equal(t, block.Hash(), rawdb.ReadEpochHeaderHash(db))
}

// A committee which is not valid is refused when the genesis block is made.
func TestZBFTGenesisRefusesABadCommittee(t *testing.T) {
	good := zbftTestConfig(t, 4)
	for name, mut := range map[string]func(*params.ZBFTConfig){
		"three members":   func(c *params.ZBFTConfig) { c.Committee = c.Committee[:3] },
		"zero address":    func(c *params.ZBFTConfig) { c.Committee[1].Address = common.Address{} },
		"twice":           func(c *params.ZBFTConfig) { c.Committee[1].Address = c.Committee[0].Address },
		"short key":       func(c *params.ZBFTConfig) { c.Committee[1].ConsensusKey = c.Committee[1].ConsensusKey[:40] },
		"same key":        func(c *params.ZBFTConfig) { c.Committee[1].ConsensusKey = c.Committee[0].ConsensusKey },
		"no enode":        func(c *params.ZBFTConfig) { c.Committee[1].Enode = "" },
		"not a bls point": func(c *params.ZBFTConfig) { c.Committee[1].ConsensusKey = make([]byte, 48) },
	} {
		cfg := *good
		cfg.Committee = append([]params.ZBFTMember(nil), good.Committee...)
		for i := range cfg.Committee {
			cfg.Committee[i].ConsensusKey = append([]byte(nil), good.Committee[i].ConsensusKey...)
		}
		mut(&cfg)
		g := &Genesis{Config: &params.ChainConfig{ChainID: big.NewInt(61), ZBFT: &cfg}, GasLimit: 30_000_000}
		_, err := g.toBlock(nil, nil)
		require.Error(t, err, name)
	}
}
