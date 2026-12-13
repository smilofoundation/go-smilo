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

// Package utils contains internal helper functions for go-ethereum commands.
package utils

import (
	"crypto/ecdsa"
	"encoding/json"
	"fmt"
	"github.com/ethereum/go-ethereum/crypto"
	"go-smilo/src/blockchain/smilobft/accounts/abi/bind/backends"
	"go-smilo/src/blockchain/smilobft/consensus/acn"
	zbftacn "go-smilo/src/blockchain/smilobft/consensus/zbft/acn"
	"go-smilo/src/blockchain/smilobft/core/txpool/blobpool"
	"go-smilo/src/blockchain/smilobft/crypto/autcrypto"
	"go-smilo/src/blockchain/smilobft/crypto/blst"
	"go-smilo/src/blockchain/smilobft/crypto/kzg4844"
	ethcatalyst "go-smilo/src/blockchain/smilobft/eth/catalyst"
	"go-smilo/src/blockchain/smilobft/permission"
	"go-smilo/src/blockchain/smilobft/plugin"
	"go-smilo/src/blockchain/smilobft/triedb"
	"go-smilo/src/blockchain/smilobft/triedb/hashdb"
	"go-smilo/src/blockchain/smilobft/triedb/pathdb"
	"io"
	"math"
	"math/big"
	"net"
	"net/url"
	"os"
	"path/filepath"
	godebug "runtime/debug"
	"strconv"
	"strings"

	pcsclite "github.com/gballet/go-libpcsclite"

	"go-smilo/src/blockchain/smilobft/miner"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/metrics"
	"github.com/urfave/cli/v2"

	"time"

	"github.com/ethereum/go-ethereum/common/fdlimit"
	"github.com/ethereum/go-ethereum/metrics/exp"
	"github.com/ethereum/go-ethereum/metrics/influxdb"

	"go-smilo/src/blockchain/smilobft/accounts"
	"go-smilo/src/blockchain/smilobft/accounts/keystore"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/clique"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/txpool/legacypool"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/eth"
	"go-smilo/src/blockchain/smilobft/eth/downloader"
	"go-smilo/src/blockchain/smilobft/eth/ethconfig"
	"go-smilo/src/blockchain/smilobft/eth/filters"
	"go-smilo/src/blockchain/smilobft/eth/gasprice"
	"go-smilo/src/blockchain/smilobft/eth/tracers"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/ethstats"
	"go-smilo/src/blockchain/smilobft/graphql"
	"go-smilo/src/blockchain/smilobft/internal/ethapi"
	"go-smilo/src/blockchain/smilobft/internal/flags"
	"go-smilo/src/blockchain/smilobft/internal/memlimit"
	"go-smilo/src/blockchain/smilobft/les"
	"go-smilo/src/blockchain/smilobft/node"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/p2p/nat"
	"go-smilo/src/blockchain/smilobft/p2p/netutil"
	"go-smilo/src/blockchain/smilobft/params"
	"go-smilo/src/blockchain/smilobft/rpc"
	whisper "go-smilo/src/blockchain/smilobft/whisper/whisperv6"
)

// These are all the command line flags we support.
// If you add to this list, please remember to include the
// flag in the appropriate command definition.
//
// The flags are defined here so their names and help texts
// are the same for all commands.

