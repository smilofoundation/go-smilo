// Copyright 2015 The go-ethereum Authors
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
	"encoding/json"
	"errors"
	"fmt"
	"go-smilo/src/blockchain/smilobft/internal/flags"
	"io"
	"os"
	"runtime"
	"strconv"
	"sync/atomic"
	"time"

	"github.com/davecgh/go-spew/spew"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/consensus/sportdao"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/config"

	"go-smilo/src/blockchain/smilobft/core/rawdb"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/urfave/cli/v2"

	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/metrics"
	"go-smilo/src/blockchain/smilobft/cmd/utils"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/state"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/node"
	"go-smilo/src/blockchain/smilobft/params"
)

var (
	initCommand = &cli.Command{
		Action:    initGenesis,
		Name:      "init",
		Usage:     "Bootstrap and initialize a new genesis block",
		ArgsUsage: "<genesisPath>",
		Flags:     flags.Merge([]cli.Flag{utils.OverrideCancun, utils.OverridePrague}, utils.DatabaseFlags),
		Description: `
The init command initializes a new genesis block and definition for the network.
This is a destructive action and changes the network in which you will be
participating.

It expects the genesis file as argument.`,
	}
	dumpGenesisCommand = &cli.Command{
		Action:    dumpGenesis,
		Name:      "dumpgenesis",
		Usage:     "Dumps genesis block JSON configuration to stdout",
		ArgsUsage: "",
		Flags: []cli.Flag{
			utils.TestnetFlag,
			utils.RinkebyFlag,
			utils.GoerliFlag,
			utils.ClassicFlag,
			utils.MordorFlag,
		},
		Category: "BLOCKCHAIN COMMANDS",
		Description: `
The dumpgenesis command dumps the genesis block configuration in JSON format to stdout.`,
	}
	importCommand = &cli.Command{
		Action:    importChain,
		Name:      "import",
		Usage:     "Import a blockchain file",
		ArgsUsage: "<filename> (<filename 2> ... <filename N>) ",
		Flags: flags.Merge([]cli.Flag{
			utils.SyncModeFlag,
			utils.GCModeFlag,
			utils.SnapshotFlag,
			utils.CacheFlag,
			utils.CacheDatabaseFlag,
			utils.CacheTrieFlag,
			utils.CacheGCFlag,
			utils.CacheSnapshotFlag,
			utils.CacheNoPrefetchFlag,
			utils.CachePreimagesFlag,
			utils.NoCompactionFlag,
			utils.MetricsEnabledFlag,
			utils.MetricsEnabledExpensiveFlag,
			utils.MetricsHTTPFlag,
			utils.MetricsPortFlag,
			utils.MetricsEnableInfluxDBFlag,
			utils.MetricsInfluxDBEndpointFlag,
			utils.MetricsInfluxDBDatabaseFlag,
			utils.MetricsInfluxDBUsernameFlag,
			utils.MetricsInfluxDBPasswordFlag,
			utils.MetricsInfluxDBTagsFlag,
			utils.MetricsInfluxDBIntervalFlag,
			utils.TxLookupLimitFlag,
			utils.VMTraceFlag,
			utils.VMTraceJsonConfigFlag,
			utils.TransactionHistoryFlag,
			utils.StateHistoryFlag,
		}, utils.DatabaseFlags),
		Description: `
The import command allows the import of blocks from an RLP-encoded format. This format can be a single file
containing multiple RLP-encoded blocks, or multiple files can be given.

If only one file is used, an import error will result in the entire import process failing. If
multiple files are processed, the import process will continue even if an individual RLP file fails
to import successfully.`,
	}
	exportCommand = &cli.Command{
		Action:    exportChain,
		Name:      "export",
		Usage:     "Export blockchain into file",
		ArgsUsage: "<filename> [<blockNumFirst> <blockNumLast>]",
		Flags: flags.Merge([]cli.Flag{
			utils.CacheFlag,
			utils.SyncModeFlag,
		}, utils.DatabaseFlags),
		Description: `
Requires a first argument of the file to write to.
Optional second and third arguments control the first and
last block to write. In this mode, the file will be appended
if already existing. If the file ends with .gz, the output will
be gzipped.`,
	}
	importPreimagesCommand = &cli.Command{
		Action:    importPreimages,
		Name:      "import-preimages",
		Usage:     "Import the preimage database from an RLP stream",
		ArgsUsage: "<datafile>",
		Flags: flags.Merge([]cli.Flag{
			utils.CacheFlag,
			utils.SyncModeFlag,
		}, utils.DatabaseFlags),
		Description: `
The import-preimages command imports hash preimages from an RLP encoded stream.
It's deprecated, please use "geth db import" instead.
`,
	}
	exportPreimagesCommand = &cli.Command{
		Action:    exportPreimages,
		Name:      "export-preimages",
		Usage:     "Export the preimage database into an RLP stream",
		ArgsUsage: "<dumpfile>",
		Flags: flags.Merge([]cli.Flag{
			utils.CacheFlag,
			utils.SyncModeFlag,
		}, utils.DatabaseFlags),
		Description: `
The export-preimages command exports hash preimages to an RLP encoded stream.
It's deprecated, please use "geth db export" instead.
`,
	}
	dumpCommand = &cli.Command{
		Action:    dump,
		Name:      "dump",
		Usage:     "Dump a specific block from storage",
		ArgsUsage: "[? <blockHash> | <blockNum>]",
		Flags: flags.Merge([]cli.Flag{
			utils.CacheFlag,
			utils.IterativeOutputFlag,
			utils.ExcludeCodeFlag,
			utils.ExcludeStorageFlag,
			utils.IncludeIncompletesFlag,
			utils.StartKeyFlag,
			utils.DumpLimitFlag,
		}, utils.DatabaseFlags),
		Description: `
This command dumps out the state for a given block (or latest, if none provided).
`,
	}
)

