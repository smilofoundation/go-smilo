// Copyright 2017 The go-ethereum Authors
// This file is part of go-ethereum.
//
// go-ethereum is free software: you can redistribute it and/or modify
// it under the terms of the GNU General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// go-ethereum is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
// GNU General Public License for more details.
//
// You should have received a copy of the GNU General Public License
// along with go-ethereum. If not, see <http://www.gnu.org/licenses/>.

package main

import (
	"bufio"
	"errors"
	"fmt"
	"go-smilo/src/blockchain/smilobft/internal/flags"
	"math/big"
	"os"
	"reflect"
	"runtime"
	"strings"
	"unicode"

	"github.com/urfave/cli/v2"

	"github.com/ethereum/go-ethereum/log"

	"github.com/naoina/toml"

	"github.com/ethereum/go-ethereum/metrics"
	"go-smilo/src/blockchain/smilobft/cmd/utils"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/crypto/kzg4844"
	"go-smilo/src/blockchain/smilobft/eth/ethconfig"
	"go-smilo/src/blockchain/smilobft/internal/ethapi"
	"go-smilo/src/blockchain/smilobft/node"
	"go-smilo/src/blockchain/smilobft/params"
	whisper "go-smilo/src/blockchain/smilobft/whisper/whisperv6"
)

var (
	dumpConfigCommand = &cli.Command{
		Action:      dumpConfig,
		Name:        "dumpconfig",
		Usage:       "Export configuration values in a TOML format",
		ArgsUsage:   "<dumpfile (optional)>",
		Flags:       flags.Merge(nodeFlags, rpcFlags),
		Description: `Export configuration values in TOML format (to stdout by default).`,
	}

	configFileFlag = &cli.StringFlag{
		Name:     "config",
		Usage:    "TOML configuration file",
		Category: flags.EthCategory,
	}
)

// These settings ensure that TOML keys use the same names as Go struct fields.
var tomlSettings = toml.Config{
	NormFieldName: func(rt reflect.Type, key string) string {
		return key
	},
	FieldToKey: func(rt reflect.Type, field string) string {
		return field
	},
	MissingField: func(rt reflect.Type, field string) error {
		// The dashboard is gone, as in go-ethereum 1.9.8. dumpconfig wrote its
		// section into every config file, which must not stop the node now.
		if field == "Dashboard" && rt == reflect.TypeOf(gethConfig{}) {
			log.Warn("The dashboard has been removed, ignoring the [Dashboard] section of the config file")
			return nil
		}
		id := fmt.Sprintf("%s.%s", rt.String(), field)
		if deprecated(id) {
			log.Warn("Config field is deprecated and won't have an effect", "name", id)
			return nil
		}
		var link string
		if unicode.IsUpper(rune(rt.Name()[0])) && rt.PkgPath() != "main" {
			link = fmt.Sprintf(", see https://godoc.org/%s#%s for available fields", rt.PkgPath(), rt.Name())
		}
		return fmt.Errorf("field '%s' is not defined in %s%s", field, rt.String(), link)
	},
}

type ethstatsConfig struct {
	URL string `toml:",omitempty"`
}

type gethConfig struct {
	Eth      ethconfig.Config
	Shh      whisper.Config
	Node     node.Config
	Ethstats ethstatsConfig
	Metrics  metrics.Config
}

func loadConfig(file string, cfg *gethConfig) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()

	err = tomlSettings.NewDecoder(bufio.NewReader(f)).Decode(cfg)
	// Add file name to errors that have a line number.
	if _, ok := err.(*toml.LineError); ok {
		err = errors.New(file + ", " + err.Error())
	}
	// the key of the external signer in older config files
	if old := cfg.Node.OldExternalSigner; old != "" && cfg.Node.ExternalSigner == "" {
		log.Warn("The config key omitempty is deprecated, use ExternalSigner", "signer", old)
		cfg.Node.ExternalSigner = old
	}
	cfg.Node.OldExternalSigner = ""
	return err
}

func defaultNodeConfig() node.Config {
	cfg := node.DefaultConfig
	cfg.Name = clientIdentifier
	cfg.Version = params.VersionWithCommit(gitCommit, gitDate)
	cfg.HTTPModules = append(cfg.HTTPModules, "eth")
	cfg.WSModules = append(cfg.WSModules, "eth")
	cfg.IPCPath = clientIdentifier + ".ipc"
	return cfg
}