var (
	// General settings
	InitGenesisFlag = &cli.StringFlag{
		Name: "genesis",
		Usage: "Path to a genesis JSON file to initialise the node with at start, as \"geth init\" does. " +
			"A node which already has a chain only accepts a file with the same genesis block and a compatible configuration",
	}
	DataDirFlag = &flags.DirectoryFlag{
		Name:  "datadir",
		Usage: "Data directory for the databases and keystore",
		Value: flags.DirectoryString(node.DefaultDataDir()),
	}
	AncientFlag = &flags.DirectoryFlag{
		Name:  "datadir.ancient",
		Usage: "Root directory for ancient data (default = inside chaindata)",
	}
	MinFreeDiskSpaceFlag = &cli.IntFlag{
		Name:        "datadir.minfreedisk",
		Usage:       "Minimum free disk space in MB, once reached triggers auto shut down (0 = disabled)",
		DefaultText: "--cache.gc converted to MB",
		Category:    flags.EthCategory,
	}
	KeyStoreDirFlag = &flags.DirectoryFlag{
		Name:  "keystore",
		Usage: "Directory for the keystore (default = inside the datadir)",
	}
	USBFlag = &cli.BoolFlag{
		Name:  "usb",
		Usage: "Enable monitoring and management of USB hardware wallets",
	}
	SmartCardDaemonPathFlag = &cli.StringFlag{
		Name:  "pcscdpath",
		Usage: "Path to the smartcard daemon (pcscd) socket file",
		Value: pcsclite.PCSCDSockName,
	}
	NetworkIdFlag = &cli.Uint64Flag{
		Name:  "networkid",
		Usage: "Network identifier (integer, 20080914=Mainnet, 10=Testnet)",
		Value: ethconfig.Defaults.NetworkId,
	}
	TestnetFlag = &cli.BoolFlag{
		Name:  "testnet",
		Usage: "Smilo Test network: pre-configured BFT+ test network",
	}
	RinkebyFlag = &cli.BoolFlag{
		Name:  "rinkeby",
		Usage: "Rinkeby network: pre-configured proof-of-authority test network",
	}
	GoerliFlag = &cli.BoolFlag{
		Name:  "goerli",
		Usage: "Görli network: pre-configured proof-of-authority test network",
	}
	ClassicFlag = &cli.BoolFlag{
		Name:  "classic",
		Usage: "Ethereum Classic: the main network of proof of work (Etchash), with its rules (see docs/pow.md)",
	}
	MordorFlag = &cli.BoolFlag{
		Name:  "mordor",
		Usage: "Mordor: the test network of Ethereum Classic",
	}
	SportFlag = &cli.BoolFlag{
		Name:  "sport",
		Usage: "Sport network: pre-configured proof-of-authority Smilo mainnet network",
	}
	DeveloperFlag = &cli.BoolFlag{
		Name:  "dev",
		Usage: "Ephemeral proof-of-authority network with a pre-funded developer account, mining enabled",
	}
	DeveloperPeriodFlag = &cli.IntFlag{
		Name:  "dev.period",
		Usage: "Block period to use in developer mode (0 = mine only if transaction pending)",
	}
	DeveloperGasLimitFlag = &cli.Uint64Flag{
		Name:  "dev.gaslimit",
		Usage: "Initial block gas limit",
		Value: 11500000,
	}
	IdentityFlag = &cli.StringFlag{
		Name:  "identity",
		Usage: "Custom node name",
	}
	DocRootFlag = &flags.DirectoryFlag{
		Name:  "docroot",
		Usage: "Document Root for HTTPClient file scheme",
		Value: flags.DirectoryString(flags.HomeDir()),
	}
	ExitWhenSyncedFlag = &cli.BoolFlag{
		Name:  "exitwhensynced",
		Usage: "Exits after block synchronisation completes",
	}
	IterativeOutputFlag = &cli.BoolFlag{
		Name:  "iterative",
		Usage: "Print streaming JSON iteratively, delimited by newlines",
		Value: true,
	}
	ExcludeStorageFlag = &cli.BoolFlag{
		Name:  "nostorage",
		Usage: "Exclude storage entries (save db lookups)",
	}
	IncludeIncompletesFlag = &cli.BoolFlag{
		Name:  "incompletes",
		Usage: "Include accounts for which we don't have the address (missing preimage)",
	}
	ExcludeCodeFlag = &cli.BoolFlag{
		Name:  "nocode",
		Usage: "Exclude contract code (save db lookups)",
	}
	StartKeyFlag = &cli.StringFlag{
		Name:  "start",
		Usage: "Start position. Either a hash or address",
		Value: "0x0000000000000000000000000000000000000000000000000000000000000000",
	}
	DumpLimitFlag = &cli.Uint64Flag{
		Name:  "limit",
		Usage: "Max number of elements (0 = no limit)",
		Value: 0,
	}
	AccountFlag = &cli.StringFlag{
		Name:  "account",
		Usage: "Specifies the account address or hash to traverse a single storage trie",
	}

	defaultSyncMode = ethconfig.Defaults.SyncMode
	SnapshotFlag    = &cli.BoolFlag{
		Value: true,
		Name:  "snapshot",
		Usage: `Enables snapshot-database mode (default = enable)`,
	}
	LightKDFFlag = &cli.BoolFlag{
		Name:  "lightkdf",
		Usage: "Reduce key-derivation RAM & CPU usage at some expense of KDF strength",
	}
	EthRequiredBlocksFlag = &cli.StringFlag{
		Name:  "eth.requiredblocks",
		Usage: "Comma separated block number-to-hash mappings to require for peering (<number>=<hash>)",
	}
	LegacyWhitelistFlag = &cli.StringFlag{
		Name:  "whitelist",
		Usage: "Comma separated block number-to-hash mappings to enforce (<number>=<hash>) (deprecated in favor of --eth.requiredblocks)",
	}
	BloomFilterSizeFlag = &cli.Uint64Flag{
		Name:  "bloomfilter.size",
		Usage: "Megabytes of memory allocated to bloom-filter for pruning",
		Value: 2048,
	}
	OverrideLondonFlag = &cli.Uint64Flag{
		Name:  "override.london",
		Usage: "Manually specify London fork-block, overriding the bundled setting",
	}
	OverrideCancun = &cli.Uint64Flag{
		Name:     "override.cancun",
		Usage:    "Manually specify the Cancun fork timestamp, overriding the bundled setting",
		Category: flags.EthCategory,
	}
	OverridePrague = &cli.Uint64Flag{
		Name:     "override.prague",
		Usage:    "Manually specify the Prague fork timestamp, overriding the bundled setting",
		Category: flags.EthCategory,
	}
	OverrideGenesisFlag = &cli.StringFlag{
		Name:     "override.genesis",
		Usage:    "Load genesis block and configuration from file at this path",
		Category: flags.EthCategory,
	}
	SyncModeFlag = &flags.TextMarshalerFlag{
		Name:     "syncmode",
		Usage:    `Blockchain sync mode ("snap", "full" or "light"; "fast" is an alias of "snap")`,
		Value:    &defaultSyncMode,
		Category: flags.StateCategory,
	}
	GCModeFlag = &cli.StringFlag{
		Name:     "gcmode",
		Usage:    `Blockchain garbage collection mode, only relevant in state.scheme=hash ("full", "archive")`,
		Value:    "full",
		Category: flags.StateCategory,
	}
	StateSchemeFlag = &cli.StringFlag{
		Name:     "state.scheme",
		Usage:    "Scheme to use for storing ethereum state ('hash' or 'path')",
		Category: flags.StateCategory,
	}
	StateHistoryFlag = &cli.Uint64Flag{
		Name:     "history.state",
		Usage:    "Number of recent blocks to retain state history for, only relevant in state.scheme=path (default = 90,000 blocks, 0 = entire chain)",
		Value:    ethconfig.Defaults.StateHistory,
		Category: flags.StateCategory,
	}
	TransactionHistoryFlag = &cli.Uint64Flag{
		Name:     "history.transactions",
		Usage:    "Number of recent blocks to maintain transactions index for (default = about one year, entire chain for archive nodes, 0 = entire chain)",
		Value:    ethconfig.Defaults.TransactionHistory,
		Category: flags.StateCategory,
	}
	// Light server and client settings
	LightServeFlag = &cli.IntFlag{
		Name:  "light.serve",
		Usage: "Maximum percentage of time allowed for serving LES requests (multi-threaded processing allows values over 100)",
		Value: ethconfig.Defaults.LightServ,
	}
	LightIngressFlag = &cli.IntFlag{
		Name:  "light.ingress",
		Usage: "Incoming bandwidth limit for serving light clients (kilobytes/sec, 0 = unlimited)",
		Value: ethconfig.Defaults.LightIngress,
	}
	LightEgressFlag = &cli.IntFlag{
		Name:  "light.egress",
		Usage: "Outgoing bandwidth limit for serving light clients (kilobytes/sec, 0 = unlimited)",
		Value: ethconfig.Defaults.LightEgress,
	}
	LightMaxPeersFlag = &cli.IntFlag{
		Name:  "light.maxpeers",
		Usage: "Maximum number of light clients to serve, or light servers to attach to",
		Value: ethconfig.Defaults.LightPeers,
	}
	UltraLightServersFlag = &cli.StringFlag{
		Name:  "ulc.servers",
		Usage: "List of trusted ultra-light servers",
		Value: strings.Join(ethconfig.Defaults.UltraLightServers, ","),
	}
	UltraLightFractionFlag = &cli.IntFlag{
		Name:  "ulc.fraction",
		Usage: "Minimum % of trusted ultra-light servers required to announce a new head",
		Value: ethconfig.Defaults.UltraLightFraction,
	}
	UltraLightOnlyAnnounceFlag = &cli.BoolFlag{
		Name:  "ulc.onlyannounce",
		Usage: "Ultra light server sends announcements only",
	}
	// Ethash settings
	EthashCacheDirFlag = &flags.DirectoryFlag{
		Name:  "ethash.cachedir",
		Usage: "Has no effect: go-smilo has no proof of work (deprecated)",
	}
	EthashCachesInMemoryFlag = &cli.IntFlag{
		Name:  "ethash.cachesinmem",
		Usage: "Has no effect: go-smilo has no proof of work (deprecated)",
		Value: ethconfig.Defaults.Ethash.CachesInMem,
	}
	EthashCachesOnDiskFlag = &cli.IntFlag{
		Name:  "ethash.cachesondisk",
		Usage: "Has no effect: go-smilo has no proof of work (deprecated)",
		Value: ethconfig.Defaults.Ethash.CachesOnDisk,
	}
	EthashCachesLockMmapFlag = &cli.BoolFlag{
		Name:  "ethash.cacheslockmmap",
		Usage: "Has no effect: go-smilo has no proof of work (deprecated)",
	}
	EthashDatasetDirFlag = &flags.DirectoryFlag{
		Name:  "ethash.dagdir",
		Usage: "Has no effect: go-smilo has no proof of work (deprecated)",
		Value: flags.DirectoryString(ethconfig.Defaults.Ethash.DatasetDir),
	}
	EthashDatasetsInMemoryFlag = &cli.IntFlag{
		Name:  "ethash.dagsinmem",
		Usage: "Has no effect: go-smilo has no proof of work (deprecated)",
		Value: ethconfig.Defaults.Ethash.DatasetsInMem,
	}
	EthashDatasetsOnDiskFlag = &cli.IntFlag{
		Name:  "ethash.dagsondisk",
		Usage: "Has no effect: go-smilo has no proof of work (deprecated)",
		Value: ethconfig.Defaults.Ethash.DatasetsOnDisk,
	}
	EthashDatasetsLockMmapFlag = &cli.BoolFlag{
		Name:  "ethash.dagslockmmap",
		Usage: "Has no effect: go-smilo has no proof of work (deprecated)",
	}

	// Transaction pool settings
	TxPoolLocalsFlag = &cli.StringFlag{
		Name:  "txpool.locals",
		Usage: "Comma separated accounts to treat as locals (no flush, priority inclusion)",
	}
	TxPoolNoLocalsFlag = &cli.BoolFlag{
		Name:  "txpool.nolocals",
		Usage: "Disables price exemptions for locally submitted transactions",
	}
	TxPoolJournalFlag = &cli.StringFlag{
		Name:  "txpool.journal",
		Usage: "Disk journal for local transaction to survive node restarts",
		Value: legacypool.DefaultConfig.Journal,
	}
	TxPoolBlacklistFlag = &cli.StringFlag{
		Name:  "txpool.blacklist",
		Usage: "Disk file for local addresses that are blacklisted by the node",
	}
	TxPoolRejournalFlag = &cli.DurationFlag{
		Name:  "txpool.rejournal",
		Usage: "Time interval to regenerate the local transaction journal",
		Value: legacypool.DefaultConfig.Rejournal,
	}
	TxPoolPriceLimitFlag = &cli.Uint64Flag{
		Name:  "txpool.pricelimit",
		Usage: "Minimum gas price limit to enforce for acceptance into the pool",
		Value: ethconfig.Defaults.TxPool.PriceLimit,
	}
	TxPoolPriceBumpFlag = &cli.Uint64Flag{
		Name:  "txpool.pricebump",
		Usage: "Price bump percentage to replace an already existing transaction",
		Value: ethconfig.Defaults.TxPool.PriceBump,
	}
	TxPoolAccountSlotsFlag = &cli.Uint64Flag{
		Name:  "txpool.accountslots",
		Usage: "Minimum number of executable transaction slots guaranteed per account",
		Value: ethconfig.Defaults.TxPool.AccountSlots,
	}
	TxPoolGlobalSlotsFlag = &cli.Uint64Flag{
		Name:  "txpool.globalslots",
		Usage: "Maximum number of executable transaction slots for all accounts",
		Value: ethconfig.Defaults.TxPool.GlobalSlots,
	}
	TxPoolAccountQueueFlag = &cli.Uint64Flag{
		Name:  "txpool.accountqueue",
		Usage: "Maximum number of non-executable transaction slots permitted per account",
		Value: ethconfig.Defaults.TxPool.AccountQueue,
	}
	TxPoolGlobalQueueFlag = &cli.Uint64Flag{
		Name:  "txpool.globalqueue",
		Usage: "Maximum number of non-executable transaction slots for all accounts",
		Value: ethconfig.Defaults.TxPool.GlobalQueue,
	}
	TxPoolLifetimeFlag = &cli.DurationFlag{
		Name:  "txpool.lifetime",
		Usage: "Maximum amount of time non-executable transaction are queued",
		Value: ethconfig.Defaults.TxPool.Lifetime,
	}
	// Blob transaction pool settings
	BlobPoolDataDirFlag = &cli.StringFlag{
		Name:     "blobpool.datadir",
		Usage:    "Data directory to store blob transactions in",
		Value:    ethconfig.Defaults.BlobPool.Datadir,
		Category: flags.BlobPoolCategory,
	}
	BlobPoolDataCapFlag = &cli.Uint64Flag{
		Name:     "blobpool.datacap",
		Usage:    "Disk space to allocate for pending blob transactions (soft limit)",
		Value:    ethconfig.Defaults.BlobPool.Datacap,
		Category: flags.BlobPoolCategory,
	}
	BlobPoolPriceBumpFlag = &cli.Uint64Flag{
		Name:     "blobpool.pricebump",
		Usage:    "Price bump percentage to replace an already existing blob transaction",
		Value:    ethconfig.Defaults.BlobPool.PriceBump,
		Category: flags.BlobPoolCategory,
	}
	// Performance tuning settings
	CacheFlag = &cli.IntFlag{
		Name:  "cache",
		Usage: "Megabytes of memory allocated to internal caching (default = 4096 mainnet full node, 128 light mode)",
		Value: 1024,
	}
	CacheDatabaseFlag = &cli.IntFlag{
		Name:  "cache.database",
		Usage: "Percentage of cache memory allowance to use for database io",
		Value: 50,
	}
	CacheTrieFlag = &cli.IntFlag{
		Name:  "cache.trie",
		Usage: "Percentage of cache memory allowance to use for trie caching (default = 15% full mode, 30% archive mode)",
		Value: 15,
	}
	CacheGCFlag = &cli.IntFlag{
		Name:  "cache.gc",
		Usage: "Percentage of cache memory allowance to use for trie pruning (default = 25% full mode, 0% archive mode)",
		Value: 25,
	}
	CacheSnapshotFlag = &cli.IntFlag{
		Name:  "cache.snapshot",
		Usage: "Percentage of cache memory allowance to use for snapshot caching (default = 10% full mode, 20% archive mode)",
		Value: 10,
	}
	CacheNoPrefetchFlag = &cli.BoolFlag{
		Name:  "cache.noprefetch",
		Usage: "Disable heuristic state prefetch during block import (less CPU and disk IO, more time waiting for data)",
	}
	CachePreimagesFlag = &cli.BoolFlag{
		Name:  "cache.preimages",
		Usage: "Enable recording the SHA3/keccak preimages of trie keys",
	}
	CacheLogSizeFlag = &cli.IntFlag{
		Name:  "cache.blocklogs",
		Usage: "Size (in number of blocks) of the log cache for filtering",
		Value: ethconfig.Defaults.FilterLogCacheSize,
	}
	FDLimitFlag = &cli.IntFlag{
		Name:        "fdlimit",
		Usage:       "Raise the open file descriptor resource limit",
		DefaultText: "system fd limit",
		Category:    flags.PerfCategory,
	}
	MemoryLimitFlag = &cli.IntFlag{
		Name:        "memorylimit",
		Usage:       "Soft memory limit for the Go runtime in megabytes",
		DefaultText: "no limit",
		Category:    flags.PerfCategory,
	}
	GOGCFlag = &cli.IntFlag{
		Name:     "gogc",
		Usage:    "Go garbage collection target percentage (default = derived from --cache, negative disables)",
		Category: flags.PerfCategory,
	}
	CryptoKZGFlag = &cli.StringFlag{
		Name:     "crypto.kzg",
		Usage:    "KZG library implementation to use; gokzg (the only one go-smilo builds) or ckzg (not available)",
		Value:    "gokzg",
		Category: flags.PerfCategory,
	}
	CryptoKZGLazyFlag = &cli.BoolFlag{
		Name:     "crypto.kzg.lazy",
		Usage:    "Initialize the KZG library on first use instead of at startup (speeds up test nodes without blobs)",
		Category: flags.PerfCategory,
	}

	// Miner settings
	MiningEnabledFlag = &cli.BoolFlag{
		Name:  "mine",
		Usage: "Enable mining. Will bypass the chain sync check.",
	}
	MinerThreadsFlag = &cli.IntFlag{
		Name:  "miner.threads",
		Usage: "Number of CPU threads to use for mining",
		Value: 0,
	}
	MinerNotifyFlag = &cli.StringFlag{
		Name:  "miner.notify",
		Usage: "Comma separated HTTP URL list to notify of new work packages",
	}
	MinerGasTargetFlag = &cli.Uint64Flag{
		Name:  "miner.gastarget",
		Usage: "Target gas floor for mined blocks",
		Value: ethconfig.Defaults.Miner.GasFloor,
	}
	MinerGasLimitFlag = &cli.Uint64Flag{
		Name:  "miner.gaslimit",
		Usage: "Target gas ceiling for mined blocks",
		Value: ethconfig.Defaults.Miner.GasCeil,
	}
	MinerGasPriceFlag = &flags.BigFlag{
		Name:  "miner.gasprice",
		Usage: "Minimum gas price for mining a transaction",
		Value: ethconfig.Defaults.Miner.GasPrice,
	}
	MinerEtherbaseFlag = &cli.StringFlag{
		Name:  "miner.etherbase",
		Usage: "Public address for block mining rewards (default = first account)",
		Value: "0",
	}
	MinerExtraDataFlag = &cli.StringFlag{
		Name:  "miner.extradata",
		Usage: "Block extra data set by the miner (default = client version)",
	}
	MinerRecommitIntervalFlag = &cli.DurationFlag{
		Name:  "miner.recommit",
		Usage: "Time interval to recreate the block being mined",
		Value: ethconfig.Defaults.Miner.Recommit,
	}
	MinerMaxBlobsFlag = &cli.IntFlag{
		Name:     "miner.maxblobs",
		Usage:    "Maximum number of blobs per block (falls back to protocol maximum if unset)",
		Category: flags.MinerCategory,
	}
	MinerNoVerifyFlag = &cli.BoolFlag{
		Name:  "miner.noverify",
		Usage: "Disable remote sealing verification",
	}

	// Account settings
	UnlockedAccountFlag = &cli.StringFlag{
		Name:  "unlock",
		Usage: "Comma separated list of accounts to unlock",
		Value: "",
	}
	PasswordFileFlag = &cli.PathFlag{
		Name:      "password",
		Usage:     "Password file to use for non-interactive password input",
		TakesFile: true,
	}
	ExternalSignerFlag = &cli.StringFlag{
		Name:  "signer",
		Usage: "External signer (url or path to ipc file)",
		Value: "",
	}
	InsecureUnlockAllowedFlag = &cli.BoolFlag{
		Name:  "allow-insecure-unlock",
		Usage: "Allow insecure account unlocking when account-related RPCs are exposed by http",
	}

	// EVM settings
	VMEnableDebugFlag = &cli.BoolFlag{
		Name:  "vmdebug",
		Usage: "Record information useful for VM and contract debugging",
	}
	VMTraceFlag = &cli.StringFlag{
		Name:     "vmtrace",
		Usage:    "Name of tracer which should record internal VM operations (costly)",
		Category: flags.VMCategory,
	}
	VMTraceJsonConfigFlag = &cli.StringFlag{
		Name:     "vmtrace.jsonconfig",
		Usage:    "Tracer configuration (JSON)",
		Value:    "{}",
		Category: flags.VMCategory,
	}
	// API options.
	RPCGlobalGasCapFlag = &cli.Uint64Flag{
		Name:  "rpc.gascap",
		Usage: "Sets a cap on gas that can be used in eth_call/estimateGas (0=infinite)",
		Value: ethconfig.Defaults.RPCGasCap,
	}
	RPCGlobalEVMTimeoutFlag = &cli.DurationFlag{
		Name:  "rpc.evmtimeout",
		Usage: "Sets a timeout used for eth_call (0=infinite)",
		Value: ethconfig.Defaults.RPCEVMTimeout,
	}
	RPCGlobalTxFeeCapFlag = &cli.Float64Flag{
		Name:  "rpc.txfeecap",
		Usage: "Sets a cap on transaction fee (in ether) that can be sent via the RPC APIs (0 = no cap)",
		Value: ethconfig.Defaults.RPCTxFeeCap,
	}
	RPCGlobalLogQueryLimit = &cli.IntFlag{
		Name:  "rpc.logquerylimit",
		Usage: "Maximum number of alternative addresses or topics allowed per search position in eth_getLogs filter criteria (0 = no cap)",
		Value: ethconfig.Defaults.LogQueryLimit,
	}
	RPCTxSyncDefaultTimeoutFlag = &cli.DurationFlag{
		Name:     "rpc.txsync.defaulttimeout",
		Usage:    "Default timeout for eth_sendRawTransactionSync (e.g. 2s, 500ms)",
		Value:    ethconfig.Defaults.TxSyncDefaultTimeout,
		Category: flags.APICategory,
	}
	RPCTxSyncMaxTimeoutFlag = &cli.DurationFlag{
		Name:     "rpc.txsync.maxtimeout",
		Usage:    "Maximum allowed timeout for eth_sendRawTransactionSync (e.g. 5m)",
		Value:    ethconfig.Defaults.TxSyncMaxTimeout,
		Category: flags.APICategory,
	}
	RPCGlobalRangeLimitFlag = &cli.Uint64Flag{
		Name:     "rpc.rangelimit",
		Usage:    "Maximum block range (end - begin) allowed for range queries (0 = unlimited)",
		Value:    ethconfig.Defaults.RangeLimit,
		Category: flags.APICategory,
	}
	EngineMaxReorgDepthFlag = &cli.Uint64Flag{
		Name:     "engine.maxreorgdepth",
		Usage:    "Maximum depth the chain head can be rewound to a canonical ancestor via engine forkchoiceUpdated (0 = no limit)",
		Value:    ethconfig.Defaults.EngineMaxReorgDepth,
		Category: flags.APICategory,
	}
	// Authenticated RPC HTTP settings
	// Logging and debug settings
	EthStatsURLFlag = &cli.StringFlag{
		Name:  "ethstats",
		Usage: "Reporting URL of a ethstats service (nodename:secret@host:port)",
	}
	FakePoWFlag = &cli.BoolFlag{
		Name:  "fakepow",
		Usage: "Has no effect: blocks are imported without a check of their proof of work (deprecated)",
	}
	NoCompactionFlag = &cli.BoolFlag{
		Name:  "nocompaction",
		Usage: "Disables db compaction after import",
	}
	CollectWitnessFlag = &cli.BoolFlag{
		Name:     "collectwitness",
		Usage:    "Enable state witness generation during block execution. Work in progress flag, don't use.",
		Category: flags.MiscCategory,
	}

	IgnoreLegacyReceiptsFlag = &cli.BoolFlag{
		Name:  "ignore-legacy-receipts",
		Usage: "Geth will start up even if there are legacy receipts in freezer",
	}

	// RPC settings
	IPCDisabledFlag = &cli.BoolFlag{
		Name:  "ipcdisable",
		Usage: "Disable the IPC-RPC server",
	}
	IPCPathFlag = &flags.DirectoryFlag{
		Name:  "ipcpath",
		Usage: "Filename for IPC socket/pipe within the datadir (explicit paths escape it)",
	}
	HTTPEnabledFlag = &cli.BoolFlag{
		Name:  "http",
		Usage: "Enable the HTTP-RPC server",
	}
	HTTPListenAddrFlag = &cli.StringFlag{
		Name:  "http.addr",
		Usage: "HTTP-RPC server listening interface",
		Value: node.DefaultHTTPHost,
	}
	HTTPPortFlag = &cli.IntFlag{
		Name:  "http.port",
		Usage: "HTTP-RPC server listening port",
		Value: node.DefaultHTTPPort,
	}
	HTTPCORSDomainFlag = &cli.StringFlag{
		Name:  "http.corsdomain",
		Usage: "Comma separated list of domains from which to accept cross origin requests (browser enforced)",
		Value: "",
	}
	HTTPVirtualHostsFlag = &cli.StringFlag{
		Name:  "http.vhosts",
		Usage: "Comma separated list of virtual hostnames from which to accept requests (server enforced). Accepts '*' wildcard.",
		Value: strings.Join(node.DefaultConfig.HTTPVirtualHosts, ","),
	}
	HTTPApiFlag = &cli.StringFlag{
		Name:  "http.api",
		Usage: "API's offered over the HTTP-RPC interface",
		Value: "",
	}
	HTTPPathPrefixFlag = &cli.StringFlag{
		Name:  "http.rpcprefix",
		Usage: "HTTP path path prefix on which JSON-RPC is served. Use '/' to serve on all paths.",
		Value: "",
	}
	AuthListenFlag = &cli.StringFlag{
		Name:  "authrpc.addr",
		Usage: "Listening address for authenticated APIs",
		Value: node.DefaultConfig.AuthAddr,
	}
	AuthPortFlag = &cli.IntFlag{
		Name:  "authrpc.port",
		Usage: "Listening port for authenticated APIs",
		Value: node.DefaultConfig.AuthPort,
	}
	AuthVirtualHostsFlag = &cli.StringFlag{
		Name:  "authrpc.vhosts",
		Usage: "Comma separated list of virtual hostnames from which to accept requests (server enforced). Accepts '*' wildcard.",
		Value: strings.Join(node.DefaultConfig.AuthVirtualHosts, ","),
	}
	JWTSecretFlag = &flags.DirectoryFlag{
		Name:  "authrpc.jwtsecret",
		Usage: "Path to a JWT secret to use for authenticated RPC endpoints",
	}
	GraphQLEnabledFlag = &cli.BoolFlag{
		Name:  "graphql",
		Usage: "Enable GraphQL on the HTTP-RPC server. Note that GraphQL can only be started if an HTTP server is started as well.",
	}
	GraphQLCORSDomainFlag = &cli.StringFlag{
		Name:  "graphql.corsdomain",
		Usage: "Comma separated list of domains from which to accept cross origin requests (browser enforced)",
		Value: "",
	}
	GraphQLVirtualHostsFlag = &cli.StringFlag{
		Name:  "graphql.vhosts",
		Usage: "Comma separated list of virtual hostnames from which to accept requests (server enforced). Accepts '*' wildcard.",
		Value: strings.Join(node.DefaultConfig.GraphQLVirtualHosts, ","),
	}
	WSEnabledFlag = &cli.BoolFlag{
		Name:  "ws",
		Usage: "Enable the WS-RPC server",
	}
	WSListenAddrFlag = &cli.StringFlag{
		Name:  "ws.addr",
		Usage: "WS-RPC server listening interface",
		Value: node.DefaultWSHost,
	}
	WSPortFlag = &cli.IntFlag{
		Name:  "ws.port",
		Usage: "WS-RPC server listening port",
		Value: node.DefaultWSPort,
	}
	WSApiFlag = &cli.StringFlag{
		Name:  "ws.api",
		Usage: "API's offered over the WS-RPC interface",
		Value: "",
	}
	WSAllowedOriginsFlag = &cli.StringFlag{
		Name:  "ws.origins",
		Usage: "Origins from which to accept websockets requests",
		Value: "",
	}
	WSPathPrefixFlag = &cli.StringFlag{
		Name:  "ws.rpcprefix",
		Usage: "HTTP path prefix on which JSON-RPC is served. Use '/' to serve on all paths.",
		Value: "",
	}
	ExecFlag = &cli.StringFlag{
		Name:  "exec",
		Usage: "Execute JavaScript statement",
	}
	PreloadJSFlag = &cli.StringFlag{
		Name:  "preload",
		Usage: "Comma separated list of JavaScript files to preload into the console",
	}
	AllowUnprotectedTxs = &cli.BoolFlag{
		Name:  "rpc.allow-unprotected-txs",
		Usage: "Allow for unprotected (non EIP155 signed) transactions to be submitted via RPC",
	}
	BatchRequestLimit = &cli.IntFlag{
		Name:  "rpc.batch-request-limit",
		Usage: "Maximum number of requests in a batch",
		Value: node.DefaultConfig.BatchRequestLimit,
	}
	BatchResponseMaxSize = &cli.IntFlag{
		Name:  "rpc.batch-response-max-size",
		Usage: "Maximum number of bytes returned from a batched call",
		Value: node.DefaultConfig.BatchResponseMaxSize,
	}
	HTTPBodyLimitFlag = &cli.IntFlag{
		Name:     "rpc.http-body-limit",
		Usage:    "Maximum size (in megabytes) of an HTTP request body",
		Value:    node.DefaultConfig.HTTPBodyLimit / (1024 * 1024),
		Category: flags.APICategory,
	}

	NoGossip = &cli.BoolFlag{
		Name:  "nogossip",
		Usage: "DEPRECATED, no effect since Autonity 1.1.1 (the consensus messages are routed by the clusters of the committee)",
	}
	//Consensus Network settings
	ConsensusListenPortFlag = &cli.IntFlag{
		Name:  "consensus.port",
		Usage: "Network listening port for consensus channel",
		Value: node.DefaultATCPortInt,
	}
	ConsensusNATFlag = &cli.StringFlag{
		Name:  "consensus.nat",
		Usage: "NAT port mapping mechanism for consensus channel (any|none|upnp|pmp|extip:<IP>)",
		Value: "any",
	}
	// Network Settings
	MaxPeersFlag = &cli.IntFlag{
		Name:  "maxpeers",
		Usage: "Maximum number of network peers (network disabled if set to 0)",
		Value: node.DefaultConfig.P2P.MaxPeers,
	}
	MaxPendingPeersFlag = &cli.IntFlag{
		Name:  "maxpendpeers",
		Usage: "Maximum number of pending connection attempts (defaults used if set to 0)",
		Value: node.DefaultConfig.P2P.MaxPendingPeers,
	}
	ListenPortFlag = &cli.IntFlag{
		Name:  "port",
		Usage: "Network listening port for execution channel",
		Value: node.DefaultETHPortInt,
	}
	DiscoveryPortFlag = &cli.IntFlag{
		Name:  "discovery.port",
		Usage: "Use a custom UDP port for P2P discovery",
		Value: 30303,
	}
	NATFlag = &cli.StringFlag{
		Name:  "nat",
		Usage: "NAT port mapping mechanism for execution channel (any|none|upnp|pmp|extip:<IP>)",
		Value: "any",
	}
	BootnodesFlag = &cli.StringFlag{
		Name:  "bootnodes",
		Usage: "Comma separated enode URLs for P2P discovery bootstrap",
		Value: "",
	}
	// The node key of the earlier releases. A chain of Sport, SportDAO or Istanbul has no consensus key; a node of
	// a Tendermint chain uses the keys file (--autonitykeys), which has both keys.
	NodeKeyFileFlag = &cli.StringFlag{
		Name:  "nodekey",
		Usage: "P2P node key file (the node key only: a Tendermint node takes both keys from --autonitykeys)",
	}
	ZBFTSealKeyFlag = &cli.StringFlag{
		Name:  "zbft.sealkey",
		Usage: "ZBFT: file of the seal key of the term key of this node (the member of the committee is this key; default: the node key)",
	}
	ZBFTKeysFlag = &cli.StringFlag{
		Name:  "zbft.keys",
		Usage: `ZBFT: file with the term keys of this node: a JSON list of {"term": n, "seal": "<hex of the seal key>", "bls": "<hex of the BLS key>"}`,
	}
	ZBFTPayoutFlag = &cli.StringFlag{
		Name:  "zbft.payout",
		Usage: "ZBFT: the staker which gets the fees of the blocks this node proposes (a chain with terms; default: the address of the seal key)",
	}
	NodeKeyHexFlag = &cli.StringFlag{
		Name:  "nodekeyhex",
		Usage: "P2P node key as hex (for testing)",
	}
	AutonityKeysFileFlag = &cli.StringFlag{
		Name:  "autonitykeys",
		Usage: "Autonity keys file generated by sub command genAutonityKeys",
	}
	OracleKeyFileFlag = &cli.StringFlag{
		Name:  "oraclekey",
		Usage: "oracle account key file",
	}
	OracleKeyHexFlag = &cli.StringFlag{
		Name:  "oraclekeyhex",
		Usage: "oracle account key as hex (for testing)",
	}
	AutonityKeysHexFlag = &cli.StringFlag{
		Name:  "autonitykeyshex",
		Usage: "Autonity keys as hex (for testing)",
	}
	NoDiscoverFlag = &cli.BoolFlag{
		Name:  "nodiscover",
		Usage: "Disables the peer discovery mechanism (manual peer addition)",
	}
	DiscoveryV4Flag = &cli.BoolFlag{
		Name:    "discovery.v4",
		Aliases: []string{"discv4"},
		Usage:   "Enables the V4 discovery mechanism",
		Value:   node.DefaultConfig.P2P.DiscoveryV4,
	}
	DiscoveryV5Flag = &cli.BoolFlag{
		Name:    "discovery.v5",
		Aliases: []string{"discv5", "v5disc"},
		Usage:   "Enables the experimental RLPx V5 (Topic Discovery) mechanism",
	}
	NetrestrictFlag = &cli.StringFlag{
		Name:  "netrestrict",
		Usage: "Restricts network communication to the given IP networks (CIDR masks)",
	}
	DNSDiscoveryFlag = &cli.StringFlag{
		Name:  "discovery.dns",
		Usage: "Sets DNS discovery entry points (use \"\" to disable DNS)",
	}

	// ATM the url is left to the user and deployment to
	JSpathFlag = &flags.DirectoryFlag{
		Name:  "jspath",
		Usage: "JavaScript root path for `loadScript`",
		Value: flags.DirectoryString("."),
	}

	// Gas price oracle settings
	GpoBlocksFlag = &cli.IntFlag{
		Name:  "gpo.blocks",
		Usage: "Number of recent blocks to check for gas prices",
		Value: ethconfig.Defaults.GPO.Blocks,
	}
	GpoPercentileFlag = &cli.IntFlag{
		Name:  "gpo.percentile",
		Usage: "Suggested gas price is the given percentile of a set of recent transaction gas prices",
		Value: ethconfig.Defaults.GPO.Percentile,
	}
	GpoMaxGasPriceFlag = &cli.Int64Flag{
		Name:  "gpo.maxprice",
		Usage: "Maximum transaction priority fee (or gasprice before London fork) to be recommended by gpo",
		Value: ethconfig.Defaults.GPO.MaxPrice.Int64(),
	}
	GpoIgnoreGasPriceFlag = &cli.Int64Flag{
		Name:  "gpo.ignoreprice",
		Usage: "Gas price below which gpo will ignore transactions",
		Value: gasprice.DefaultIgnorePrice.Int64(),
	}
	WhisperEnabledFlag = &cli.BoolFlag{
		Name:  "shh",
		Usage: "Enable Whisper",
	}
	WhisperMaxMessageSizeFlag = &cli.IntFlag{
		Name:  "shh.maxmessagesize",
		Usage: "Max message size accepted",
		Value: int(whisper.DefaultMaxMessageSize),
	}
	WhisperMinPOWFlag = &cli.Float64Flag{
		Name:  "shh.pow",
		Usage: "Minimum POW accepted",
		Value: whisper.DefaultMinimumPoW,
	}
	WhisperRestrictConnectionBetweenLightClientsFlag = &cli.BoolFlag{
		Name:  "shh.restrict-light",
		Usage: "Restrict connection between two whisper light clients",
	}

	// Metrics flags
	MetricsEnabledFlag = &cli.BoolFlag{
		Name:  "metrics",
		Usage: "Enable metrics collection and reporting",
	}
	MetricsEnabledExpensiveFlag = &cli.BoolFlag{
		Name:  "metrics.expensive",
		Usage: "Enable expensive metrics collection and reporting",
	}

	// MetricsHTTPFlag defines the endpoint for a stand-alone metrics HTTP endpoint.
	// Since the pprof service enables sensitive/vulnerable behavior, this allows a user
	// to enable a public-OK metrics endpoint without having to worry about ALSO exposing
	// other profiling behavior or information.
	MetricsHTTPFlag = &cli.StringFlag{
		Name:  "metrics.addr",
		Usage: "Enable stand-alone metrics HTTP server listening interface",
		Value: metrics.DefaultConfig.HTTP,
	}
	MetricsPortFlag = &cli.IntFlag{
		Name:  "metrics.port",
		Usage: "Metrics HTTP server listening port",
		Value: metrics.DefaultConfig.Port,
	}
	MetricsEnableInfluxDBFlag = &cli.BoolFlag{
		Name:  "metrics.influxdb",
		Usage: "Enable metrics export/push to an external InfluxDB database",
	}
	MetricsInfluxDBEndpointFlag = &cli.StringFlag{
		Name:  "metrics.influxdb.endpoint",
		Usage: "InfluxDB API endpoint to report metrics to",
		Value: metrics.DefaultConfig.InfluxDBEndpoint,
	}
	MetricsInfluxDBDatabaseFlag = &cli.StringFlag{
		Name:  "metrics.influxdb.database",
		Usage: "InfluxDB database name to push reported metrics to",
		Value: metrics.DefaultConfig.InfluxDBDatabase,
	}
	MetricsInfluxDBUsernameFlag = &cli.StringFlag{
		Name:  "metrics.influxdb.username",
		Usage: "Username to authorize access to the database",
		Value: metrics.DefaultConfig.InfluxDBUsername,
	}
	MetricsInfluxDBPasswordFlag = &cli.StringFlag{
		Name:  "metrics.influxdb.password",
		Usage: "Password to authorize access to the database",
		Value: metrics.DefaultConfig.InfluxDBPassword,
	}
	// Tags are part of every measurement sent to InfluxDB. Queries on tags are faster in InfluxDB.
	// For example `host` tag could be used so that we can group all nodes and average a measurement
	// across all of them, but also so that we can select a specific node and inspect its measurements.
	// https://docs.influxdata.com/influxdb/v1.4/concepts/key_concepts/#tag-key
	MetricsInfluxDBTagsFlag = &cli.StringFlag{
		Name:  "metrics.influxdb.tags",
		Usage: "Comma-separated InfluxDB tags (key/values) attached to all measurements",
		Value: metrics.DefaultConfig.InfluxDBTags,
	}
	// The vendored metrics.Config has no interval field: the flag is read in SetupMetrics.
	MetricsInfluxDBIntervalFlag = &cli.DurationFlag{
		Name:  "metrics.influxdb.interval",
		Usage: "Interval between metrics reports to InfluxDB (with time unit, e.g. 10s)",
		Value: 10 * time.Second,
	}

	// Quorum
	// immutability threshold which can be passed as a parameter at geth start
	QuorumImmutabilityThreshold = &cli.IntFlag{
		Name:  "immutabilitythreshold",
		Usage: "overrides the default immutability threshold for Quorum nodes. Its the threshold beyond which block data will be moved to ancient db",
		Value: 3162240,
	}
	// Permission
	EnableNodePermissionFlag = &cli.BoolFlag{
		Name:  "permissioned",
		Usage: "If enabled, the node will allow only a defined list of nodes to connect",
	}
	AllowedFutureBlockTimeFlag = &cli.Uint64Flag{
		Name:  "allowedfutureblocktime",
		Usage: "Max time (in seconds) from current time allowed for blocks, before they're considered future blocks",
		Value: 0,
	}
	// Plugins settings
	PluginSettingsFlag = &cli.StringFlag{
		Name:  "plugins",
		Usage: "The URI of configuration which describes plugins being used. E.g.: file:///opt/geth/plugins.json",
	}
	PluginLocalVerifyFlag = &cli.BoolFlag{
		Name:  "plugins.localverify",
		Usage: "If enabled, verify plugin integrity from local file system. This requires plugin signature file and PGP public key file to be available",
	}
	PluginPublicKeyFlag = &cli.StringFlag{
		Name:  "plugins.publickey",
		Usage: fmt.Sprintf("The URI of PGP public key for local plugin verification. E.g.: file:///opt/geth/pubkey.pgp.asc. This flag is only valid if --%s is set (default = file:///<pluginBaseDir>/%s)", PluginLocalVerifyFlag.Name, plugin.DefaultPublicKeyFile),
	}
	PluginSkipVerifyFlag = &cli.BoolFlag{
		Name:  "plugins.skipverify",
		Usage: "If enabled, plugin integrity is NOT verified",
	}
	EmitCheckpointsFlag = &cli.BoolFlag{
		Name:  "emitcheckpoints",
		Usage: "If enabled, emit specially formatted logging checkpoints",
	}

	// Istanbul settings
	IstanbulRequestTimeoutFlag = &cli.Uint64Flag{
		Name:  "istanbul.requesttimeout",
		Usage: "Timeout for each Istanbul round in milliseconds",
		Value: ethconfig.Defaults.Istanbul.RequestTimeout,
	}
	IstanbulBlockPeriodFlag = &cli.Uint64Flag{
		Name:  "istanbul.blockperiod",
		Usage: "Default minimum difference between two consecutive block's timestamps in seconds",
		Value: ethconfig.Defaults.Istanbul.BlockPeriod,
	}

	// SportDAO settings
	SportDAORequestTimeoutFlag = &cli.Uint64Flag{
		Name:  "smilobftdao.requesttimeout",
		Usage: "smilobftdao for each SportDAO round in milliseconds",
		Value: ethconfig.Defaults.Istanbul.RequestTimeout,
	}
	SportDAOBlockPeriodFlag = &cli.Uint64Flag{
		Name:  "smilobftdao.blockperiod",
		Usage: "Default minimum difference between two consecutive block's timestamps in seconds",
		Value: ethconfig.Defaults.Istanbul.BlockPeriod,
	}

	SportRequestTimeoutFlag = &cli.Uint64Flag{
		Name:  "smilobft.requesttimeout",
		Usage: "Timeout for each Sport round in milliseconds",
		Value: ethconfig.Defaults.Sport.RequestTimeout,
	}
	SportBlockPeriodFlag = &cli.Uint64Flag{
		Name:  "smilobft.blockperiod",
		Usage: "Default minimum difference between two consecutive block's timestamps in seconds",
		Value: ethconfig.Defaults.Sport.BlockPeriod,
	}
	SolcPathFlag = &cli.StringFlag{
		Name:  "solcpath",
		Usage: "path to solc executable, if provided, enables eth.compile.solidity web3",
		Value: "",
	}
	SmiloCodeAnalysisPathFlag = &cli.StringFlag{
		Name:  "smilocodeanalysispath",
		Usage: "path to smilo code analysis executable, if provided, enables eth.codeAnalysis web3",
		Value: "",
	}
	MinBlocksEmptyMiningFlag = &flags.BigFlag{
		Name:  "minblocksemptymining",
		Usage: " Min Blocks to mine before Stop Mining Empty Blocks",
		Value: big.NewInt(20000000),
	}
)