// In the regular Genesis / ChainConfig struct, due to the way go deserializes
// json, IsQuorum defaults to false (when not specified). Here we specify it as
// a pointer so we can make the distinction and default unspecified to true.
func getIsSmilo(file io.Reader) (isSmilo, isGas, isGasRefunded bool) {
	targetStruct := new(struct {
		Config *struct {
			IsSmilo       *bool `json:"isSmilo"`
			IsGas         *bool `json:"isGas"`
			IsGasRefunded *bool `json:"isGasRefunded"`
		} `json:"config"`
	})

	if err := json.NewDecoder(file).Decode(targetStruct); err != nil {
		log.Error("Could not decode file with targetStruct, ", "file", file, "targetStruct", targetStruct)
		utils.Fatalf("getIsSmilo, invalid genesis file: %v", err)
	}

	isSmilo = targetStruct.Config.IsSmilo == nil || *targetStruct.Config.IsSmilo

	isGas = targetStruct.Config.IsGas == nil || *targetStruct.Config.IsGas

	isGasRefunded = targetStruct.Config.IsGasRefunded == nil || *targetStruct.Config.IsGasRefunded

	return isSmilo, isGas, isGasRefunded
}

// initGenesis will initialise the given JSON format genesis file and writes it as
// the zero'd block (i.e. genesis) or will fail hard if it can't succeed.
func initGenesis(ctx *cli.Context) error {
	if ctx.Args().Len() != 1 {
		utils.Fatalf("need genesis.json file as the only argument")
	}
	genesisPath := ctx.Args().First()
	if len(genesisPath) == 0 {
		utils.Fatalf("invalid path to genesis file")
	}
	genesis, err := loadGenesis(genesisPath)
	if err != nil {
		return err
	}

	// Open an initialise both full and light databases
	stack, _ := makeConfigNode(ctx)
	defer stack.Close()

	if err := writeGenesis(ctx, stack, genesis); err != nil {
		utils.Fatalf("%v", err)
	}
	return nil
}