// loadBaseConfig loads the gethConfig based on the given command line
// parameters and config file.
func loadBaseConfig(ctx *cli.Context) gethConfig {
	// Load defaults.
	cfg := gethConfig{
		Eth:     ethconfig.Defaults,
		Shh:     whisper.DefaultConfig,
		Node:    defaultNodeConfig(),
		Metrics: metrics.DefaultConfig,
	}

	// Load config file.
	if file := ctx.String(configFileFlag.Name); file != "" {
		if err := loadConfig(file, &cfg); err != nil {
			utils.Fatalf("%v", err)
		}
	}

	// Apply flags.
	utils.SetNodeConfig(ctx, &cfg.Node)
	return cfg
}

// makeConfigNode loads geth configuration and creates a blank node instance.
func makeConfigNode(ctx *cli.Context) (*node.Node, gethConfig) {

	log.Warn(`
                                                                              
    @@                                                                        
     @@@@@ @@@@@@@@@@@@@                         @@@@  @@@@@                  
  @@ @@@@@ @@@@@@@@@@@@@                         @@@@  @@@@@                  
     @@@@@ @@@@@@@@@@@@@                               @@@@@                  
     @@@@@                @@@@ @@@@@  @@@@@@@    @@@@  @@@@@     @@@@@@@      
     @@@@@@@@@@@@@@@@@@@  @@@@@@@@@@@@@@@@@@@@   @@@@  @@@@@   @@@@@@@@@@@    
     @@@@@@@@@@@@@@@@@@@  @@@@@   @@@@    @@@@   @@@@  @@@@@  @@@@     @@@@   
                   @@@@@  @@@@    @@@@    @@@@   @@@@  @@@@@  @@@       @@@   
     @@@@@@@@@@@@@@@@@@@  @@@@    @@@@    @@@@   @@@@  @@@@@  @@@@     @@@@   
     @@@@@@@@@@@@@@@@@@@  @@@@    @@@@    @@@@   @@@@  @@@@@   @@@@@@@@@@@    
     @@@@@@@@@@@@@@@@@@@  @@@@    @@@@    @@@@   @@@@  @@@@@     @@@@@@@    @@
                                                                              
`)

	if !ctx.Bool(utils.SportFlag.Name) && !ctx.Bool(utils.TestnetFlag.Name) && !ctx.Bool(utils.ClassicFlag.Name) && !ctx.Bool(utils.MordorFlag.Name) {
		log.Error("Failed to start Smilo network. Please use --sport (mainnet) or --testnet (testnet)")
	} else {
		log.Info("Starting Smilo network, ", "sport", ctx.String(utils.SportFlag.Name), "testnet", ctx.String(utils.TestnetFlag.Name))
	}

	cfg := loadBaseConfig(ctx)
	stack, err := node.New(&cfg.Node)
	if err != nil {
		utils.Fatalf("Failed to create the protocol stack: %v", err)
	}
	utils.SetEthConfig(ctx, stack, &cfg.Eth)
	if ctx.IsSet(utils.EthStatsURLFlag.Name) {
		cfg.Ethstats.URL = ctx.String(utils.EthStatsURLFlag.Name)
	}
	applyMetricConfig(ctx, &cfg)
	utils.SetShhConfig(ctx, stack, &cfg.Shh)

	return stack, cfg
}

// enableWhisper returns true in case one of the whisper flags is set.
func enableWhisper(ctx *cli.Context) bool {
	for _, flag := range whisperFlags {
		if ctx.IsSet(flag.Names()[0]) {
			return true
		}
	}
	return false
}