var (
	// NetworkFlags is the flag group of all built-in supported networks of go-smilo.
	// --goerli is not in the group: it was not a flag of go-smilo's `geth` before (only of some commands) and the group is
	// registered as global flags.
	NetworkFlags = []cli.Flag{
		TestnetFlag,
		RinkebyFlag,
		SportFlag,
		ClassicFlag,
		MordorFlag,
	}

	// DatabaseFlags is the flag group of all database flags.
	DatabaseFlags = []cli.Flag{
		DataDirFlag,
		AncientFlag,
		StateSchemeFlag,
	}
)

// MakeDataDir retrieves the currently requested data directory, terminating
// if none (or the empty string) is specified. If the node is starting a testnet,
// then a subdirectory of the specified datadir will be used.
func MakeDataDir(ctx *cli.Context) string {
	if path := ctx.String(DataDirFlag.Name); path != "" {
		if ctx.Bool(TestnetFlag.Name) {
			return filepath.Join(path, "testnet")
		}
		if ctx.Bool(RinkebyFlag.Name) {
			return filepath.Join(path, "rinkeby")
		}
		if ctx.Bool(GoerliFlag.Name) {
			return filepath.Join(path, "goerli")
		}
		if ctx.Bool(ClassicFlag.Name) {
			return filepath.Join(path, "classic")
		}
		if ctx.Bool(MordorFlag.Name) {
			return filepath.Join(path, "mordor")
		}
		if ctx.Bool(SportFlag.Name) {
			return filepath.Join(path, "sport")
		}
		return path
	}
	Fatalf("Cannot determine default data directory, please set manually (--datadir)")
	return ""
}