// loadGenesis reads and validates a JSON format genesis file, and fills in the
// defaults of the consensus engine and the Autonity contract.
func loadGenesis(genesisPath string) (*core.Genesis, error) {
	log.Info("Will open Genesis file, ", "genesisPath", genesisPath)
	file, err := os.Open(genesisPath)
	if err != nil {
		return nil, fmt.Errorf("failed to read genesis file: %v", err)
	}
	defer file.Close()

	genesis := new(core.Genesis)
	if err := json.NewDecoder(file).Decode(genesis); err != nil {
		return nil, fmt.Errorf("invalid genesis file: %v", err)
	}
	if genesis.Config == nil {
		return nil, fmt.Errorf("invalid genesis file: no config section")
	}
	log.Info("Decoded Genesis file, ", "genesis", genesis, "genesis.Config", genesis.Config, "genesis.Config.AutonityContractConfig", genesis.Config.AutonityContractConfig, "genesis.Config.SportDAO", genesis.Config.SportDAO)

	if _, err := file.Seek(0, 0); err != nil {
		return nil, err
	}

	//define config for gas option
	//define config for smilo option
	genesis.Config.IsSmilo, genesis.Config.IsGas, genesis.Config.IsGasRefunded = getIsSmilo(file)
	if genesis.Config.NoSmiloPay {
		// An Ethereum chain (a genesis of go-ethereum has none of these keys, which default to true here): the
		// rules of Smilo, with free refunded gas among them, would give other balances than go-ethereum's. Gas is
		// charged (isGas: a chain without it takes no gas price at all), never refunded.
		genesis.Config.IsSmilo, genesis.Config.IsGas, genesis.Config.IsGasRefunded = false, true, false
	}
	if err := genesis.Config.CheckChainID(); err != nil {
		return nil, err
	}

	log.Info("$$$$$$$$$$ Init, SMILO Genesis, ", "IsSmilo", genesis.Config.IsSmilo, "IsGas", genesis.Config.IsGas, "IsGasRefunded", genesis.Config.IsGasRefunded)

	if genesis.Config.AutonityContractConfig != nil {
		log.Info("$$$$$$$$$$ Init, AutonityContractConfig, ", "genesis.Config.AutonityContractConfig", genesis.Config.AutonityContractConfig)
		consensusVersion := ""
		if genesis.Config.Tendermint != nil {
			consensusVersion = params.AutonityVersionTendermint
		}
		if err := genesis.Config.AutonityContractConfig.Prepare(consensusVersion); err != nil {
			spew.Dump(genesis.Config.AutonityContractConfig)
			return nil, fmt.Errorf("autonity contract section is invalid. error:%v", err.Error())
		}
		log.Info("$$$$$$$$$$ Init, AFTER AutonityContractConfig Prepare", "genesis.Config.AutonityContractConfig", genesis.Config.AutonityContractConfig)

	} else {
		log.Warn("$$$$$$$$$$ Init, Smart contract governance not defined !")
		//panic("$$$$$$$$$$ Init, Smart contract governance not defined !")
	}

	// check the data given as a part of newMaxConfigData to ensure that
	// its in expected order
	if err := genesis.Config.CheckMaxCodeConfigData(); err != nil {
		return nil, fmt.Errorf("maxCodeSize data invalid: %v", err)
	}

	setupBFTDefaults(genesis)
	return genesis, nil
}