// makeFullNode loads geth configuration and creates the Smilo backend.
func makeFullNode(ctx *cli.Context) (*node.Node, ethapi.Backend) {
	log.Info("$$$$$$$$$ makeFullNode, will RegisterEthService")
	stack, cfg := makeConfigNode(ctx)

	initGenesisOnStart(ctx, stack)

	// The plugin manager goes first: what is registered after it can use it, and it
	// starts first. Any fatal error at this point is safe.
	if cfg.Node.Plugins != nil {
		utils.RegisterPluginService(stack, &cfg.Node, ctx.Bool(utils.PluginSkipVerifyFlag.Name), ctx.Bool(utils.PluginLocalVerifyFlag.Name), ctx.String(utils.PluginPublicKeyFlag.Name))
	}

	if ctx.IsSet(utils.OverrideLondonFlag.Name) {
		cfg.Eth.OverrideLondon = new(big.Int).SetUint64(ctx.Uint64(utils.OverrideLondonFlag.Name))
	}
	if ctx.IsSet(utils.OverrideCancun.Name) {
		v := ctx.Uint64(utils.OverrideCancun.Name)
		cfg.Eth.OverrideCancun = &v
	}
	if ctx.IsSet(utils.OverridePrague.Name) {
		v := ctx.Uint64(utils.OverridePrague.Name)
		cfg.Eth.OverridePrague = &v
	}
	// The initialization of the KZG library can take up to 2 seconds
	// We start this here in parallel, so it should be available
	// once we start executing blocks. It's threadsafe.
	if !ctx.Bool(utils.CryptoKZGLazyFlag.Name) {
		go func() {
			log.Info("Initializing the KZG library", "backend", ctx.String(utils.CryptoKZGFlag.Name))
			kzg4844.Warmup()
		}()
	}
	backend, ethService := utils.RegisterEthService(stack, &cfg.Eth)

	// Create gauge with geth system and build information
	if ethService != nil { // The 'eth' backend may be nil in light mode
		var protos []string
		for _, p := range ethService.Protocols() {
			protos = append(protos, fmt.Sprintf("%v/%d", p.Name, p.Version))
		}
		metrics.NewRegisteredGaugeInfo("geth/info", nil).Update(metrics.GaugeInfoValue{
			"arch":      runtime.GOARCH,
			"os":        runtime.GOOS,
			"version":   cfg.Node.Version,
			"protocols": strings.Join(protos, ","),
		})
	}

	if cfg.Node.IsPermissionEnabled() {
		if ethService == nil {
			utils.Fatalf("Permissions need a full node, not a light client")
		}
		utils.RegisterPermissionService(stack, ethService)
	}
	utils.RegisterConsensusService(stack, ethService, cfg.Eth.NetworkId)
	// Warn users to migrate if they have a legacy freezer format.
	if ethService != nil && !ctx.IsSet(utils.IgnoreLegacyReceiptsFlag.Name) {
		firstIdx := uint64(0)
		// Hack to speed up check for mainnet because we know
		// the first non-empty block.
		ghash := rawdb.ReadCanonicalHash(ethService.ChainDb(), 0)
		if cfg.Eth.NetworkId == 1 && ghash == params.MainnetGenesisHash {
			firstIdx = 46147
		}
		isLegacy, _, err := dbHasLegacyReceipts(ethService.ChainDb(), firstIdx)
		if err != nil {
			log.Error("Failed to check db for legacy receipts", "err", err)
		} else if isLegacy {
			stack.Close()
			utils.Fatalf("Database has receipts with a legacy format. Please run `geth db freezer-migrate`.")
		}
	}

	// Configure log filter RPC API.
	filterSystem := utils.RegisterFilterAPI(stack, backend, &cfg.Eth)

	// Whisper must be explicitly enabled by specifying at least 1 whisper flag or in dev mode
	shhEnabled := enableWhisper(ctx)
	shhAutoEnabled := !ctx.IsSet(utils.WhisperEnabledFlag.Name) && ctx.IsSet(utils.DeveloperFlag.Name)
	if shhEnabled || shhAutoEnabled {
		if ctx.IsSet(utils.WhisperMaxMessageSizeFlag.Name) {
			cfg.Shh.MaxMessageSize = uint32(ctx.Int(utils.WhisperMaxMessageSizeFlag.Name))
		}
		if ctx.IsSet(utils.WhisperMinPOWFlag.Name) {
			cfg.Shh.MinimumAcceptedPOW = ctx.Float64(utils.WhisperMinPOWFlag.Name)
		}
		if ctx.IsSet(utils.WhisperRestrictConnectionBetweenLightClientsFlag.Name) {
			cfg.Shh.RestrictConnectionBetweenLightClients = true
		}
		utils.RegisterShhService(stack, &cfg.Shh)
	}
	// Configure GraphQL if requested.
	if ctx.Bool(utils.GraphQLEnabledFlag.Name) {
		utils.RegisterGraphQLService(stack, backend, filterSystem, &cfg.Node)
	}
	// Add the Ethereum Stats daemon if requested.
	if cfg.Ethstats.URL != "" {
		utils.RegisterEthStatsService(stack, backend, cfg.Ethstats.URL)
	}
	return stack, backend
}