// setNodeKey loads the node key of the earlier releases from the command line, from a file or as hex. The node
// finds the consensus key which goes with it (see node.Config.AutonityKeys).
func setNodeKey(ctx *cli.Context, cfg *node.Config) {
	var (
		hex  = ctx.String(NodeKeyHexFlag.Name)
		file = ctx.String(NodeKeyFileFlag.Name)
		key  *ecdsa.PrivateKey
		err  error
	)
	if (file != "" || hex != "") && (ctx.String(AutonityKeysFileFlag.Name) != "" || ctx.String(AutonityKeysHexFlag.Name) != "") {
		Fatalf("Options %q and %q are mutually exclusive with %q and %q", NodeKeyFileFlag.Name, NodeKeyHexFlag.Name,
			AutonityKeysFileFlag.Name, AutonityKeysHexFlag.Name)
	}
	switch {
	case file != "" && hex != "":
		Fatalf("Options %q and %q are mutually exclusive", NodeKeyFileFlag.Name, NodeKeyHexFlag.Name)
	case file != "":
		if key, err = crypto.LoadECDSA(file); err != nil {
			Fatalf("Option %q: %v", NodeKeyFileFlag.Name, err)
		}
		cfg.P2P.PrivateKey = key
	case hex != "":
		if key, err = crypto.HexToECDSA(hex); err != nil {
			Fatalf("Option %q: %v", NodeKeyHexFlag.Name, err)
		}
		cfg.P2P.PrivateKey = key
	}
}

// setZBFTKeys loads the seal key and the payout of a ZBFT term key.
func setZBFTKeys(ctx *cli.Context, cfg *node.Config) {
	if file := ctx.String(ZBFTSealKeyFlag.Name); file != "" {
		key, err := crypto.LoadECDSA(file)
		if err != nil {
			Fatalf("Option %q: %v", ZBFTSealKeyFlag.Name, err)
		}
		cfg.ZBFTSealKey = key
	}
	if file := ctx.String(ZBFTKeysFlag.Name); file != "" {
		raw, err := os.ReadFile(file)
		if err != nil {
			Fatalf("Option %q: %v", ZBFTKeysFlag.Name, err)
		}
		var list []struct {
			Term uint64 `json:"term"`
			Seal string `json:"seal"`
			BLS  string `json:"bls"`
		}
		if err := json.Unmarshal(raw, &list); err != nil {
			Fatalf("Option %q: %v", ZBFTKeysFlag.Name, err)
		}
		for _, e := range list {
			seal, err := crypto.HexToECDSA(strings.TrimPrefix(e.Seal, "0x"))
			if err != nil {
				Fatalf("Option %q: the seal key of the term %d: %v", ZBFTKeysFlag.Name, e.Term, err)
			}
			bls, err := blst.SecretKeyFromHex(strings.TrimPrefix(e.BLS, "0x"))
			if err != nil {
				Fatalf("Option %q: the BLS key of the term %d: %v", ZBFTKeysFlag.Name, e.Term, err)
			}
			cfg.ZBFTTermKeys = append(cfg.ZBFTTermKeys, node.ZBFTTermSecret{Term: e.Term, SealKey: seal, BLSKey: bls})
		}
	}
	if payout := ctx.String(ZBFTPayoutFlag.Name); payout != "" {
		if !common.IsHexAddress(payout) {
			Fatalf("Option %q: %q is not an address", ZBFTPayoutFlag.Name, payout)
		}
		cfg.ZBFTPayout = common.HexToAddress(payout)
	}
}

// setAutonityKeys load a node key and a consensus key from set command line flags, either loading it
// from a file or as a specified hex value. If neither flags were provided, this method returns nil and an
// emphemeral key is to be generated.
func setAutonityKeys(ctx *cli.Context, cfg *node.Config) {
	var (
		hex          = ctx.String(AutonityKeysHexFlag.Name)
		file         = ctx.String(AutonityKeysFileFlag.Name)
		key          *ecdsa.PrivateKey
		consensusKey blst.SecretKey
		err          error
	)
	switch {
	case file != "" && hex != "":
		Fatalf("Options %q and %q are mutually exclusive", AutonityKeysFileFlag.Name, AutonityKeysHexFlag.Name)
	case file != "":
		if key, consensusKey, err = autcrypto.LoadAutonityKeys(file); err != nil {
			Fatalf("Option %q: %v", AutonityKeysFileFlag.Name, err)
		}
		cfg.ConsensusKey = consensusKey
		cfg.P2P.PrivateKey = key
		cfg.ConsensusP2P.PrivateKey = key
	case hex != "":
		if key, consensusKey, err = autcrypto.HexToAutonityKeys(hex); err != nil {
			Fatalf("Option %q: %v", AutonityKeysHexFlag.Name, err)
		}
		cfg.ConsensusKey = consensusKey
		cfg.P2P.PrivateKey = key
		cfg.ConsensusP2P.PrivateKey = key
	}
}

// setNodeUserIdent creates the user identifier from CLI flags.
func setNodeUserIdent(ctx *cli.Context, cfg *node.Config) {
	if identity := ctx.String(IdentityFlag.Name); len(identity) > 0 {
		cfg.UserIdent = identity
	}
}

// setBootstrapNodes creates a list of bootstrap nodes from the command line
// flags, reverting to pre-configured ones if none have been specified.
// Priority order for bootnodes configuration:
//
// 1. --bootnodes flag
// 2. Config file
// 3. Network preset flags (e.g. --goerli)
// 4. default to mainnet nodes
func setBootstrapNodes(ctx *cli.Context, cfg *p2p.Config) {
	urls := params.MainnetBootnodes
	if ctx.IsSet(BootnodesFlag.Name) || ctx.IsSet(LegacyBootnodesV4Flag.Name) {
		if ctx.IsSet(LegacyBootnodesV4Flag.Name) {
			urls = SplitAndTrim(ctx.String(LegacyBootnodesV4Flag.Name))
		} else {
			urls = SplitAndTrim(ctx.String(BootnodesFlag.Name))
		}
	} else {
		if cfg.BootstrapNodes != nil {
			return // already set by the config file: the defaults of a network flag do not replace it
		}
		switch {
		case ctx.Bool(TestnetFlag.Name):
			urls = params.TestnetBootnodes
		case ctx.Bool(RinkebyFlag.Name):
			urls = params.RinkebyBootnodes
		case ctx.Bool(GoerliFlag.Name):
			urls = params.GoerliBootnodes
		case ctx.Bool(ClassicFlag.Name):
			urls = params.ClassicBootnodes
		case ctx.Bool(MordorFlag.Name):
			urls = params.MordorBootnodes
		case ctx.Bool(SportFlag.Name):
			urls = params.SportBootnodes
		}
	}
	log.Info("Going to setup V4 BootstrapNodes, ", "len(urls)", len(urls))

	cfg.BootstrapNodes = make([]*enode.Node, 0, len(urls))
	for _, url := range urls {
		if url != "" {
			node, err := enode.Parse(enode.ValidSchemes, url)
			if err != nil {
				log.Crit("Bootstrap URL invalid", "enode", url, "err", err)
				continue
			}
			log.Info("BootstrapNodes V4 added OK ", "url", url)
			cfg.BootstrapNodes = append(cfg.BootstrapNodes, node)
		}
	}
}

// setBootstrapNodesV5 creates a list of bootstrap nodes from the command line
// flags, reverting to pre-configured ones if none have been specified.
func setBootstrapNodesV5(ctx *cli.Context, cfg *p2p.Config) {
	urls := params.DiscoveryV5Bootnodes
	log.Info("Going to setup V5 BootstrapNodes, ", "len(urls)", len(urls))

	if ctx.IsSet(BootnodesFlag.Name) || ctx.IsSet(LegacyBootnodesV5Flag.Name) {
		if ctx.IsSet(LegacyBootnodesV5Flag.Name) {
			urls = SplitAndTrim(ctx.String(LegacyBootnodesV5Flag.Name))
		} else {
			urls = SplitAndTrim(ctx.String(BootnodesFlag.Name))
		}
	} else {
		if cfg.BootstrapNodesV5 != nil {
			return // already set by the config file, as above
		}
		switch {
		case ctx.Bool(RinkebyFlag.Name):
			urls = params.RinkebyBootnodes
		case ctx.Bool(GoerliFlag.Name):
			urls = params.GoerliBootnodes
		case ctx.Bool(ClassicFlag.Name):
			urls = params.ClassicBootnodes
		case ctx.Bool(MordorFlag.Name):
			urls = params.MordorBootnodes
		case ctx.Bool(SportFlag.Name):
			urls = params.SportBootnodes
		case ctx.Bool(TestnetFlag.Name):
			urls = params.TestnetBootnodes
		}
	}

	cfg.BootstrapNodesV5 = make([]*enode.Node, 0, len(urls))
	for _, url := range urls {
		if url != "" {
			node, err := enode.Parse(enode.ValidSchemes, url)
			if err != nil {
				log.Error("Bootstrap URL invalid", "enode", url, "err", err)
				continue
			}
			log.Info("BootstrapNodes V5 added OK ", "url", url)
			cfg.BootstrapNodesV5 = append(cfg.BootstrapNodesV5, node)
		}
	}
}

// setListenAddress creates TCP/UDP listening address strings from set command
// line flags
func setListenAddress(ctx *cli.Context, cfg *p2p.Config) {
	if ctx.IsSet(ListenPortFlag.Name) {
		cfg.ListenAddr = fmt.Sprintf(":%d", ctx.Int(ListenPortFlag.Name))
	}
	if ctx.IsSet(DiscoveryPortFlag.Name) {
		cfg.DiscAddr = fmt.Sprintf(":%d", ctx.Int(DiscoveryPortFlag.Name))
	}
}

// setNAT creates a port mapper from command line flags.
func setNAT(ctx *cli.Context, cfg *p2p.Config) {
	if ctx.IsSet(NATFlag.Name) {
		natif, err := nat.Parse(ctx.String(NATFlag.Name))
		if err != nil {
			Fatalf("Option %s: %v", NATFlag.Name, err)
		}
		cfg.NAT = natif
	}
}

// SplitAndTrim splits input separated by a comma
// and trims excessive white space from the substrings.
func SplitAndTrim(input string) (ret []string) {
	l := strings.Split(input, ",")
	for _, r := range l {
		if r = strings.TrimSpace(r); r != "" {
			ret = append(ret, r)
		}
	}
	return ret
}

// setHTTP creates the HTTP RPC listener interface string from the set
// command line flags, returning empty if the HTTP endpoint is disabled.
func setHTTP(ctx *cli.Context, cfg *node.Config) {
	if ctx.Bool(LegacyRPCEnabledFlag.Name) && cfg.HTTPHost == "" {
		log.Warn("The flag --rpc is deprecated and will be removed June 2021, please use --http")
		cfg.HTTPHost = "127.0.0.1"
		if ctx.IsSet(LegacyRPCListenAddrFlag.Name) {
			cfg.HTTPHost = ctx.String(LegacyRPCListenAddrFlag.Name)
			log.Warn("The flag --rpcaddr is deprecated and will be removed June 2021, please use --http.addr")
		}
	}
	if ctx.Bool(HTTPEnabledFlag.Name) {
		if cfg.HTTPHost == "" {
			cfg.HTTPHost = "127.0.0.1"
		}
		if ctx.IsSet(HTTPListenAddrFlag.Name) {
			cfg.HTTPHost = ctx.String(HTTPListenAddrFlag.Name)
		}
	}

	if ctx.IsSet(LegacyRPCPortFlag.Name) {
		cfg.HTTPPort = ctx.Int(LegacyRPCPortFlag.Name)
		log.Warn("The flag --rpcport is deprecated and will be removed June 2021, please use --http.port")
	}
	if ctx.IsSet(HTTPPortFlag.Name) {
		cfg.HTTPPort = ctx.Int(HTTPPortFlag.Name)
	}

	if ctx.IsSet(LegacyRPCCORSDomainFlag.Name) {
		cfg.HTTPCors = SplitAndTrim(ctx.String(LegacyRPCCORSDomainFlag.Name))
		log.Warn("The flag --rpccorsdomain is deprecated and will be removed June 2021, please use --http.corsdomain")
	}
	if ctx.IsSet(HTTPCORSDomainFlag.Name) {
		cfg.HTTPCors = SplitAndTrim(ctx.String(HTTPCORSDomainFlag.Name))
	}

	if ctx.IsSet(LegacyRPCApiFlag.Name) {
		cfg.HTTPModules = SplitAndTrim(ctx.String(LegacyRPCApiFlag.Name))
		log.Warn("The flag --rpcapi is deprecated and will be removed June 2021, please use --http.api")
	}
	if ctx.IsSet(HTTPApiFlag.Name) {
		cfg.HTTPModules = SplitAndTrim(ctx.String(HTTPApiFlag.Name))
	}

	if ctx.IsSet(AuthListenFlag.Name) {
		cfg.AuthAddr = ctx.String(AuthListenFlag.Name)
	}

	if ctx.IsSet(AuthPortFlag.Name) {
		cfg.AuthPort = ctx.Int(AuthPortFlag.Name)
	}

	if ctx.IsSet(AuthVirtualHostsFlag.Name) {
		cfg.AuthVirtualHosts = SplitAndTrim(ctx.String(AuthVirtualHostsFlag.Name))
	}

	if ctx.IsSet(LegacyRPCVirtualHostsFlag.Name) {
		cfg.HTTPVirtualHosts = SplitAndTrim(ctx.String(LegacyRPCVirtualHostsFlag.Name))
		log.Warn("The flag --rpcvhosts is deprecated and will be removed June 2021, please use --http.vhosts")
	}
	if ctx.IsSet(HTTPVirtualHostsFlag.Name) {
		cfg.HTTPVirtualHosts = SplitAndTrim(ctx.String(HTTPVirtualHostsFlag.Name))
	}

	if ctx.IsSet(HTTPPathPrefixFlag.Name) {
		cfg.HTTPPathPrefix = ctx.String(HTTPPathPrefixFlag.Name)
	}
	if ctx.IsSet(AllowUnprotectedTxs.Name) {
		cfg.AllowUnprotectedTxs = ctx.Bool(AllowUnprotectedTxs.Name)
	}

	if ctx.IsSet(BatchRequestLimit.Name) {
		cfg.BatchRequestLimit = ctx.Int(BatchRequestLimit.Name)
	}

	if ctx.IsSet(BatchResponseMaxSize.Name) {
		cfg.BatchResponseMaxSize = ctx.Int(BatchResponseMaxSize.Name)
	}

	if ctx.IsSet(HTTPBodyLimitFlag.Name) {
		cfg.HTTPBodyLimit = ctx.Int(HTTPBodyLimitFlag.Name) * 1024 * 1024
	}
}

// setGraphQL creates the GraphQL listener interface string from the set
// command line flags, returning empty if the GraphQL endpoint is disabled.
func setGraphQL(ctx *cli.Context, cfg *node.Config) {
	// Before go-ethereum 1.9.19 GraphQL had a server of its own. The flags are still accepted, so that
	// a command line which has them starts, and they do nothing.
	if ctx.IsSet(LegacyGraphQLListenAddrFlag.Name) || ctx.IsSet(LegacyGraphQLPortFlag.Name) {
		log.Warn("The flags --graphql.addr and --graphql.port are ignored: GraphQL is served by the HTTP-RPC server, use --http.addr and --http.port")
	}
	if ctx.IsSet(GraphQLCORSDomainFlag.Name) {
		cfg.GraphQLCors = SplitAndTrim(ctx.String(GraphQLCORSDomainFlag.Name))
	}
	if ctx.IsSet(GraphQLVirtualHostsFlag.Name) {
		cfg.GraphQLVirtualHosts = SplitAndTrim(ctx.String(GraphQLVirtualHostsFlag.Name))
	}
}

// setWS creates the WebSocket RPC listener interface string from the set
// command line flags, returning empty if the HTTP endpoint is disabled.
func setWS(ctx *cli.Context, cfg *node.Config) {
	if ctx.Bool(WSEnabledFlag.Name) {
		if cfg.WSHost == "" {
			cfg.WSHost = "127.0.0.1"
		}
		if ctx.IsSet(WSListenAddrFlag.Name) {
			cfg.WSHost = ctx.String(WSListenAddrFlag.Name)
		}
	}
	if ctx.IsSet(WSPortFlag.Name) {
		cfg.WSPort = ctx.Int(WSPortFlag.Name)
	}

	if ctx.IsSet(WSAllowedOriginsFlag.Name) {
		cfg.WSOrigins = SplitAndTrim(ctx.String(WSAllowedOriginsFlag.Name))
	}

	if ctx.IsSet(WSApiFlag.Name) {
		cfg.WSModules = SplitAndTrim(ctx.String(WSApiFlag.Name))
	}

	if ctx.IsSet(WSPathPrefixFlag.Name) {
		cfg.WSPathPrefix = ctx.String(WSPathPrefixFlag.Name)
	}
}