// writeGenesis writes the genesis block into both the full and the light database
// of the node. It fails when a database already holds a different or an
// incompatible chain.
func writeGenesis(ctx *cli.Context, stack *node.Node, genesis *core.Genesis) error {
	var overrides core.ChainOverrides
	if ctx.IsSet(utils.OverrideCancun.Name) {
		v := ctx.Uint64(utils.OverrideCancun.Name)
		overrides.OverrideCancun = &v
	}
	if ctx.IsSet(utils.OverridePrague.Name) {
		v := ctx.Uint64(utils.OverridePrague.Name)
		overrides.OverridePrague = &v
	}
	for _, name := range []string{"chaindata", "lightchaindata"} {
		chaindb, err := stack.OpenDatabaseWithFreezer(name, 0, 0, ctx.String(utils.AncientFlag.Name), "", false)
		if err != nil {
			return fmt.Errorf("failed to open database: %v", err)
		}
		// the preimages of the genesis accounts are saved (go-ethereum 1.10.22)
		triedb := utils.MakeTrieDatabase(ctx, chaindb, true, false)
		_, hash, err := core.SetupGenesisBlockWithOverride(chaindb, triedb, genesis, &overrides)
		triedb.Close()
		chaindb.Close()
		if err != nil {
			return fmt.Errorf("failed to write genesis block: %v", err)
		}
		log.Info("Successfully wrote genesis state", "database", name, "hash", hash, "genesis", genesis)
	}
	return nil
}

// initGenesisOnStart applies the file given with --genesis before the node
// starts, so that a new node does not need a separate "geth init".
func initGenesisOnStart(ctx *cli.Context, stack *node.Node) {
	genesisPath := ctx.String(utils.InitGenesisFlag.Name)
	if genesisPath == "" {
		return
	}
	genesis, err := loadGenesis(genesisPath)
	if err != nil {
		utils.Fatalf("%v", err)
	}
	if err := writeGenesis(ctx, stack, genesis); err != nil {
		utils.Fatalf("%v", err)
	}
}

func setupBFTDefaults(genesis *core.Genesis) {
	if genesis == nil || genesis.Config == nil {
		return
	}

	if genesis.Config.Istanbul != nil {
		if genesis.Config.Istanbul.Epoch == 0 {
			genesis.Config.Istanbul.Epoch = istanbul.DefaultConfig.Epoch
		}
		if genesis.Config.Istanbul.RequestTimeout == 0 {
			genesis.Config.Istanbul.RequestTimeout = istanbul.DefaultConfig.RequestTimeout
		}
		if genesis.Config.Istanbul.BlockPeriod == 0 {
			genesis.Config.Istanbul.BlockPeriod = istanbul.DefaultConfig.BlockPeriod
		}
	}

	if genesis.Config.QBFT != nil {
		if genesis.Config.QBFT.Epoch == 0 {
			genesis.Config.QBFT.Epoch = istanbul.DefaultConfig.Epoch
		}
		if genesis.Config.QBFT.RequestTimeout == 0 {
			genesis.Config.QBFT.RequestTimeout = istanbul.DefaultConfig.RequestTimeout
		}
		if genesis.Config.QBFT.BlockPeriod == 0 {
			genesis.Config.QBFT.BlockPeriod = istanbul.DefaultConfig.BlockPeriod
		}
	}

	if genesis.Config.PoW != nil {
		if err := genesis.Config.CheckPoW(); err != nil {
			utils.Fatalf("%v", err)
		}
	}

	if genesis.Config.MonadBFT != nil {
		if err := genesis.Config.MonadBFT.Check(); err != nil {
			utils.Fatalf("%v", err)
		}
		if genesis.Config.MonadBFT.BlockPeriod == 0 {
			genesis.Config.MonadBFT.BlockPeriod = 1
		}
	}

	if genesis.Config.FastHotStuff != nil {
		if err := genesis.Config.FastHotStuff.Check(); err != nil {
			utils.Fatalf("%v", err)
		}
		if genesis.Config.FastHotStuff.BlockPeriod == 0 {
			genesis.Config.FastHotStuff.BlockPeriod = 1
		}
	}

	if genesis.Config.ZBFT != nil {
		if err := genesis.Config.ZBFT.Check(); err != nil {
			utils.Fatalf("%v", err)
		}
		if genesis.Config.ZBFT.BlockPeriod == 0 {
			genesis.Config.ZBFT.BlockPeriod = 1
		}
		if genesis.Config.ZBFT.EpochPeriod == 0 {
			genesis.Config.ZBFT.EpochPeriod = 1800
		}
	}

	if genesis.Config.Jolteon != nil {
		if err := genesis.Config.Jolteon.Check(); err != nil {
			utils.Fatalf("%v", err)
		}
		if genesis.Config.Jolteon.BlockPeriod == 0 {
			genesis.Config.Jolteon.BlockPeriod = 1
		}
	}

	if genesis.Config.ChainedHotStuff != nil {
		if err := genesis.Config.ChainedHotStuff.Check(); err != nil {
			utils.Fatalf("%v", err)
		}
		if genesis.Config.ChainedHotStuff.BlockPeriod == 0 {
			genesis.Config.ChainedHotStuff.BlockPeriod = 1
		}
	}

	if genesis.Config.Raft != nil {
		if err := genesis.Config.Raft.Check(); err != nil {
			utils.Fatalf("%v", err)
		}
		if genesis.Config.Raft.BlockPeriod == 0 {
			genesis.Config.Raft.BlockPeriod = 1
		}
	}

	if genesis.Config.HotStuff != nil {
		if genesis.Config.HotStuff.Epoch == 0 {
			genesis.Config.HotStuff.Epoch = istanbul.DefaultConfig.Epoch
		}
		if genesis.Config.HotStuff.RequestTimeout == 0 {
			genesis.Config.HotStuff.RequestTimeout = istanbul.DefaultConfig.RequestTimeout
		}
		if genesis.Config.HotStuff.BlockPeriod == 0 {
			genesis.Config.HotStuff.BlockPeriod = istanbul.DefaultConfig.BlockPeriod
		}
	}

	defaultConfig := config.DefaultConfig()

	if genesis.Config.Tendermint != nil {
		if genesis.Config.Tendermint.BlockPeriod == 0 {
			genesis.Config.Tendermint.BlockPeriod = defaultConfig.BlockPeriod
		}
	}

	if genesis.Config.SportDAO != nil {
		if genesis.Config.SportDAO.Epoch == 0 {
			genesis.Config.SportDAO.Epoch = sportdao.DefaultConfig.Epoch
		}
		//if genesis.Config.SportDAO.RequestTimeout == 0 {
		//	genesis.Config.SportDAO.RequestTimeout = sportdao.DefaultConfig.RequestTimeout
		//}
		//if genesis.Config.SportDAO.BlockPeriod == 0 {
		//	genesis.Config.SportDAO.BlockPeriod = sportdao.DefaultConfig.BlockPeriod
		//}
	}
}

