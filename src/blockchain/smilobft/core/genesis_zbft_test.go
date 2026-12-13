package core

import (
	"fmt"
	"math/big"
	"net"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

func zbftTestConfig(t *testing.T, n int) *params.ZBFTConfig {
	cfg := &params.ZBFTConfig{BlockPeriod: 1, EpochPeriod: 50, SeatSize: big.NewInt(1000), UnbondingPeriod: 20}
	for i := 0; i < n; i++ {
		nk, err := crypto.GenerateKey()
		require.NoError(t, err)
		bk, err := blst.RandKey()
		require.NoError(t, err)
		addr := crypto.PubkeyToAddress(nk.PublicKey)
		key := bk.PublicKey().Marshal()
		url := enode.AppendConsensusEndpoint("127.0.0.1", fmt.Sprint(30000+i), enode.NewV4(&nk.PublicKey, net.ParseIP("127.0.0.1"), 31000+i, 31000+i).URLv4())
		cfg.Stakers = append(cfg.Stakers, params.ZBFTStaker{
			Address: addr, Seats: uint64(i + 1), ConsensusKey: key, Enode: url,
			POP: bk.POPProof(staking.POPMessage(big.NewInt(61), addr, key)).Marshal(),
		})
	}
	return cfg
}

func zbftTestChainConfig(cfg *params.ZBFTConfig) *params.ChainConfig {
	return &params.ChainConfig{ChainID: big.NewInt(61), ZBFT: cfg}
}

// The genesis of a ZBFT chain has the ZBFT digest, difficulty 1 and the committee of the stakers in its epoch (a vote for each
// seat, in the order of the staking), the stake in the state of the staking account, and no contract.
func TestZBFTGenesis(t *testing.T) {
	cfg := zbftTestConfig(t, 4) // seats 1, 2, 3, 4
	g := &Genesis{Config: zbftTestChainConfig(cfg), GasLimit: 30_000_000, Alloc: types.GenesisAlloc{common.HexToAddress("0x1"): {Balance: big.NewInt(7)}}}
	block := g.ToBlock(nil)
	h := block.Header()
	require.Equal(t, types.ZBFTDigest, h.MixDigest)
	require.Equal(t, int64(1), h.Difficulty.Int64())
	require.NotNil(t, h.Epoch)
	require.Equal(t, 4, h.Epoch.Committee.Len())
	require.Equal(t, uint64(0), h.Epoch.PreviousEpochBlock.Uint64())
	require.Equal(t, uint64(50), h.Epoch.NextEpochBlock.Uint64())
	require.Equal(t, int64(10), h.Epoch.Committee.TotalVotingPower().Int64(), "1+2+3+4 seats")
	// the order of the staking: most seats first
	for i, m := range h.Epoch.Committee.Members {
		require.Equal(t, uint64(i), m.Index)
		require.NotNil(t, m.ConsensusKey)
		require.Equal(t, int64(4-i), m.VotingPower.Int64())
		require.Equal(t, cfg.Stakers[3-i].Address, m.Address)
	}
	require.Equal(t, int64(7), h.Epoch.Committee.Quorum().Int64(), "ceil(2*10/3)")
	// the same config makes the same block, and the header survives RLP
	require.Equal(t, block.Hash(), g.ToBlock(nil).Hash())
	enc, err := rlp.EncodeToBytes(h)
	require.NoError(t, err)
	var dec types.Header
	require.NoError(t, rlp.DecodeBytes(enc, &dec))
	require.Equal(t, h.Hash(), dec.Hash())
	require.True(t, dec.Epoch.Equal(h.Epoch))
}

// The stake is in the state: the staking account has the coin of the seats of the stakers and a nonce.
func TestZBFTGenesisStakeIsInTheState(t *testing.T) {
	cfg := zbftTestConfig(t, 4)
	db := rawdb.NewMemoryDatabase()
	g := &Genesis{Config: zbftTestChainConfig(cfg), GasLimit: 30_000_000}
	tdb := triedb.NewDatabase(db, triedb.HashDefaults)
	block, err := g.Commit(db, tdb)
	require.NoError(t, err)
	st, err := state.New(block.Root(), state.NewDatabase(tdb, nil))
	require.NoError(t, err)
	require.Equal(t, int64(10*1000), st.GetBalance(staking.Address).ToBig().Int64(), "10 seats of 1000")
	require.Equal(t, uint64(1), st.GetNonce(staking.Address), "the account is not empty for the clearing of empty accounts")
	require.Equal(t, uint64(4), staking.Seats(st, cfg.Stakers[3].Address))
	require.Equal(t, int64(10*1000), staking.ReadTotals(st).Bonded.Int64())
	for _, s := range cfg.Stakers {
		require.Equal(t, []byte(s.ConsensusKey), staking.KeyOf(st, s.Address))
	}
}

// Commit writes the epoch header and the contracts config of the genesis for the node.
func TestZBFTGenesisCommit(t *testing.T) {
	cfg := zbftTestConfig(t, 4)
	db := rawdb.NewMemoryDatabase()
	g := &Genesis{Config: zbftTestChainConfig(cfg), GasLimit: 30_000_000}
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

// A genesis which is not valid is refused when the block is made.
func TestZBFTGenesisRefusals(t *testing.T) {
	good := zbftTestConfig(t, 4)
	clone := func() *params.ZBFTConfig {
		c := *good
		c.Stakers = append([]params.ZBFTStaker(nil), good.Stakers...)
		for i := range c.Stakers {
			c.Stakers[i].ConsensusKey = append([]byte(nil), good.Stakers[i].ConsensusKey...)
			c.Stakers[i].POP = append([]byte(nil), good.Stakers[i].POP...)
		}
		return &c
	}
	for name, mut := range map[string]func(*params.ZBFTConfig){
		"three stakers":    func(c *params.ZBFTConfig) { c.Stakers = c.Stakers[:3] },
		"no seat size":     func(c *params.ZBFTConfig) { c.SeatSize = nil },
		"zero address":     func(c *params.ZBFTConfig) { c.Stakers[1].Address = common.Address{} },
		"twice":            func(c *params.ZBFTConfig) { c.Stakers[1].Address = c.Stakers[0].Address },
		"no seats":         func(c *params.ZBFTConfig) { c.Stakers[1].Seats = 0 },
		"short key":        func(c *params.ZBFTConfig) { c.Stakers[1].ConsensusKey = c.Stakers[1].ConsensusKey[:40] },
		"same key":         func(c *params.ZBFTConfig) { c.Stakers[1].ConsensusKey = c.Stakers[0].ConsensusKey },
		"no enode":         func(c *params.ZBFTConfig) { c.Stakers[1].Enode = "" },
		"not a bls point":  func(c *params.ZBFTConfig) { c.Stakers[1].ConsensusKey = make([]byte, 48) },
		"proof of another": func(c *params.ZBFTConfig) { c.Stakers[1].POP = c.Stakers[0].POP },
		"no proof":         func(c *params.ZBFTConfig) { c.Stakers[1].POP = make([]byte, 96) },
	} {
		cfg := clone()
		mut(cfg)
		g := &Genesis{Config: zbftTestChainConfig(cfg), GasLimit: 30_000_000}
		_, err := g.toBlock(nil, nil)
		require.Error(t, err, name)
	}
	// the chain config: refunded gas leaves no tip to pay, and a Tendermint contract does not go with it
	for name, cc := range map[string]*params.ChainConfig{
		"refunded gas": {ChainID: big.NewInt(61), IsGasRefunded: true, ZBFT: good},
		"tendermint":   {ChainID: big.NewInt(61), Tendermint: &params.TendermintConfig{}, ZBFT: good},
	} {
		_, err := (&Genesis{Config: cc, GasLimit: 30_000_000}).toBlock(nil, nil)
		require.Error(t, err, name)
	}
	// the alloc must not give coin to the staking account
	g2 := &Genesis{Config: zbftTestChainConfig(good), GasLimit: 30_000_000, Alloc: types.GenesisAlloc{staking.Address: {Balance: big.NewInt(1)}}}
	_, err := g2.toBlock(nil, nil)
	require.Error(t, err)
}

// The transport of the consensus messages: "" and "acn" are the consensus network, "engine" the engine channel of the eth protocol; any
// other value is refused.
func TestZBFTTransport(t *testing.T) {
	cfg := zbftTestConfig(t, 4)
	for transport, want := range map[string]bool{"": false, "acn": false} {
		cfg.Transport = transport
		require.NoError(t, cfg.Check(), transport)
		require.Equal(t, want, cfg.EngineTransport(), transport)
	}
	// the engine transport keeps no enode: stakers with one are refused, without one are right
	cfg.Transport = "engine"
	require.Error(t, cfg.Check(), "an enode with the engine transport")
	for i := range cfg.Stakers {
		cfg.Stakers[i].Enode = ""
	}
	require.NoError(t, cfg.Check())
	require.True(t, cfg.EngineTransport())
	cfg.Stakers[0].Enode = "enode://x"
	require.Error(t, cfg.Check())
	cfg.Stakers[0].Enode = ""
	// and the staking of such a genesis keeps none
	g := &Genesis{Config: zbftTestChainConfig(cfg), GasLimit: 30_000_000}
	require.NotPanics(t, func() { g.ToBlock(nil) })
	cfg.Transport = ""
	require.Error(t, cfg.Check(), "the consensus network needs the enodes")
	cfg.Transport = "udp"
	require.Error(t, cfg.Check())
	var none *params.ZBFTConfig
	require.False(t, none.EngineTransport())
}