// setIPC creates an IPC path configuration from the set command line flags,
// returning an empty string if IPC was explicitly disabled, or the set path.
func setIPC(ctx *cli.Context, cfg *node.Config) {
	CheckExclusive(ctx, IPCDisabledFlag, IPCPathFlag)
	switch {
	case ctx.Bool(IPCDisabledFlag.Name):
		cfg.IPCPath = ""
	case ctx.IsSet(IPCPathFlag.Name):
		cfg.IPCPath = ctx.String(IPCPathFlag.Name)
	}
}

// setLes configures the les server and ultra light client settings from the command line flags.
func setLes(ctx *cli.Context, cfg *ethconfig.Config) {
	if ctx.IsSet(LightServeFlag.Name) {
		cfg.LightServ = ctx.Int(LightServeFlag.Name)
	}
	if ctx.IsSet(LightIngressFlag.Name) {
		cfg.LightIngress = ctx.Int(LightIngressFlag.Name)
	}
	if ctx.IsSet(LightEgressFlag.Name) {
		cfg.LightEgress = ctx.Int(LightEgressFlag.Name)
	}
	if ctx.IsSet(LightMaxPeersFlag.Name) {
		cfg.LightPeers = ctx.Int(LightMaxPeersFlag.Name)
	}
	if ctx.IsSet(UltraLightServersFlag.Name) {
		cfg.UltraLightServers = strings.Split(ctx.String(UltraLightServersFlag.Name), ",")
	}
	if ctx.IsSet(UltraLightFractionFlag.Name) {
		cfg.UltraLightFraction = ctx.Int(UltraLightFractionFlag.Name)
	}
	if cfg.UltraLightFraction <= 0 && cfg.UltraLightFraction > 100 {
		log.Error("Ultra light fraction is invalid", "had", cfg.UltraLightFraction, "updated", ethconfig.Defaults.UltraLightFraction)
		cfg.UltraLightFraction = ethconfig.Defaults.UltraLightFraction
	}
	if ctx.IsSet(UltraLightOnlyAnnounceFlag.Name) {
		cfg.UltraLightOnlyAnnounce = ctx.Bool(UltraLightOnlyAnnounceFlag.Name)
	}
}

// MakeDatabaseHandles raises out the number of allowed file handles per process
// for Geth and returns half of the allowance to assign to the database.
func MakeDatabaseHandles(max int) int {
	limit, err := fdlimit.Maximum()
	if err != nil {
		Fatalf("Failed to retrieve file descriptor allowance: %v", err)
	}
	switch {
	case max == 0:
		// User didn't specify a meaningful value, use system limits
	case max < 128:
		// User specified something unhealthy, just use system defaults
		log.Error("File descriptor limit invalid (<128)", "had", max, "updated", limit)
	case max > limit:
		// User requested more than the OS allows, notify that we can't allocate it
		log.Warn("Requested file descriptors denied by OS", "req", max, "limit", limit)
	default:
		// User limit is meaningful and within allowed range, use that
		limit = max
	}
	raised, err := fdlimit.Raise(uint64(limit))
	if err != nil {
		Fatalf("Failed to raise file descriptor allowance: %v", err)
	}
	return int(raised / 2) // Leave half for networking and other stuff
}

// MakeAddress converts an account specified directly as a hex encoded string or
// a key index in the key store to an internal account representation.
func MakeAddress(ks *keystore.KeyStore, account string) (accounts.Account, error) {
	// If the specified account is a valid address, return it
	if common.IsHexAddress(account) {
		return accounts.Account{Address: common.HexToAddress(account)}, nil
	}
	// Otherwise try to interpret the account as a keystore index
	index, err := strconv.Atoi(account)
	if err != nil || index < 0 {
		return accounts.Account{}, fmt.Errorf("invalid account address or index %q", account)
	}
	log.Warn("-------------------------------------------------------------------")
	log.Warn("Referring to accounts by order in the keystore folder is dangerous!")
	log.Warn("This functionality is deprecated and will be removed in the future!")
	log.Warn("Please use explicit addresses! (can search via `geth account list`)")
	log.Warn("-------------------------------------------------------------------")

	accs := ks.Accounts()
	if len(accs) <= index {
		return accounts.Account{}, fmt.Errorf("index %d higher than number of accounts %d", index, len(accs))
	}
	return accs[index], nil
}

// setEtherbase retrieves the etherbase either from the directly specified
// command line flags or from the keystore if CLI indexed.
func setEtherbase(ctx *cli.Context, ks *keystore.KeyStore, cfg *ethconfig.Config) {
	// Extract the current etherbase
	var etherbase string
	if ctx.IsSet(MinerEtherbaseFlag.Name) {
		etherbase = ctx.String(MinerEtherbaseFlag.Name)
	}
	// Convert the etherbase into an address and configure it
	if etherbase != "" {
		if ks != nil {
			account, err := MakeAddress(ks, etherbase)
			if err != nil {
				Fatalf("Invalid miner etherbase: %v", err)
			}
			cfg.Miner.Etherbase = account.Address
		} else {
			Fatalf("No etherbase configured")
		}
	}
}

// MakePasswordList reads password lines from the file specified by the global --password flag.
func MakePasswordList(ctx *cli.Context) []string {
	path := ctx.Path(PasswordFileFlag.Name)
	if path == "" {
		return nil
	}
	text, err := os.ReadFile(path)
	if err != nil {
		Fatalf("Failed to read password file: %v", err)
	}
	lines := strings.Split(string(text), "\n")
	// Sanitise DOS line endings.
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], "\r")
	}
	return lines
}

func setP2PConfig(ctx *cli.Context, cfg *p2p.Config) {
	setNAT(ctx, cfg)
	setListenAddress(ctx, cfg)
	setBootstrapNodes(ctx, cfg)
	setBootstrapNodesV5(ctx, cfg)

	lightClient := ctx.String(SyncModeFlag.Name) == "light"
	lightServer := (ctx.Int(LightServeFlag.Name) != 0)

	lightPeers := ctx.Int(LightMaxPeersFlag.Name)
	if lightClient && !ctx.IsSet(LightMaxPeersFlag.Name) {
		// dynamic default - for clients we use 1/10th of the default for servers
		lightPeers /= 10
	}

	if ctx.IsSet(MaxPeersFlag.Name) {
		cfg.MaxPeers = ctx.Int(MaxPeersFlag.Name)
		if lightServer && !ctx.IsSet(LightMaxPeersFlag.Name) {
			cfg.MaxPeers += lightPeers
		}
	} else {
		if lightServer {
			cfg.MaxPeers += lightPeers
		}
		if lightClient && ctx.IsSet(LightMaxPeersFlag.Name) && cfg.MaxPeers < lightPeers {
			cfg.MaxPeers = lightPeers
		}
	}
	if !(lightClient || lightServer) {
		lightPeers = 0
	}
	ethPeers := cfg.MaxPeers - lightPeers
	if lightClient {
		ethPeers = 0
	}
	log.Info("Maximum peer count", "ETH", ethPeers, "LES", lightPeers, "total", cfg.MaxPeers)

	if ctx.IsSet(MaxPendingPeersFlag.Name) {
		cfg.MaxPendingPeers = ctx.Int(MaxPendingPeersFlag.Name)
	}
	if ctx.IsSet(NoDiscoverFlag.Name) {
		cfg.NoDiscovery = ctx.Bool(NoDiscoverFlag.Name)
	}
	if lightClient {
		cfg.NoDiscovery = true
	}

	// Disallow --nodiscover when used in conjunction with light mode.
	if (lightClient || lightServer) && ctx.Bool(NoDiscoverFlag.Name) {
		Fatalf("Cannot use --" + NoDiscoverFlag.Name + " in light client or light server mode")
	}
	CheckExclusive(ctx, DiscoveryV4Flag, NoDiscoverFlag)
	CheckExclusive(ctx, DiscoveryV5Flag, NoDiscoverFlag)
	if ctx.IsSet(DiscoveryV4Flag.Name) {
		cfg.DiscoveryV4 = ctx.Bool(DiscoveryV4Flag.Name)
	}
	if ctx.IsSet(DiscoveryV5Flag.Name) {
		cfg.DiscoveryV5 = ctx.Bool(DiscoveryV5Flag.Name)
	}

	// If we're running a light client or server, force enable the v5 peer discovery.
	if lightClient || lightServer {
		cfg.DiscoveryV5 = true
	}

	if cfg.DiscoveryV5 {
		log.Info("SetP2PConfig, Node configured with DiscoveryV5!")
	}

	if netrestrict := ctx.String(NetrestrictFlag.Name); netrestrict != "" {
		list, err := netutil.ParseNetlist(netrestrict)
		if err != nil {
			Fatalf("Option %q: %v", NetrestrictFlag.Name, err)
		}
		cfg.NetRestrict = list
	}

	if ctx.Bool(DeveloperFlag.Name) {
		// --dev mode can't use p2p networking.
		cfg.MaxPeers = 0
		cfg.ListenAddr = ""
		cfg.NoDial = true
		cfg.NoDiscovery = true
		cfg.DiscoveryV5 = false
	}
}

func setConsensusP2PConfig(ctx *cli.Context, cfg *p2p.Config) {
	if ctx.IsSet(ConsensusNATFlag.Name) {
		natif, err := nat.Parse(ctx.String(ConsensusNATFlag.Name))
		if err != nil {
			Fatalf("Option %s: %v", ConsensusNATFlag.Name, err)
		}
		cfg.NAT = natif
	}
	// set listener
	if ctx.IsSet(ConsensusListenPortFlag.Name) {
		cfg.ListenAddr = fmt.Sprintf(":%d", ctx.Int(ConsensusListenPortFlag.Name))
	}

	cfg.MaxPeers = math.MaxInt
	cfg.MaxPendingPeers = 100 // current max committee size
	if netrestrict := ctx.String(NetrestrictFlag.Name); netrestrict != "" {
		list, err := netutil.ParseNetlist(netrestrict)
		if err != nil {
			Fatalf("Option %q: %v", NetrestrictFlag.Name, err)
		}
		cfg.NetRestrict = list
	}

	if ctx.Bool(DeveloperFlag.Name) {
		// --dev mode can't use p2p networking.
		cfg.MaxPeers = 0
		cfg.ListenAddr = ""
		cfg.NoDial = true
		cfg.NoDiscovery = true
		cfg.DiscoveryV5 = false
	}
}

// SetNodeConfig applies node-related command line flags to the config.
func SetNodeConfig(ctx *cli.Context, cfg *node.Config) {
	setNodeKey(ctx, cfg)
	setAutonityKeys(ctx, cfg)
	setZBFTKeys(ctx, cfg)
	setP2PConfig(ctx, &cfg.P2P)
	setConsensusP2PConfig(ctx, &cfg.ConsensusP2P)
	setIPC(ctx, cfg)
	setHTTP(ctx, cfg)
	setGraphQL(ctx, cfg)
	setWS(ctx, cfg)
	setNodeUserIdent(ctx, cfg)
	SetDataDir(ctx, cfg)
	setSmartCard(ctx, cfg)

	if ctx.IsSet(NoGossip.Name) {
		cfg.NoGossip = ctx.Bool(NoGossip.Name)
		log.Warn("The flag --" + NoGossip.Name + " has no effect any more: the consensus messages are routed by the clusters of the committee")
	}
	if ctx.IsSet(ExternalSignerFlag.Name) {
		cfg.ExternalSigner = ctx.String(ExternalSignerFlag.Name)
	}
	if ctx.IsSet(JWTSecretFlag.Name) {
		cfg.JWTSecret = ctx.String(JWTSecretFlag.Name)
	}
	if ctx.IsSet(KeyStoreDirFlag.Name) {
		cfg.KeyStoreDir = ctx.String(KeyStoreDirFlag.Name)
	}
	if ctx.IsSet(DeveloperFlag.Name) {
		cfg.UseLightweightKDF = ctx.Bool(DeveloperFlag.Name)
	}
	if ctx.IsSet(LightKDFFlag.Name) {
		cfg.UseLightweightKDF = ctx.Bool(LightKDFFlag.Name)
	}
	if ctx.IsSet(NoUSBFlag.Name) || cfg.NoUSB {
		log.Warn("Option nousb is deprecated and USB is deactivated by default. Use --usb to enable")
	}
	if ctx.IsSet(USBFlag.Name) {
		cfg.USB = ctx.Bool(USBFlag.Name)
	}
	if ctx.IsSet(InsecureUnlockAllowedFlag.Name) {
		cfg.InsecureUnlockAllowed = ctx.Bool(InsecureUnlockAllowedFlag.Name)
	}

	// Quorum
	if ctx.IsSet(EnableNodePermissionFlag.Name) {
		cfg.EnableNodePermissionFlag = ctx.Bool(EnableNodePermissionFlag.Name)
	}

}

func setSmartCard(ctx *cli.Context, cfg *node.Config) {
	// Skip enabling smartcards if no path is set
	path := ctx.String(SmartCardDaemonPathFlag.Name)
	if path == "" {
		return
	}
	// Sanity check that the smartcard path is valid
	fi, err := os.Stat(path)
	if err != nil {
		log.Info("Smartcard socket not found, disabling", "err", err)
		return
	}
	if fi.Mode()&os.ModeType != os.ModeSocket {
		log.Error("Invalid smartcard daemon path", "path", path, "type", fi.Mode().String())
		return
	}
	// Smartcard daemon path exists and is a socket, enable it
	cfg.SmartCardDaemonPath = path
}

func SetDataDir(ctx *cli.Context, cfg *node.Config) {
	switch {
	case ctx.IsSet(DataDirFlag.Name):
		cfg.DataDir = ctx.String(DataDirFlag.Name)
	case ctx.Bool(DeveloperFlag.Name):
		cfg.DataDir = "" // unless explicitly requested, use memory databases
	case ctx.Bool(TestnetFlag.Name) && cfg.DataDir == node.DefaultDataDir():
		cfg.DataDir = filepath.Join(node.DefaultDataDir(), "testnet")
	case ctx.Bool(RinkebyFlag.Name) && cfg.DataDir == node.DefaultDataDir():
		cfg.DataDir = filepath.Join(node.DefaultDataDir(), "rinkeby")
	case ctx.Bool(GoerliFlag.Name) && cfg.DataDir == node.DefaultDataDir():
		cfg.DataDir = filepath.Join(node.DefaultDataDir(), "goerli")
	case ctx.Bool(ClassicFlag.Name) && cfg.DataDir == node.DefaultDataDir():
		cfg.DataDir = filepath.Join(node.DefaultDataDir(), "classic")
	case ctx.Bool(MordorFlag.Name) && cfg.DataDir == node.DefaultDataDir():
		cfg.DataDir = filepath.Join(node.DefaultDataDir(), "mordor")
	}
	if err := setPlugins(ctx, cfg); err != nil {
		Fatalf(err.Error())
	}
}

// Quorum
//
// Read plugin settings from --plugins flag. Overwrite settings defined in --config if any
func setPlugins(ctx *cli.Context, cfg *node.Config) error {
	if ctx.IsSet(PluginSettingsFlag.Name) {
		// validate flag combination
		if ctx.Bool(PluginSkipVerifyFlag.Name) && ctx.Bool(PluginLocalVerifyFlag.Name) {
			return fmt.Errorf("only --%s or --%s must be set", PluginSkipVerifyFlag.Name, PluginLocalVerifyFlag.Name)
		}
		if !ctx.Bool(PluginLocalVerifyFlag.Name) && ctx.IsSet(PluginPublicKeyFlag.Name) {
			return fmt.Errorf("--%s is required for setting --%s", PluginLocalVerifyFlag.Name, PluginPublicKeyFlag.Name)
		}
		pluginSettingsURL, err := url.Parse(ctx.String(PluginSettingsFlag.Name))
		if err != nil {
			return fmt.Errorf("plugins: Invalid URL for --%s due to %s", PluginSettingsFlag.Name, err)
		}
		var pluginSettings plugin.Settings
		r, err := urlReader(pluginSettingsURL)
		if err != nil {
			return fmt.Errorf("plugins: unable to create reader due to %s", err)
		}
		defer func() {
			_ = r.Close()
		}()
		if err := json.NewDecoder(r).Decode(&pluginSettings); err != nil {
			return fmt.Errorf("plugins: unable to parse settings due to %s", err)
		}
		pluginSettings.SetDefaults()
		cfg.Plugins = &pluginSettings
	}
	return nil
}