func dumpGenesis(ctx *cli.Context) error {
	// TODO(rjl493456442) support loading from the custom datadir
	genesis := utils.MakeGenesis(ctx)
	if genesis == nil {
		genesis = core.DefaultGenesisBlock()
	}
	if err := json.NewEncoder(os.Stdout).Encode(genesis); err != nil {
		utils.Fatalf("could not encode genesis")
	}
	utils.Fatalf("no network preset provided, no existing genesis in the default datadir")
	return nil
}

func importChain(ctx *cli.Context) error {
	if ctx.Args().Len() < 1 {
		utils.Fatalf("This command requires an argument.")
	}
	// Start metrics export if enabled
	utils.SetupMetrics(ctx)
	// Start system runtime metrics collection
	go metrics.CollectProcessMetrics(3 * time.Second)

	stack, _ := makeConfigNode(ctx)
	defer stack.Close()

	chain, db := utils.MakeChain(ctx, stack, true, false)
	defer db.Close()

	// Start periodically gathering memory profiles
	var peakMemAlloc, peakMemSys atomic.Uint64
	go func() {
		stats := new(runtime.MemStats)
		for {
			runtime.ReadMemStats(stats)
			if peakMemAlloc.Load() < stats.Alloc {
				peakMemAlloc.Store(stats.Alloc)
			}
			if peakMemSys.Load() < stats.Sys {
				peakMemSys.Store(stats.Sys)
			}
			time.Sleep(5 * time.Second)
		}
	}()
	// Import the chain
	start := time.Now()

	var importErr error

	if ctx.Args().Len() == 1 {
		if err := utils.ImportChain(chain, ctx.Args().First()); err != nil {
			importErr = err
			log.Error("Import error", "err", err)
		}
	} else {
		for _, arg := range ctx.Args().Slice() {
			if err := utils.ImportChain(chain, arg); err != nil {
				importErr = err
				log.Error("Import error", "file", arg, "err", err)
				if err == utils.ErrImportInterrupted {
					break
				}
			}
		}
	}
	chain.Stop()
	fmt.Printf("Import done in %v.\n\n", time.Since(start))

	// Output pre-compaction stats mostly to see the import trashing
	showDBStats(db)

	// Print the memory statistics used by the importing
	mem := new(runtime.MemStats)
	runtime.ReadMemStats(mem)

	fmt.Printf("Object memory: %.3f MB current, %.3f MB peak\n", float64(mem.Alloc)/1024/1024, float64(peakMemAlloc.Load())/1024/1024)
	fmt.Printf("System memory: %.3f MB current, %.3f MB peak\n", float64(mem.Sys)/1024/1024, float64(peakMemSys.Load())/1024/1024)
	fmt.Printf("Allocations:   %.3f million\n", float64(mem.Mallocs)/1000000)
	fmt.Printf("GC pause:      %v\n\n", time.Duration(mem.PauseTotalNs))

	if ctx.Bool(utils.NoCompactionFlag.Name) {
		return nil
	}

	// Compact the entire database to more accurately measure disk io and print the stats
	start = time.Now()
	fmt.Println("Compacting entire database...")
	if err := db.Compact(nil, nil); err != nil {
		utils.Fatalf("Compaction failed: %v", err)
	}
	fmt.Printf("Compaction done in %v.\n\n", time.Since(start))

	showDBStats(db)
	return importErr
}

