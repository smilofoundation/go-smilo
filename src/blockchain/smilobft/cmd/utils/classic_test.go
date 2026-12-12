package utils

import (
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/stretchr/testify/require"
	"github.com/urfave/cli/v2"

	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/eth/ethconfig"
	"go-smilo/src/blockchain/smilobft/node"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/triedb"
)

// --classic and --mordor: the network id, the genesis, the blocks a peer must have, the DNS tree, the bootnodes and the datadir.
func TestClassicAndMordorPresets(t *testing.T) {
	require.EqualValues(t, 1, params.ClassicNetworkID) // typed from core-geth (ClassicChainConfig NetworkID 1, Mordor 7)
	require.EqualValues(t, 7, params.MordorNetworkID)
	for _, tt := range []struct {
		flag      string
		networkID uint64
		genesis   common.Hash
		required  map[uint64]common.Hash
		dns       string
		bootnodes int
		datadir   string
	}{
		{"classic", 1, params.ClassicGenesisHash, params.ClassicRequiredBlocks, "enrtree://AJE62Q4DUX4QMMXEHCSSCSC65TDHZYSMONSD64P3WULVLSF6MRQ3K@all.classic.etcdisco.net", 3, "classic"},
		{"mordor", 7, params.MordorGenesisHash, params.MordorRequiredBlocks, "enrtree://AJE62Q4DUX4QMMXEHCSSCSC65TDHZYSMONSD64P3WULVLSF6MRQ3K@all.mordor.etcdisco.net", 0, "mordor"},
	} {
		t.Run(tt.flag, func(t *testing.T) {
			app := cli.NewApp()
			app.Flags = []cli.Flag{ClassicFlag, MordorFlag, NetworkIdFlag, BootnodesFlag, DataDirFlag, EthRequiredBlocksFlag}
			app.Action = func(ctx *cli.Context) error {
				// the preset
				cfg := &ethconfig.Config{}
				switch {
				case ctx.Bool(ClassicFlag.Name):
					setClassicPreset(ctx, cfg, params.ClassicNetworkID, core.DefaultClassicGenesisBlock(), params.ClassicRequiredBlocks, params.ClassicGenesisHash)
				case ctx.Bool(MordorFlag.Name):
					setClassicPreset(ctx, cfg, params.MordorNetworkID, core.DefaultMordorGenesisBlock(), params.MordorRequiredBlocks, params.MordorGenesisHash)
				}
				require.Equal(t, tt.networkID, cfg.NetworkId)
				require.Equal(t, tt.required, cfg.RequiredBlocks)
				require.Equal(t, []string{tt.dns}, cfg.EthDiscoveryURLs)
				// a genesis of its own: the hash of the real network, and not the global config
				db := rawdb.NewMemoryDatabase()
				block := cfg.Genesis.MustCommit(db, triedb.NewDatabase(db, nil))
				require.Equal(t, tt.genesis, block.Hash())
				require.NotSame(t, params.ClassicChainConfig, cfg.Genesis.Config)
				require.NotSame(t, params.MordorChainConfig, cfg.Genesis.Config)
				// the bootnodes of the flag
				var p2pCfg p2p.Config
				setBootstrapNodes(ctx, &p2pCfg)
				require.Len(t, p2pCfg.BootstrapNodes, tt.bootnodes)
				// the datadir: a directory of its own under the default one
				nodeCfg := node.Config{DataDir: node.DefaultDataDir()}
				SetNodeConfig(ctx, &nodeCfg)
				require.Equal(t, filepath.Join(node.DefaultDataDir(), tt.datadir), nodeCfg.DataDir)
				return nil
			}
			require.NoError(t, app.Run([]string{"geth", "--" + tt.flag}))
		})
	}
	// the operator's choices win: --networkid and --eth.requiredblocks
	app := cli.NewApp()
	app.Flags = []cli.Flag{ClassicFlag, NetworkIdFlag}
	app.Action = func(ctx *cli.Context) error {
		cfg := &ethconfig.Config{NetworkId: 99, RequiredBlocks: map[uint64]common.Hash{5: {1}}}
		setClassicPreset(ctx, cfg, params.ClassicNetworkID, core.DefaultClassicGenesisBlock(), params.ClassicRequiredBlocks, params.ClassicGenesisHash)
		require.Equal(t, uint64(99), cfg.NetworkId, "--networkid is the operator's")
		require.Equal(t, map[uint64]common.Hash{5: {1}}, cfg.RequiredBlocks, "--eth.requiredblocks is the operator's")
		return nil
	}
	require.NoError(t, app.Run([]string{"geth", "--classic", "--networkid", "99"}))
}