func urlReader(u *url.URL) (io.ReadCloser, error) {
	s := u.Scheme
	switch s {
	case "file":
		return os.Open(filepath.Join(u.Host, u.Path))
	}
	return nil, fmt.Errorf("unsupported scheme %s", s)
}

func setGPO(ctx *cli.Context, cfg *gasprice.Config, light bool) {
	// If we are running the light client, apply another group
	// settings for gas oracle.
	if light {
		*cfg = ethconfig.LightClientGPO
	}
	if ctx.IsSet(GpoBlocksFlag.Name) {
		cfg.Blocks = ctx.Int(GpoBlocksFlag.Name)
	}
	if ctx.IsSet(GpoPercentileFlag.Name) {
		cfg.Percentile = ctx.Int(GpoPercentileFlag.Name)
	}
	if ctx.IsSet(GpoMaxGasPriceFlag.Name) {
		cfg.MaxPrice = big.NewInt(ctx.Int64(GpoMaxGasPriceFlag.Name))
	}
	if ctx.IsSet(GpoIgnoreGasPriceFlag.Name) {
		cfg.IgnorePrice = big.NewInt(ctx.Int64(GpoIgnoreGasPriceFlag.Name))
	}
}

func setBlobPool(ctx *cli.Context, cfg *blobpool.Config) {
	if ctx.IsSet(BlobPoolDataDirFlag.Name) {
		cfg.Datadir = ctx.String(BlobPoolDataDirFlag.Name)
	}
	if ctx.IsSet(BlobPoolDataCapFlag.Name) {
		cfg.Datacap = ctx.Uint64(BlobPoolDataCapFlag.Name)
	}
	if ctx.IsSet(BlobPoolPriceBumpFlag.Name) {
		cfg.PriceBump = ctx.Uint64(BlobPoolPriceBumpFlag.Name)
	}
}

func setTxPool(ctx *cli.Context, cfg *legacypool.Config) {
	if ctx.IsSet(TxPoolLocalsFlag.Name) {
		locals := strings.Split(ctx.String(TxPoolLocalsFlag.Name), ",")
		for _, account := range locals {
			if trimmed := strings.TrimSpace(account); !common.IsHexAddress(trimmed) {
				Fatalf("Invalid account in --txpool.locals: %s", trimmed)
			} else {
				cfg.Locals = append(cfg.Locals, common.HexToAddress(trimmed))
			}
		}
	}
	if ctx.IsSet(TxPoolNoLocalsFlag.Name) {
		cfg.NoLocals = ctx.Bool(TxPoolNoLocalsFlag.Name)
	}
	if ctx.IsSet(TxPoolJournalFlag.Name) {
		cfg.Journal = ctx.String(TxPoolJournalFlag.Name)
	}
	if ctx.IsSet(TxPoolBlacklistFlag.Name) {
		cfg.Blacklist = ctx.String(TxPoolBlacklistFlag.Name)
	}
	if ctx.IsSet(TxPoolRejournalFlag.Name) {
		cfg.Rejournal = ctx.Duration(TxPoolRejournalFlag.Name)
	}
	if ctx.IsSet(TxPoolPriceLimitFlag.Name) {
		cfg.PriceLimit = ctx.Uint64(TxPoolPriceLimitFlag.Name)
	}
	if ctx.IsSet(TxPoolPriceBumpFlag.Name) {
		cfg.PriceBump = ctx.Uint64(TxPoolPriceBumpFlag.Name)
	}
	if ctx.IsSet(TxPoolAccountSlotsFlag.Name) {
		cfg.AccountSlots = ctx.Uint64(TxPoolAccountSlotsFlag.Name)
	}
	if ctx.IsSet(TxPoolGlobalSlotsFlag.Name) {
		cfg.GlobalSlots = ctx.Uint64(TxPoolGlobalSlotsFlag.Name)
	}
	if ctx.IsSet(TxPoolAccountQueueFlag.Name) {
		cfg.AccountQueue = ctx.Uint64(TxPoolAccountQueueFlag.Name)
	}
	if ctx.IsSet(TxPoolGlobalQueueFlag.Name) {
		cfg.GlobalQueue = ctx.Uint64(TxPoolGlobalQueueFlag.Name)
	}
	if ctx.IsSet(TxPoolLifetimeFlag.Name) {
		cfg.Lifetime = ctx.Duration(TxPoolLifetimeFlag.Name)
	}
	if ctx.IsSet(TxPoolBlacklistFlag.Name) {
		cfg.Blacklist = ctx.String(TxPoolBlacklistFlag.Name)
	}
}

func setEthash(ctx *cli.Context, cfg *ethconfig.Config) {
	if ctx.IsSet(EthashCacheDirFlag.Name) {
		cfg.Ethash.CacheDir = ctx.String(EthashCacheDirFlag.Name)
	}
	if ctx.IsSet(EthashDatasetDirFlag.Name) {
		cfg.Ethash.DatasetDir = ctx.String(EthashDatasetDirFlag.Name)
	}
	if ctx.IsSet(EthashCachesInMemoryFlag.Name) {
		cfg.Ethash.CachesInMem = ctx.Int(EthashCachesInMemoryFlag.Name)
	}
	if ctx.IsSet(EthashCachesOnDiskFlag.Name) {
		cfg.Ethash.CachesOnDisk = ctx.Int(EthashCachesOnDiskFlag.Name)
	}
	if ctx.IsSet(EthashCachesLockMmapFlag.Name) {
		cfg.Ethash.CachesLockMmap = ctx.Bool(EthashCachesLockMmapFlag.Name)
	}
	if ctx.IsSet(EthashDatasetsInMemoryFlag.Name) {
		cfg.Ethash.DatasetsInMem = ctx.Int(EthashDatasetsInMemoryFlag.Name)
	}
	if ctx.IsSet(EthashDatasetsOnDiskFlag.Name) {
		cfg.Ethash.DatasetsOnDisk = ctx.Int(EthashDatasetsOnDiskFlag.Name)
	}
	if ctx.IsSet(EthashDatasetsLockMmapFlag.Name) {
		cfg.Ethash.DatasetsLockMmap = ctx.Bool(EthashDatasetsLockMmapFlag.Name)
	}
}

func setMiner(ctx *cli.Context, cfg *miner.Config) {
	if ctx.IsSet(MinerNotifyFlag.Name) {
		cfg.Notify = strings.Split(ctx.String(MinerNotifyFlag.Name), ",")
	}
	if ctx.IsSet(MinerExtraDataFlag.Name) {
		cfg.ExtraData = []byte(ctx.String(MinerExtraDataFlag.Name))
	}
	// go-ethereum 1.10.7 deprecates --miner.gastarget with the gas floor of the miner; go-smilo keeps both
	if ctx.IsSet(MinerGasTargetFlag.Name) {
		cfg.GasFloor = ctx.Uint64(MinerGasTargetFlag.Name)
	}
	if ctx.IsSet(MinerGasLimitFlag.Name) {
		cfg.GasCeil = ctx.Uint64(MinerGasLimitFlag.Name)
	}
	if ctx.IsSet(MinerGasPriceFlag.Name) {
		cfg.GasPrice = flags.GlobalBig(ctx, MinerGasPriceFlag.Name)
	}
	if ctx.IsSet(MinerRecommitIntervalFlag.Name) {
		cfg.Recommit = ctx.Duration(MinerRecommitIntervalFlag.Name)
	}
	if ctx.IsSet(MinerMaxBlobsFlag.Name) {
		cfg.MaxBlobsPerBlock = ctx.Int(MinerMaxBlobsFlag.Name)
	}
	if ctx.IsSet(MinerNoVerifyFlag.Name) {
		cfg.Noverify = ctx.Bool(MinerNoVerifyFlag.Name)
	}
	log.Info("********* MINER ****** ", "ExtraData", cfg.ExtraData)
}

func setRequiredBlocks(ctx *cli.Context, cfg *ethconfig.Config) {
	requiredBlocks := ctx.String(EthRequiredBlocksFlag.Name)
	if requiredBlocks == "" {
		if ctx.IsSet(LegacyWhitelistFlag.Name) {
			log.Warn("The flag --whitelist is deprecated and will be removed, please use --eth.requiredblocks")
			requiredBlocks = ctx.String(LegacyWhitelistFlag.Name)
		} else {
			return
		}
	}
	cfg.RequiredBlocks = make(map[uint64]common.Hash)
	for _, entry := range strings.Split(requiredBlocks, ",") {
		parts := strings.Split(entry, "=")
		if len(parts) != 2 {
			Fatalf("Invalid required block entry: %s", entry)
		}
		number, err := strconv.ParseUint(parts[0], 0, 64)
		if err != nil {
			Fatalf("Invalid required block number %s: %v", parts[0], err)
		}
		var hash common.Hash
		if err = hash.UnmarshalText([]byte(parts[1])); err != nil {
			Fatalf("Invalid required block hash %s: %v", parts[1], err)
		}
		cfg.RequiredBlocks[number] = hash
	}
}

// Quorum + Autonity
func setIstanbul(ctx *cli.Context, cfg *ethconfig.Config) {
	if ctx.IsSet(IstanbulRequestTimeoutFlag.Name) {
		cfg.Istanbul.RequestTimeout = ctx.Uint64(IstanbulRequestTimeoutFlag.Name)
	}
	if ctx.IsSet(IstanbulBlockPeriodFlag.Name) {
		cfg.Istanbul.BlockPeriod = ctx.Uint64(IstanbulBlockPeriodFlag.Name)
	}
}

func setSportDAO(ctx *cli.Context, cfg *ethconfig.Config) {
	if ctx.IsSet(SportDAORequestTimeoutFlag.Name) {
		cfg.SportDAO.RequestTimeout = ctx.Uint64(SportDAORequestTimeoutFlag.Name)
	}
	if ctx.IsSet(SportDAOBlockPeriodFlag.Name) {
		cfg.SportDAO.BlockPeriod = ctx.Uint64(SportBlockPeriodFlag.Name)
	}
	if ctx.IsSet(DataDirFlag.Name) {
		cfg.SportDAO.DataDir = ctx.String(DataDirFlag.Name)
	}
	//if ctx.IsSet(MinBlocksEmptyMiningFlag.Name) {
	cfg.SportDAO.MinBlocksEmptyMining = flags.GlobalBig(ctx, MinBlocksEmptyMiningFlag.Name)
	//}
}
func setBFT(ctx *cli.Context, cfg *ethconfig.Config) {
	if ctx.IsSet(EnableNodePermissionFlag.Name) {
		cfg.EnableNodePermissionFlag = ctx.Bool(EnableNodePermissionFlag.Name)
	}
}

func setSport(ctx *cli.Context, cfg *ethconfig.Config) {
	if ctx.IsSet(SportRequestTimeoutFlag.Name) {
		cfg.Sport.RequestTimeout = ctx.Uint64(SportRequestTimeoutFlag.Name)
	}
	if ctx.IsSet(SportBlockPeriodFlag.Name) {
		cfg.Sport.BlockPeriod = ctx.Uint64(SportBlockPeriodFlag.Name)
	}
	if ctx.IsSet(DataDirFlag.Name) {
		cfg.Sport.DataDir = ctx.String(DataDirFlag.Name)
	}
	cfg.Sport.MinBlocksEmptyMining = flags.GlobalBig(ctx, MinBlocksEmptyMiningFlag.Name)
}

func setCodeQuality(ctx *cli.Context, cfg *ethconfig.Config) {
	if ctx.IsSet(SolcPathFlag.Name) {
		cfg.SolcPath = ctx.String(SolcPathFlag.Name)
	}
	if ctx.IsSet(SmiloCodeAnalysisPathFlag.Name) {
		cfg.SmiloCodeAnalysisPath = ctx.String(SmiloCodeAnalysisPathFlag.Name)
	}
}

// CheckExclusive verifies that only a single instance of the provided flags was
// set by the user. Each flag might optionally be followed by a string type to
// specialize it further.
func CheckExclusive(ctx *cli.Context, args ...interface{}) {
	set := make([]string, 0, 1)
	for i := 0; i < len(args); i++ {
		// Make sure the next argument is a flag and skip if not set
		flag, ok := args[i].(cli.Flag)
		if !ok {
			panic(fmt.Sprintf("invalid argument, not cli.Flag type: %T", args[i]))
		}
		// Check if next arg extends current and expand its name if so
		name := flag.Names()[0]

		if i+1 < len(args) {
			switch option := args[i+1].(type) {
			case string:
				// Extended flag check, make sure value set doesn't conflict with passed in option
				if ctx.String(flag.Names()[0]) == option {
					name += "=" + option
					set = append(set, "--"+name)
				}
				// shift arguments and continue
				i++
				continue

			case cli.Flag:
			default:
				panic(fmt.Sprintf("invalid argument, not cli.Flag or string extension: %T", args[i+1]))
			}
		}
		// Mark the flag if it's set
		if ctx.IsSet(flag.Names()[0]) {
			set = append(set, "--"+name)
		}
	}
	if len(set) > 1 {
		Fatalf("Flags %v can't be used at the same time", strings.Join(set, ", "))
	}
}

// SetShhConfig applies shh-related command line flags to the config.
func SetShhConfig(ctx *cli.Context, stack *node.Node, cfg *whisper.Config) {
	if ctx.IsSet(WhisperMaxMessageSizeFlag.Name) {
		cfg.MaxMessageSize = uint32(ctx.Uint(WhisperMaxMessageSizeFlag.Name))
	}
	if ctx.IsSet(WhisperMinPOWFlag.Name) {
		cfg.MinimumAcceptedPOW = ctx.Float64(WhisperMinPOWFlag.Name)
	}
	if ctx.IsSet(WhisperRestrictConnectionBetweenLightClientsFlag.Name) {
		cfg.RestrictConnectionBetweenLightClients = true
	}
}

// setTransactionHistory configures the number of recent blocks whose
// transactions are indexed.
//
// Archive nodes index the entire chain by default. An explicitly configured
// range, either via the command line or the config file, is honored though,
// as the transaction index is maintained independently of the retained state.
func setTransactionHistory(ctx *cli.Context, cfg *ethconfig.Config) {
	// If user is still using legacy config file with 'TxLookupLimit' configured,
	// copy the value to 'TransactionHistory'.
	if cfg.TransactionHistory == ethconfig.Defaults.TransactionHistory && cfg.TxLookupLimit != ethconfig.Defaults.TxLookupLimit {
		log.Warn("The config option 'TxLookupLimit' is deprecated and will be removed, please use 'TransactionHistory'")
		cfg.TransactionHistory = cfg.TxLookupLimit
	}
	// A value other than the default can only originate from the config file.
	// Note that configuring the default value in the config file can't be told
	// apart from omitting it.
	explicit := cfg.TransactionHistory != ethconfig.Defaults.TransactionHistory
	if ctx.IsSet(TransactionHistoryFlag.Name) {
		cfg.TransactionHistory = ctx.Uint64(TransactionHistoryFlag.Name)
		explicit = true
	} else if ctx.IsSet(TxLookupLimitFlag.Name) {
		log.Warn("The flag --txlookuplimit is deprecated and will be removed, please use --history.transactions")
		cfg.TransactionHistory = ctx.Uint64(TxLookupLimitFlag.Name)
		explicit = true
	}
	if cfg.NoPruning && !explicit {
		cfg.TransactionHistory = 0
		log.Warn("Disabled transaction unindexing for archive node")
	}
}