func exportChain(ctx *cli.Context) error {
	if ctx.Args().Len() < 1 {
		utils.Fatalf("This command requires an argument.")
	}

	stack, _ := makeConfigNode(ctx)
	defer stack.Close()

	chain, db := utils.MakeChain(ctx, stack, true, true)
	defer db.Close()
	start := time.Now()

	var err error
	fp := ctx.Args().First()
	if ctx.Args().Len() < 3 {
		err = utils.ExportChain(chain, fp)
	} else {
		// This can be improved to allow for numbers larger than 9223372036854775807
		first, ferr := strconv.ParseInt(ctx.Args().Get(1), 10, 64)
		last, lerr := strconv.ParseInt(ctx.Args().Get(2), 10, 64)
		if ferr != nil || lerr != nil {
			utils.Fatalf("Export error in parsing parameters: block number not an integer\n")
		}
		if first < 0 || last < 0 {
			utils.Fatalf("Export error: block number must be greater than 0\n")
		}
		if head := chain.CurrentSnapBlock(); uint64(last) > head.Number.Uint64() {
			utils.Fatalf("Export error: block number %d larger than head block %d\n", uint64(last), head.Number.Uint64())
		}
		err = utils.ExportAppendChain(chain, fp, uint64(first), uint64(last))
	}

	if err != nil {
		utils.Fatalf("Export error: %v\n", err)
	}
	fmt.Printf("Export done in %v\n", time.Since(start))
	return nil
}

// importPreimages imports preimage data from the specified file.
func importPreimages(ctx *cli.Context) error {
	if ctx.Args().Len() < 1 {
		utils.Fatalf("This command requires an argument.")
	}

	stack, _ := makeConfigNode(ctx)
	defer stack.Close()

	db := utils.MakeChainDatabase(ctx, stack, false)
	defer db.Close()
	start := time.Now()

	if err := utils.ImportPreimages(db, ctx.Args().First()); err != nil {
		utils.Fatalf("Import error: %v\n", err)
	}
	fmt.Printf("Import done in %v\n", time.Since(start))
	return nil
}

