package core

import (
	"go-smilo/src/blockchain/smilobft/triedb"
	"math/big"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/params"
)

// Every network preset has to start a node. --sport and --testnet did not, in
// any release from v1.9.7.0 to v1.9.13.0: their forks were not in order.
func TestPresetsStart(t *testing.T) {
	// go-smilo's accounts have SmiloPay, so these are not the genesis blocks of
	// Ethereum's Rinkeby and Görli (params.RinkebyGenesisHash, GoerliGenesisHash).
	// They have been the same since at least v1.9.2.5.
	rinkeby := common.HexToHash("0x253cf7cefce33a408d3bb50ad9c6722fce4f4e12b55ce707f81f349a44d83b43")
	goerli := common.HexToHash("0x42561b71295ef0bfdaffe0707490bf1f10fb3872a195e6907d9909dfad534a9f")

	for _, preset := range []struct {
		flag    string
		genesis *Genesis
		config  *params.ChainConfig
		hash    common.Hash
		chainID int64
	}{
		{"(default)", DefaultGenesisBlock(), params.MainnetChainConfig, params.MainnetGenesisHash, 1},
		{"--testnet", DefaultTestnetGenesisBlock(), params.TestnetChainConfig, params.TestnetGenesisHash, 10},
		{"--rinkeby", DefaultRinkebyGenesisBlock(), params.RinkebyChainConfig, rinkeby, 4},
		{"--goerli", DefaultGoerliGenesisBlock(), params.GoerliChainConfig, goerli, 5},
		// params has no constant for it. It is the same as before the forks changed.
		{"--sport", DefaultSportGenesisBlock(), params.SportChainConfig, common.HexToHash("0xe6ff29360c8524bfc8a07a07f1804bc6a81643a3d00e9320686de4055f713c3b"), 20080914},
	} {
		assert.NoError(t, preset.config.CheckConfigForkOrder(), preset.flag)

		db := rawdb.NewMemoryDatabase()
		config, hash, err := SetupGenesisBlock(db, triedb.NewDatabase(db, nil), preset.genesis)
		require.NoError(t, err, "%s on a new database", preset.flag)
		assert.Equal(t, preset.chainID, config.ChainID.Int64(), preset.flag)
		assert.Equal(t, preset.hash, hash, preset.flag)

		// the node starts again on the same database
		_, again, err := SetupGenesisBlock(db, triedb.NewDatabase(db, nil), preset.genesis)
		require.NoError(t, err, "%s on its own database", preset.flag)
		assert.Equal(t, hash, again, preset.flag)
	}
}

// The two Smilo presets have every fork they list on from the first block.
func TestSmiloPresetForksFromTheStart(t *testing.T) {
	first := big.NewInt(0)
	for flag, config := range map[string]*params.ChainConfig{"--testnet": params.TestnetChainConfig, "--sport": params.SportChainConfig} {
		assert.True(t, config.IsHomestead(first), flag)
		assert.True(t, config.IsEIP150(first), flag)
		assert.True(t, config.IsEIP155(first), flag)
		assert.True(t, config.IsEIP158(first), flag)
		assert.True(t, config.IsByzantium(first), flag)
		assert.True(t, config.IsConstantinople(first), flag)
		assert.True(t, config.IsPetersburg(first), flag)
		assert.False(t, config.IsIstanbul(first), flag)
	}
}