// SetEthConfig applies eth-related command line flags to the config.
func SetEthConfig(ctx *cli.Context, stack *node.Node, cfg *ethconfig.Config) {
	// Avoid conflicting network flags
	CheckExclusive(ctx, DeveloperFlag, TestnetFlag, RinkebyFlag, GoerliFlag, ClassicFlag, MordorFlag)
	CheckExclusive(ctx, OverrideGenesisFlag, DeveloperFlag, TestnetFlag, RinkebyFlag, GoerliFlag, ClassicFlag, MordorFlag)
	CheckExclusive(ctx, LegacyLightServFlag, LightServeFlag, SyncModeFlag, "light")
	CheckExclusive(ctx, DeveloperFlag, ExternalSignerFlag) // Can't use both ephemeral unlocked and external signer
	var ks *keystore.KeyStore
	if keystores := stack.AccountManager().Backends(keystore.KeyStoreType); len(keystores) > 0 {
		ks = keystores[0].(*keystore.KeyStore)
	}
	setEtherbase(ctx, ks, cfg)
	setGPO(ctx, &cfg.GPO, ctx.String(SyncModeFlag.Name) == "light")
	setTxPool(ctx, &cfg.TxPool)
	setBlobPool(ctx, &cfg.BlobPool)
	setEthash(ctx, cfg)
	setMiner(ctx, &cfg.Miner)

	setBFT(ctx, cfg)
	setIstanbul(ctx, cfg)
	setSportDAO(ctx, cfg)
	setSport(ctx, cfg)

	setRequiredBlocks(ctx, cfg)
	setLes(ctx, cfg)
	setCodeQuality(ctx, cfg)

	cfg.AllowedFutureBlockTime = ctx.Uint64(AllowedFutureBlockTimeFlag.Name) //Quorum

	// Cap the cache allowance and tune the garbage collector against
	// the effective memory limit (cgroup-imposed when running in a
	// container, total system memory otherwise).
	total, source := memlimit.Limit()
	if total > 0 {
		if 32<<(^uintptr(0)>>63) == 32 && total > 2*1024*1024*1024 {
			log.Warn("Lowering memory allowance on 32bit arch", "available", total/1024/1024, "addressable", 2*1024)
			total = 2 * 1024 * 1024 * 1024
		}
		allowance := int(total / 1024 / 1024 / 3)
		if cache := ctx.Int(CacheFlag.Name); cache > allowance {
			log.Warn("Sanitizing cache to Go's GC limits", "source", source, "provided", cache, "updated", allowance)
			ctx.Set(CacheFlag.Name, strconv.Itoa(allowance))
		}
	}
	// Ensure Go's GC ignores the database cache for trigger percentage, unless
	// the operator sets the percentage with --gogc (Smilo keeps its own default).
	cache := ctx.Int(CacheFlag.Name)
	gcPercent := int(math.Max(20, math.Min(300, 300/(float64(cache)/1024))))
	if ctx.IsSet(GOGCFlag.Name) {
		gcPercent = ctx.Int(GOGCFlag.Name)
		log.Info("Setting Go's GC trigger", "percent", gcPercent)
	} else {
		log.Debug("Sanitizing Go's GC trigger", "percent", gcPercent)
	}
	godebug.SetGCPercent(gcPercent)

	if ctx.IsSet(MemoryLimitFlag.Name) {
		memLimit := int64(ctx.Int(MemoryLimitFlag.Name)) * 1024 * 1024
		if total > 0 && memLimit > int64(total) {
			log.Info("Sanitizing memory limit", "provided(MB)", memLimit/1024/1024, "updated(MB)", total/1024/1024)
			memLimit = int64(total)
		}
		if memLimit < 0 {
			log.Warn("Ignoring negative Go memory limit")
		} else {
			log.Info("Setting Go memory limit", "MB", memLimit/1024/1024)
			godebug.SetMemoryLimit(memLimit)
		}
	}

	if ctx.IsSet(SyncModeFlag.Name) {
		cfg.SyncMode = *flags.GlobalTextMarshaler(ctx, SyncModeFlag.Name).(*downloader.SyncMode)
	}

	if ctx.IsSet(CacheFlag.Name) || ctx.IsSet(CacheDatabaseFlag.Name) {
		cfg.DatabaseCache = ctx.Int(CacheFlag.Name) * ctx.Int(CacheDatabaseFlag.Name) / 100
	}
	cfg.DatabaseHandles = MakeDatabaseHandles(ctx.Int(FDLimitFlag.Name))
	if ctx.IsSet(AncientFlag.Name) {
		cfg.DatabaseFreezer = ctx.String(AncientFlag.Name)
	}

	if gcmode := ctx.String(GCModeFlag.Name); gcmode != "full" && gcmode != "archive" {
		Fatalf("--%s must be either 'full' or 'archive'", GCModeFlag.Name)
	}
	if ctx.IsSet(GCModeFlag.Name) {
		cfg.NoPruning = ctx.String(GCModeFlag.Name) == "archive"
	}
	if ctx.IsSet(CacheNoPrefetchFlag.Name) {
		cfg.NoPrefetch = ctx.Bool(CacheNoPrefetchFlag.Name)
	}
	if ctx.IsSet(CachePreimagesFlag.Name) {
		cfg.Preimages = ctx.Bool(CachePreimagesFlag.Name)
	}
	if cfg.NoPruning && !cfg.Preimages {
		cfg.Preimages = true
		log.Info("Enabling recording of key preimages since archive mode is used")
	}
	if ctx.IsSet(StateHistoryFlag.Name) {
		cfg.StateHistory = ctx.Uint64(StateHistoryFlag.Name)
	}
	// The state scheme is resolved against the database by the backend (ParseStateScheme), where the
	// database is opened for writing: here only the flag is read.
	if ctx.IsSet(StateSchemeFlag.Name) {
		cfg.StateScheme = ctx.String(StateSchemeFlag.Name)
	}
	setTransactionHistory(ctx, cfg)
	if ctx.IsSet(LightServeFlag.Name) && cfg.TransactionHistory != 0 {
		log.Warn("LES server cannot serve old transaction status and cannot connect below les/4 protocol version if transaction lookup index is limited")
	}
	if ctx.IsSet(CacheFlag.Name) || ctx.IsSet(CacheTrieFlag.Name) {
		cfg.TrieCleanCache = ctx.Int(CacheFlag.Name) * ctx.Int(CacheTrieFlag.Name) / 100
	}
	if ctx.IsSet(CacheFlag.Name) || ctx.IsSet(CacheGCFlag.Name) {
		cfg.TrieDirtyCache = ctx.Int(CacheFlag.Name) * ctx.Int(CacheGCFlag.Name) / 100
	}
	if ctx.IsSet(CacheFlag.Name) || ctx.IsSet(CacheSnapshotFlag.Name) {
		cfg.SnapshotCache = ctx.Int(CacheFlag.Name) * ctx.Int(CacheSnapshotFlag.Name) / 100
	}
	if ctx.IsSet(CacheLogSizeFlag.Name) {
		cfg.FilterLogCacheSize = ctx.Int(CacheLogSizeFlag.Name)
	}
	if ctx.IsSet(EngineMaxReorgDepthFlag.Name) {
		cfg.EngineMaxReorgDepth = ctx.Uint64(EngineMaxReorgDepthFlag.Name)
	}
	if cfg.EngineMaxReorgDepth != 0 {
		log.Info("Engine API maximum reorg depth", "depth", cfg.EngineMaxReorgDepth)
	} else {
		log.Info("Engine API reorg depth limit disabled")
	}
	if ctx.IsSet(RPCGlobalLogQueryLimit.Name) {
		cfg.LogQueryLimit = ctx.Int(RPCGlobalLogQueryLimit.Name)
	}
	if ctx.IsSet(RPCTxSyncDefaultTimeoutFlag.Name) {
		cfg.TxSyncDefaultTimeout = ctx.Duration(RPCTxSyncDefaultTimeoutFlag.Name)
	}
	if ctx.IsSet(RPCTxSyncMaxTimeoutFlag.Name) {
		cfg.TxSyncMaxTimeout = ctx.Duration(RPCTxSyncMaxTimeoutFlag.Name)
	}
	if ctx.IsSet(RPCGlobalRangeLimitFlag.Name) {
		cfg.RangeLimit = ctx.Uint64(RPCGlobalRangeLimitFlag.Name)
	}
	if !ctx.Bool(SnapshotFlag.Name) || cfg.SnapshotCache == 0 {
		// If snap-sync is requested, this flag is also required
		if cfg.SyncMode == downloader.SnapSync {
			if !ctx.Bool(SnapshotFlag.Name) {
				log.Warn("Snap sync requested, enabling --snapshot")
			}
			if cfg.SnapshotCache == 0 {
				log.Warn("Snap sync requested, resetting --cache.snapshot")
				cfg.SnapshotCache = ctx.Int(CacheFlag.Name) * CacheSnapshotFlag.Value / 100
			}
		} else {
			cfg.TrieCleanCache += cfg.SnapshotCache
			cfg.SnapshotCache = 0 // Disabled
		}
	}
	if ctx.IsSet(DocRootFlag.Name) {
		cfg.DocRoot = ctx.String(DocRootFlag.Name)
	}
	if ctx.IsSet(VMEnableDebugFlag.Name) {
		cfg.EnablePreimageRecording = ctx.Bool(VMEnableDebugFlag.Name)
	}
	if ctx.IsSet(CollectWitnessFlag.Name) {
		cfg.EnableWitnessCollection = ctx.Bool(CollectWitnessFlag.Name)
	}

	if ctx.IsSet(RPCGlobalGasCapFlag.Name) {
		cfg.RPCGasCap = ctx.Uint64(RPCGlobalGasCapFlag.Name)
	}
	if cfg.RPCGasCap != 0 {
		log.Info("Set global gas cap", "cap", cfg.RPCGasCap)
	} else {
		log.Info("Global gas cap disabled")
	}
	if ctx.IsSet(RPCGlobalEVMTimeoutFlag.Name) {
		cfg.RPCEVMTimeout = ctx.Duration(RPCGlobalEVMTimeoutFlag.Name)
	}
	if ctx.IsSet(RPCGlobalTxFeeCapFlag.Name) {
		cfg.RPCTxFeeCap = ctx.Float64(RPCGlobalTxFeeCapFlag.Name)
	}
	if ctx.IsSet(NoDiscoverFlag.Name) {
		cfg.EthDiscoveryURLs, cfg.SnapDiscoveryURLs = []string{}, []string{}
	} else if ctx.IsSet(DNSDiscoveryFlag.Name) {
		urls := ctx.String(DNSDiscoveryFlag.Name)
		if urls == "" {
			cfg.EthDiscoveryURLs = []string{}
		} else {
			cfg.EthDiscoveryURLs = SplitAndTrim(urls)
		}
	}

	// set immutability threshold in config
	params.SetQuorumImmutabilityThreshold(ctx.Int(QuorumImmutabilityThreshold.Name))

	// Override any default configs for hard coded networks.
	switch {
	case ctx.Bool(TestnetFlag.Name):
		if !ctx.IsSet(NetworkIdFlag.Name) {
			cfg.NetworkId = 10
		}
		cfg.Genesis = core.DefaultTestnetGenesisBlock()
		log.Debug("&*&*&*&* Going to setup Default Testnet genesis block", "DefaultTestnetGenesisBlock", core.DefaultTestnetGenesisBlock())
		setDNSDiscoveryDefaults(cfg, params.KnownDNSNetworks[params.TestnetGenesisHash])
	case ctx.Bool(RinkebyFlag.Name):
		log.Warn("")
		log.Warn("--------------------------------------------------------------------------------")
		log.Warn("Please note, Rinkeby has been deprecated. It will still work for the time being,")
		log.Warn("but there will be no further hard-forks shipped for it. Eventually the network")
		log.Warn("will be permanently halted after the other networks transition through the merge")
		log.Warn("and prove stable enough. For the most future proof testnet, choose Sepolia as")
		log.Warn("your replacement environment (--sepolia instead of --rinkeby).")
		log.Warn("--------------------------------------------------------------------------------")
		log.Warn("")

		if !ctx.IsSet(NetworkIdFlag.Name) {
			cfg.NetworkId = 4
		}
		cfg.Genesis = core.DefaultRinkebyGenesisBlock()
		setDNSDiscoveryDefaults(cfg, params.KnownDNSNetworks[params.RinkebyGenesisHash])
	case ctx.Bool(GoerliFlag.Name):
		if !ctx.IsSet(NetworkIdFlag.Name) {
			cfg.NetworkId = 5
		}
		cfg.Genesis = core.DefaultGoerliGenesisBlock()
		setDNSDiscoveryDefaults(cfg, params.KnownDNSNetworks[params.GoerliGenesisHash])
	case ctx.Bool(ClassicFlag.Name):
		setClassicPreset(ctx, cfg, params.ClassicNetworkID, core.DefaultClassicGenesisBlock(), params.ClassicRequiredBlocks, params.ClassicGenesisHash)
	case ctx.Bool(MordorFlag.Name):
		setClassicPreset(ctx, cfg, params.MordorNetworkID, core.DefaultMordorGenesisBlock(), params.MordorRequiredBlocks, params.MordorGenesisHash)
	case ctx.Bool(SportFlag.Name):
		log.Debug("&*&*&*&* Going to setup Default SPORT genesis block")
		if !ctx.IsSet(NetworkIdFlag.Name) {
			cfg.NetworkId = 20080914
		}
		cfg.Genesis = core.DefaultSportGenesisBlock()
		log.Debug("&*&*&*&* Genesis block for SPoRT configuration: ", "cfg.Genesis", cfg.Genesis)
	case ctx.Bool(DeveloperFlag.Name):
		if !ctx.IsSet(NetworkIdFlag.Name) {
			cfg.NetworkId = 1337
		}
		cfg.SyncMode = downloader.FullSync
		cfg.EnablePreimageRecording = true
		// Create new developer account or reuse existing one
		var (
			developer  accounts.Account
			passphrase string
			err        error
		)
		if list := MakePasswordList(ctx); len(list) > 0 {
			// Just take the first value. Although the function returns a possible multiple values and
			// some usages iterate through them as attempts, that doesn't make sense in this setting,
			// when we're definitely concerned with only one account.
			passphrase = list[0]
		}
		// setEtherbase has been called above, configuring the miner address from command line flags.
		if cfg.Miner.Etherbase != (common.Address{}) {
			developer = accounts.Account{Address: cfg.Miner.Etherbase}
		} else if accs := ks.Accounts(); len(accs) > 0 {
			developer = ks.Accounts()[0]
		} else {
			developer, err = ks.NewAccount(passphrase)
			if err != nil {
				Fatalf("Failed to create developer account: %v", err)
			}
		}
		if err := ks.Unlock(developer, passphrase); err != nil {
			Fatalf("Failed to unlock developer account: %v", err)
		}
		log.Info("Using developer account", "address", developer.Address)

		// Create a new developer genesis block or reuse existing one
		cfg.Genesis = core.DeveloperGenesisBlock(uint64(ctx.Int(DeveloperPeriodFlag.Name)), ctx.Uint64(DeveloperGasLimitFlag.Name), developer.Address)
		if ctx.IsSet(DataDirFlag.Name) {
			chaindb := tryMakeReadOnlyDatabase(ctx, stack)
			if rawdb.ReadCanonicalHash(chaindb, 0) != (common.Hash{}) {
				cfg.Genesis = nil // fallback to db content
			}
			chaindb.Close()
		}
		if !ctx.IsSet(MinerGasPriceFlag.Name) {
			cfg.Miner.GasPrice = big.NewInt(1)
		}
	case ctx.String(OverrideGenesisFlag.Name) != "":
		f, err := os.Open(ctx.String(OverrideGenesisFlag.Name))
		if err != nil {
			Fatalf("Failed to read genesis file: %v", err)
		}
		defer f.Close()

		genesis := new(core.Genesis)
		if err := json.NewDecoder(f).Decode(genesis); err != nil {
			Fatalf("Invalid genesis file: %v", err)
		}
		cfg.Genesis = genesis
	default:
		if ctx.Uint64(NetworkIdFlag.Name) == 1 {
			setDNSDiscoveryDefaults(cfg, params.KnownDNSNetworks[params.MainnetGenesisHash])
		}
	}
	if ctx.IsSet(NetworkIdFlag.Name) {
		// Typically it's best to automatically set the network ID to the chainID,
		// by not passing the --networkid flag at all. Emit a warning when set
		// explicitly in case overriding the network ID is not the user's intention.
		id := ctx.Uint64(NetworkIdFlag.Name)
		log.Warn("Setting network ID with command-line flag", "id", id)
		cfg.NetworkId = id
	}
	// Set any dangling config values
	if ctx.String(CryptoKZGFlag.Name) != "gokzg" && ctx.String(CryptoKZGFlag.Name) != "ckzg" {
		Fatalf("--%s flag must be 'gokzg' or 'ckzg'", CryptoKZGFlag.Name)
	}
	if err := kzg4844.SelectCKZG(ctx.String(CryptoKZGFlag.Name) == "ckzg"); err != nil {
		Fatalf("Failed to set KZG library implementation to %s: %v", ctx.String(CryptoKZGFlag.Name), err)
	}

	// VM tracing config.
	if ctx.IsSet(VMTraceFlag.Name) {
		if name := ctx.String(VMTraceFlag.Name); name != "" {
			cfg.VMTrace = name
			cfg.VMTraceJsonConfig = ctx.String(VMTraceJsonConfigFlag.Name)
		}
	}
}