// exportPreimages dumps the preimage data to specified json file in streaming way.
func exportPreimages(ctx *cli.Context) error {
	if ctx.Args().Len() < 1 {
		utils.Fatalf("This command requires an argument.")
	}
	stack, _ := makeConfigNode(ctx)
	defer stack.Close()

	db := utils.MakeChainDatabase(ctx, stack, true)
	defer db.Close()
	start := time.Now()

	if err := utils.ExportPreimages(db, ctx.Args().First()); err != nil {
		utils.Fatalf("Export error: %v\n", err)
	}
	fmt.Printf("Export done in %v\n", time.Since(start))
	return nil
}

func parseDumpConfig(ctx *cli.Context, db ethdb.Database) (*state.DumpConfig, common.Hash, error) {
	var header *types.Header
	if ctx.NArg() > 1 {
		return nil, common.Hash{}, fmt.Errorf("expected 1 argument (number or hash), got %d", ctx.NArg())
	}
	if ctx.NArg() == 1 {
		arg := ctx.Args().First()
		if hashish(arg) {
			hash := common.HexToHash(arg)
			if number, ok := rawdb.ReadHeaderNumber(db, hash); ok {
				header = rawdb.ReadHeader(db, hash, number)
			} else {
				return nil, common.Hash{}, fmt.Errorf("block %x not found", hash)
			}
		} else {
			number, err := strconv.ParseUint(arg, 10, 64)
			if err != nil {
				return nil, common.Hash{}, err
			}
			if hash := rawdb.ReadCanonicalHash(db, number); hash != (common.Hash{}) {
				header = rawdb.ReadHeader(db, hash, number)
			} else {
				return nil, common.Hash{}, fmt.Errorf("header for block %d not found", number)
			}
		}
	} else {
		// Use latest
		header = rawdb.ReadHeadHeader(db)
	}
	if header == nil {
		return nil, common.Hash{}, errors.New("no head block found")
	}
	startArg := common.FromHex(ctx.String(utils.StartKeyFlag.Name))
	var start common.Hash
	switch len(startArg) {
	case 0: // common.Hash
	case 32:
		start = common.BytesToHash(startArg)
	case 20:
		start = crypto.Keccak256Hash(startArg)
		log.Info("Converting start-address to hash", "address", common.BytesToAddress(startArg), "hash", start.Hex())
	default:
		return nil, common.Hash{}, fmt.Errorf("invalid start argument: %x. 20 or 32 hex-encoded bytes required", startArg)
	}
	var conf = &state.DumpConfig{
		SkipCode:          ctx.Bool(utils.ExcludeCodeFlag.Name),
		SkipStorage:       ctx.Bool(utils.ExcludeStorageFlag.Name),
		OnlyWithAddresses: !ctx.Bool(utils.IncludeIncompletesFlag.Name),
		Start:             start.Bytes(),
		Max:               ctx.Uint64(utils.DumpLimitFlag.Name),
	}
	log.Info("State dump configured", "block", header.Number, "hash", header.Hash().Hex(),
		"skipcode", conf.SkipCode, "skipstorage", conf.SkipStorage,
		"start", hexutil.Encode(conf.Start), "limit", conf.Max)
	return conf, header.Root, nil
}

func dump(ctx *cli.Context) error {
	stack, _ := makeConfigNode(ctx)
	defer stack.Close()

	db := utils.MakeChainDatabase(ctx, stack, true)
	defer db.Close()

	conf, root, err := parseDumpConfig(ctx, db)
	if err != nil {
		return err
	}
	triedb := utils.MakeTrieDatabase(ctx, db, true, true) // always enable preimage lookup
	defer triedb.Close()

	state, err := state.New(root, state.NewDatabase(triedb, nil))
	if err != nil {
		return err
	}
	if ctx.Bool(utils.IterativeOutputFlag.Name) {
		state.IterativeDump(conf, json.NewEncoder(os.Stdout))
	} else {
		fmt.Println(string(state.Dump(conf)))
	}
	return nil
}

// hashish returns true for strings that look like hashes.
func hashish(x string) bool {
	_, err := strconv.Atoi(x)
	return err != nil
}