// dumpConfig is the dumpconfig command.
func dumpConfig(ctx *cli.Context) error {
	_, cfg := makeConfigNode(ctx)
	comment := ""

	if cfg.Eth.Genesis != nil {
		cfg.Eth.Genesis = nil
		comment += "# Note: this config doesn't contain the genesis block.\n\n"
	}

	out, err := tomlSettings.Marshal(&cfg)
	if err != nil {
		return err
	}

	dump := os.Stdout
	if ctx.NArg() > 0 {
		dump, err = os.OpenFile(ctx.Args().Get(0), os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0644)
		if err != nil {
			return err
		}
		defer dump.Close()
	}
	dump.WriteString(comment)
	dump.Write(out)

	return nil
}

// smiloValidateConsensus checks if a consensus was used. The node is killed if consensus was not used
func smiloValidateConsensus(backend ethapi.Backend) {
	if backend == nil || backend.ChainConfig() == nil {
		log.Warn("Consensus not specified")
		return
	}
	config := backend.ChainConfig()
	if config.Sport == nil && config.Istanbul == nil && config.SportDAO == nil && config.Tendermint == nil && config.Clique == nil && config.QBFT == nil && config.HotStuff == nil && config.Raft == nil && config.Jolteon == nil && config.ChainedHotStuff == nil && config.MonadBFT == nil && config.FastHotStuff == nil && config.ZBFT == nil && config.PoW == nil {
		log.Warn("Consensus not specified")
	}
}

func applyMetricConfig(ctx *cli.Context, cfg *gethConfig) {
	if ctx.IsSet(utils.MetricsEnabledFlag.Name) {
		cfg.Metrics.Enabled = ctx.Bool(utils.MetricsEnabledFlag.Name)
	}
	if ctx.IsSet(utils.MetricsEnabledExpensiveFlag.Name) {
		cfg.Metrics.EnabledExpensive = ctx.Bool(utils.MetricsEnabledExpensiveFlag.Name)
	}
	if ctx.IsSet(utils.MetricsHTTPFlag.Name) {
		cfg.Metrics.HTTP = ctx.String(utils.MetricsHTTPFlag.Name)
	}
	if ctx.IsSet(utils.MetricsPortFlag.Name) {
		cfg.Metrics.Port = ctx.Int(utils.MetricsPortFlag.Name)
	}
	if ctx.IsSet(utils.MetricsEnableInfluxDBFlag.Name) {
		cfg.Metrics.EnableInfluxDB = ctx.Bool(utils.MetricsEnableInfluxDBFlag.Name)
	}
	if ctx.IsSet(utils.MetricsInfluxDBEndpointFlag.Name) {
		cfg.Metrics.InfluxDBEndpoint = ctx.String(utils.MetricsInfluxDBEndpointFlag.Name)
	}
	if ctx.IsSet(utils.MetricsInfluxDBDatabaseFlag.Name) {
		cfg.Metrics.InfluxDBDatabase = ctx.String(utils.MetricsInfluxDBDatabaseFlag.Name)
	}
	if ctx.IsSet(utils.MetricsInfluxDBUsernameFlag.Name) {
		cfg.Metrics.InfluxDBUsername = ctx.String(utils.MetricsInfluxDBUsernameFlag.Name)
	}
	if ctx.IsSet(utils.MetricsInfluxDBPasswordFlag.Name) {
		cfg.Metrics.InfluxDBPassword = ctx.String(utils.MetricsInfluxDBPasswordFlag.Name)
	}
	if ctx.IsSet(utils.MetricsInfluxDBTagsFlag.Name) {
		cfg.Metrics.InfluxDBTags = ctx.String(utils.MetricsInfluxDBTagsFlag.Name)
	}
}

func deprecated(field string) bool {
	switch field {
	case "ethconfig.Config.EVMInterpreter":
		return true
	case "ethconfig.Config.EWASMInterpreter":
		return true
	case "ethconfig.Config.TrieCleanCacheJournal":
		return true
	case "ethconfig.Config.TrieCleanCacheRejournal":
		return true
	default:
		return false
	}
}