// setDNSDiscoveryDefaults configures DNS discovery with the given URL if
// no URLs are set. An empty URL, for a network without a tree, sets nothing.
// setClassicPreset is the preset of --classic and --mordor: the network id (unless --networkid is given), the genesis, the blocks which
// a peer must have (unless --eth.requiredblocks is given) and the DNS tree of the nodes of the network.
func setClassicPreset(ctx *cli.Context, cfg *ethconfig.Config, networkID uint64, genesis *core.Genesis, required map[uint64]common.Hash, genesisHash common.Hash) {
	if !ctx.IsSet(NetworkIdFlag.Name) {
		cfg.NetworkId = networkID
	}
	cfg.Genesis = genesis
	if cfg.RequiredBlocks == nil {
		cfg.RequiredBlocks = required
	}
	setDNSDiscoveryDefaults(cfg, params.KnownDNSNetworks[genesisHash])
}

func setDNSDiscoveryDefaults(cfg *ethconfig.Config, url string) {
	if cfg.EthDiscoveryURLs != nil || url == "" {
		return
	}
	cfg.EthDiscoveryURLs = []string{url}
}

// RegisterConsensusService starts the consensus network (ACN) of a Tendermint node. A light client
// (no backend) and the other engines have none.
func RegisterConsensusService(stack *node.Node, backend *eth.Smilo, netID uint64) {
	if backend == nil {
		return
	}
	if backend.BlockChain().Config().ZBFT != nil {
		if !backend.BlockChain().Config().ZBFT.EngineTransport() {
			zbftacn.New(stack, backend, netID)
		}
		return
	}
	if backend.BlockChain().Config().Tendermint == nil {
		return
	}
	acn.New(stack, backend, netID)
}

// RegisterEthService adds an Ethereum client to the stack. It returns the backend
// of the node, and the full node if it is not a light client.
func RegisterEthService(stack *node.Node, cfg *ethconfig.Config) (ethapi.Backend, *eth.Smilo) {
	if cfg.SyncMode == downloader.LightSync {
		log.Info("Going to register a Smilo light Client to the stack", "cfg", cfg)
		backend, err := les.New(stack, cfg)
		if err != nil {
			Fatalf("Failed to register the Smilo service: %v", err)
		}
		return backend.ApiBackend, nil
	}
	log.Info("Going to register a Smilo full Client to the stack")
	backend, err := eth.New(stack, cfg, nil)
	if err != nil {
		Fatalf("Failed to register the Smilo service: %v", err)
	}
	if cfg.LightServ > 0 {
		ls, err := les.NewLesServer(backend, cfg)
		if err != nil {
			Fatalf("Failed to create the LES server: %v", err)
		}
		backend.AddLesServer(ls)
		// eth.New registered what the node offers before the light server was there
		stack.RegisterProtocols(ls.Protocols())
		stack.RegisterAPIs(ls.APIs())
	}
	// The Engine API, on the authenticated endpoint, only for a chain which a consensus layer drives after the
	// terminal total difficulty (no chain of go-smilo has one)
	if backend.BlockChain().Config().TerminalTotalDifficulty != nil {
		if err := ethcatalyst.Register(stack, backend); err != nil {
			Fatalf("Failed to register the Engine API: %v", err)
		}
	}
	return backend.APIBackend, backend
}

// RegisterShhService configures Whisper and adds it to the given node.
func RegisterShhService(stack *node.Node, cfg *whisper.Config) {
	if _, err := whisper.New(stack, cfg); err != nil {
		Fatalf("Failed to register the Whisper service: %v", err)
	}
}

// RegisterEthStatsService configures the Ethereum Stats daemon and adds it to the node.
func RegisterEthStatsService(stack *node.Node, backend ethapi.Backend, url string) {
	if err := ethstats.New(stack, backend, backend.Engine(), url); err != nil {
		Fatalf("Failed to register the Ethereum Stats service: %v", err)
	}
}

// RegisterGraphQLService adds the GraphQL API to the node.
func RegisterGraphQLService(stack *node.Node, backend ethapi.Backend, filterSystem *filters.FilterSystem, cfg *node.Config) {
	err := graphql.New(stack, backend, filterSystem, cfg.GraphQLCors, cfg.GraphQLVirtualHosts)
	if err != nil {
		Fatalf("Failed to register the GraphQL service: %v", err)
	}
}

// Quorum
//
// Register plugin manager as a service in geth
func RegisterPluginService(stack *node.Node, cfg *node.Config, skipVerify bool, localVerify bool, publicKey string) {
	if err := cfg.ResolvePluginBaseDir(); err != nil {
		Fatalf("plugins: unable to resolve plugin base dir due to %s", err)
	}
	pluginManager, err := plugin.NewPluginManager(cfg.UserIdent, cfg.Plugins, skipVerify, localVerify, publicKey)
	if err != nil {
		Fatalf("plugins: Failed to register the Plugins service: %v", err)
	}
	stack.SetPluginManager(pluginManager)
	stack.RegisterAPIs(pluginManager.APIs())
	stack.RegisterLifecycle(pluginManager)
	log.Info("plugin service registered")
}

// Configure smart-contract-based permissioning service. It needs the full node.
func RegisterPermissionService(stack *node.Node, ethService *eth.Smilo) {
	permissionConfig, err := permission.ParsePermissionConfig(stack.DataDir())
	if err != nil {
		Fatalf("Failed to register the permission service: loading of %s failed due to %v", params.PERMISSION_MODEL_CONFIG, err)
	}
	// start the permissions management service
	pc, err := permission.NewQuorumPermissionCtrl(stack, &permissionConfig, ethService)
	if err != nil {
		Fatalf("Failed to register the permission service: failed to load the permission contracts as given in %s due to %v", params.PERMISSION_MODEL_CONFIG, err)
	}
	stack.RegisterAPIs(pc.APIs())
	stack.RegisterLifecycle(pc)
	log.Info("permission service registered")
}

// RegisterFilterAPI adds the eth log filtering RPC API to the node.
func RegisterFilterAPI(stack *node.Node, backend ethapi.Backend, ethcfg *ethconfig.Config) *filters.FilterSystem {
	isLightClient := ethcfg.SyncMode == downloader.LightSync
	filterSystem := filters.NewFilterSystem(backend, filters.Config{
		LogCacheSize:  ethcfg.FilterLogCacheSize,
		LogQueryLimit: ethcfg.LogQueryLimit,
		RangeLimit:    ethcfg.RangeLimit,
	})
	stack.RegisterAPIs([]rpc.API{{
		Namespace: "eth",
		Service:   filters.NewFilterAPI(filterSystem, isLightClient),
	}})
	return filterSystem
}

func SetupMetrics(ctx *cli.Context) {
	if metrics.Enabled() {
		log.Info("Enabling metrics collection")

		var (
			enableExport = ctx.Bool(MetricsEnableInfluxDBFlag.Name)
			endpoint     = ctx.String(MetricsInfluxDBEndpointFlag.Name)
			database     = ctx.String(MetricsInfluxDBDatabaseFlag.Name)
			username     = ctx.String(MetricsInfluxDBUsernameFlag.Name)
			password     = ctx.String(MetricsInfluxDBPasswordFlag.Name)
		)

		if enableExport {
			tagsMap := SplitTagsFlag(ctx.String(MetricsInfluxDBTagsFlag.Name))

			interval := ctx.Duration(MetricsInfluxDBIntervalFlag.Name)
			log.Info("Enabling metrics export to InfluxDB", "interval", interval)

			go influxdb.InfluxDBWithTags(metrics.DefaultRegistry, interval, endpoint, database, username, password, "geth.", tagsMap)
		}

		if ctx.IsSet(MetricsHTTPFlag.Name) {
			address := net.JoinHostPort(ctx.String(MetricsHTTPFlag.Name), fmt.Sprintf("%d", ctx.Int(MetricsPortFlag.Name)))
			log.Info("Enabling stand-alone metrics HTTP endpoint", "address", address)
			exp.Setup(address)
		}
	}
}

func SplitTagsFlag(tagsFlag string) map[string]string {
	tags := strings.Split(tagsFlag, ",")
	tagsMap := map[string]string{}

	for _, t := range tags {
		if t != "" {
			kv := strings.SplitN(t, "=", 2)

			if len(kv) == 2 {
				tagsMap[kv[0]] = kv[1]
			}
		}
	}

	return tagsMap
}

// MakeChainDatabase open an LevelDB using the flags passed to the client and will hard crash if it fails.
// tryMakeReadOnlyDatabase try to open the chain database in read-only mode,
// or fallback to write mode if the database is not initialized.
func tryMakeReadOnlyDatabase(ctx *cli.Context, stack *node.Node) ethdb.Database {
	// If the database doesn't exist we need to open it in write-mode to allow
	// the engine to create files.
	readonly := true
	if rawdb.PreexistingDatabase(stack.ResolvePath("chaindata")) == "" {
		readonly = false
	}
	return MakeChainDatabase(ctx, stack, readonly)
}

func MakeChainDatabase(ctx *cli.Context, stack *node.Node, readonly bool) ethdb.Database {
	var (
		cache   = ctx.Int(CacheFlag.Name) * ctx.Int(CacheDatabaseFlag.Name) / 100
		handles = MakeDatabaseHandles(ctx.Int(FDLimitFlag.Name))
	)
	name := "chaindata"
	if ctx.String(SyncModeFlag.Name) == "light" {
		log.Debug("flags.MakeChainDatabase, light, ", "stack", stack)
		name = "lightchaindata"
	}
	chainDb, err := stack.OpenDatabaseWithFreezer(name, cache, handles, ctx.String(AncientFlag.Name), "eth/db/chaindata/", readonly)
	if err != nil {
		Fatalf("Could not open database: %v", err)
	}
	return chainDb
}

func MakeGenesis(ctx *cli.Context) *core.Genesis {
	var genesis *core.Genesis
	switch {
	case ctx.Bool(TestnetFlag.Name):
		genesis = core.DefaultTestnetGenesisBlock()
	case ctx.Bool(RinkebyFlag.Name):
		genesis = core.DefaultRinkebyGenesisBlock()
	case ctx.Bool(GoerliFlag.Name):
		genesis = core.DefaultGoerliGenesisBlock()
	case ctx.Bool(ClassicFlag.Name):
		genesis = core.DefaultClassicGenesisBlock()
	case ctx.Bool(MordorFlag.Name):
		genesis = core.DefaultMordorGenesisBlock()
	case ctx.Bool(SportFlag.Name):
		genesis = core.DefaultSportGenesisBlock()
	case ctx.Bool(DeveloperFlag.Name):
		Fatalf("Developer chains are ephemeral")
	}
	return genesis
}

// MakeChain creates a chain manager from set command line flags.
func MakeChain(ctx *cli.Context, stack *node.Node, useExist, readOnly bool) (chain *core.BlockChain, chainDb ethdb.Database) {
	var (
		config *params.ChainConfig
		err    error
	)
	chainDb = MakeChainDatabase(ctx, stack, false)

	if useExist {
		stored := rawdb.ReadCanonicalHash(chainDb, 0)
		if (stored == common.Hash{}) {
			Fatalf("No existing genesis")
		}
		config = rawdb.ReadChainConfig(chainDb, stored)
	} else {
		triedb := MakeTrieDatabase(ctx, chainDb, ctx.Bool(CachePreimagesFlag.Name), false)
		config, _, err = core.SetupGenesisBlock(chainDb, triedb, MakeGenesis(ctx))
		triedb.Close()
		if err != nil {
			Fatalf("%v", err)
		}
	}

	var engine consensus.Engine
	if config.Clique != nil {
		engine = clique.New(config.Clique, chainDb)
	} else {
		// no seal is checked: go-smilo has no proof of work (as go-ethereum since 1.12.0)
		engine = ethash.NewFaker()
	}
	if gcmode := ctx.String(GCModeFlag.Name); gcmode != "full" && gcmode != "archive" {
		Fatalf("--%s must be either 'full' or 'archive'", GCModeFlag.Name)
	}
	scheme, err := ParseStateScheme(ctx, chainDb)
	if err != nil {
		Fatalf("%v", err)
	}
	cache := &core.CacheConfig{
		TrieCleanLimit:      ethconfig.Defaults.TrieCleanCache,
		TrieCleanNoPrefetch: ctx.Bool(CacheNoPrefetchFlag.Name),
		TrieDirtyLimit:      ethconfig.Defaults.TrieDirtyCache,
		TrieDirtyDisabled:   ctx.String(GCModeFlag.Name) == "archive",
		TrieTimeLimit:       ethconfig.Defaults.TrieTimeout,
		SnapshotLimit:       ethconfig.Defaults.SnapshotCache,
		Preimages:           ctx.Bool(CachePreimagesFlag.Name),
		StateScheme:         scheme,
		StateHistory:        ctx.Uint64(StateHistoryFlag.Name),
	}
	if cache.TrieDirtyDisabled && !cache.Preimages {
		cache.Preimages = true
		log.Info("Enabling recording of key preimages since archive mode is used")
	}
	if !ctx.Bool(SnapshotFlag.Name) {
		cache.SnapshotLimit = 0 // Disabled
	} else if ctx.IsSet(CacheFlag.Name) || ctx.IsSet(CacheSnapshotFlag.Name) {
		cache.SnapshotLimit = ctx.Int(CacheFlag.Name) * ctx.Int(CacheSnapshotFlag.Name) / 100
	}
	if ctx.IsSet(CacheFlag.Name) || ctx.IsSet(CacheTrieFlag.Name) {
		cache.TrieCleanLimit = ctx.Int(CacheFlag.Name) * ctx.Int(CacheTrieFlag.Name) / 100
	}
	if ctx.IsSet(CacheFlag.Name) || ctx.IsSet(CacheGCFlag.Name) {
		cache.TrieDirtyLimit = ctx.Int(CacheFlag.Name) * ctx.Int(CacheGCFlag.Name) / 100
	}
	vmcfg := vm.Config{
		EnablePreimageRecording: ctx.Bool(VMEnableDebugFlag.Name),
		EnableWitnessCollection: ctx.Bool(CollectWitnessFlag.Name),
	}
	if ctx.IsSet(VMTraceFlag.Name) {
		if name := ctx.String(VMTraceFlag.Name); name != "" {
			config := json.RawMessage(ctx.String(VMTraceJsonConfigFlag.Name))
			t, err := tracers.LiveDirectory.New(name, config)
			if err != nil {
				Fatalf("Failed to create tracer %q: %v", name, err)
			}
			vmcfg.Tracer = t
		}
	}
	// Disable transaction indexing/unindexing by default.
	chain, err = core.NewBlockChain(chainDb, cache, config, engine, vmcfg, nil, nil, backends.NewInternalBackend(nil), log.Root())
	if err != nil {
		Fatalf("Can't create BlockChain: %v", err)
	}

	return chain, chainDb
}

// MakeConsolePreloads retrieves the absolute paths for the console JavaScript
// scripts to preload before starting.
func MakeConsolePreloads(ctx *cli.Context) []string {
	// Skip preloading if there's nothing to preload
	if ctx.String(PreloadJSFlag.Name) == "" {
		return nil
	}
	// Otherwise resolve absolute paths and return them
	var preloads []string

	for _, file := range strings.Split(ctx.String(PreloadJSFlag.Name), ",") {
		preloads = append(preloads, strings.TrimSpace(file))
	}
	return preloads
}

// ParseStateScheme resolves scheme identifier from CLI flag. If the provided
// state scheme is not compatible with the one of persistent scheme, an error
// will be returned.
//
//   - none: use the scheme consistent with persistent state, or fallback
//     to hash-based scheme if state is empty.
//   - hash: use hash-based scheme or error out if not compatible with
//     persistent state scheme.
//   - path: use path-based scheme or error out if not compatible with
//     persistent state scheme. go-smilo does not run the path-based scheme
//     yet, so it is an error in any case (see ethconfig.CheckStateScheme).
func ParseStateScheme(ctx *cli.Context, disk ethdb.Database) (string, error) {
	scheme, err := rawdb.ParseStateScheme(ctx.String(StateSchemeFlag.Name), disk)
	if err != nil {
		return "", err
	}
	return ethconfig.CheckStateScheme(scheme)
}

// MakeTrieDatabase constructs a trie database based on the configured scheme.
func MakeTrieDatabase(ctx *cli.Context, disk ethdb.Database, preimage bool, readOnly bool) *triedb.Database {
	config := &triedb.Config{
		Preimages: preimage,
	}
	scheme, err := ParseStateScheme(ctx, disk)
	if err != nil {
		Fatalf("%v", err)
	}
	if scheme == rawdb.HashScheme {
		// Read-only mode is not implemented in hash mode,
		// ignore the parameter silently. TODO(rjl493456442)
		// please config it if read mode is implemented.
		config.HashDB = hashdb.Defaults
		return triedb.NewDatabase(disk, config)
	}
	if readOnly {
		config.PathDB = pathdb.ReadOnly
	} else {
		config.PathDB = pathdb.Defaults
	}
	return triedb.NewDatabase(disk, config)
}
