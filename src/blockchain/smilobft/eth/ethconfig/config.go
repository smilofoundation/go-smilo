// Copyright 2021 The go-ethereum Authors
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

// Package ethconfig contains the configuration of the ETH and LES protocols.
package ethconfig

import (
	"errors"
	"fmt"
	"math/big"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"time"

	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	"go-smilo/src/blockchain/smilobft/consensus/sportdao"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/config"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/txpool/blobpool"

	"go-smilo/src/blockchain/smilobft/miner"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"

	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	"go-smilo/src/blockchain/smilobft/consensus/sport"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/txpool/legacypool"
	"go-smilo/src/blockchain/smilobft/eth/downloader"
	"go-smilo/src/blockchain/smilobft/eth/gasprice"
	"go-smilo/src/blockchain/smilobft/params"
)

// FullNodeGPO contains default gasprice oracle settings for full node.
var FullNodeGPO = gasprice.Config{
	Blocks:     20,
	Percentile: 60,
	MaxPrice:   gasprice.DefaultMaxPrice,
	// IgnorePrice stays unset: the oracle then uses gasprice.DefaultIgnorePrice, and the config file
	// has no new key (the release before refuses a key it does not know). The same for the limits of
	// the fee history: 0 is no limit, and a zero is not written to the config file.
}

// LightClientGPO contains default gasprice oracle settings for light client.
var LightClientGPO = gasprice.Config{
	Blocks:           2,
	Percentile:       60,
	MaxHeaderHistory: 300,
	MaxBlockHistory:  5,
	MaxPrice:         gasprice.DefaultMaxPrice,
}

// Defaults contains default settings for use on the Smilo main net.
var Defaults = Config{
	// go-ethereum 1.10.4 flips this to snap sync. Snap sync of go-smilo's six-field accounts has only run in
	// unit tests, so the default stays fast sync; --syncmode snap is there for who wants it.
	SyncMode: downloader.SnapSync,
	Ethash: ethash.Config{
		CacheDir:         "ethash",
		CachesInMem:      2,
		CachesOnDisk:     3,
		CachesLockMmap:   false,
		DatasetsInMem:    1,
		DatasetsOnDisk:   2,
		DatasetsLockMmap: false,
	},
	NetworkId:               20080914,
	TxLookupLimit:           2350000,
	TransactionHistory:      2350000,
	StateHistory:            params.FullImmutabilityThreshold,
	LightPeers:              100,
	UltraLightFraction:      75,
	DatabaseCache:           768,
	TrieCleanCache:          154,
	TrieCleanCacheJournal:   "triecache",
	TrieCleanCacheRejournal: 60 * time.Minute,
	TrieDirtyCache:          256,
	TrieTimeout:             60 * time.Minute,
	SnapshotCache:           102,
	FilterLogCacheSize:      32,
	LogQueryLimit:           1000,
	Miner: miner.Config{
		GasFloor: 190000000,
		GasCeil:  230000000,
		GasPrice: big.NewInt(params.GWei / 1000),
		Recommit: 3 * time.Second,
	},
	TxPool:        legacypool.DefaultConfig,
	BlobPool:      blobpool.DefaultConfig,
	GPO:           FullNodeGPO,
	RPCEVMTimeout: 5 * time.Second,
	RPCTxFeeCap:   1, // 1 coin

	EngineMaxReorgDepth: 32,

	TxSyncDefaultTimeout: 20 * time.Second,
	TxSyncMaxTimeout:     1 * time.Minute,
	RangeLimit:           0,

	Sport:    *sport.DefaultConfig,
	Istanbul: *istanbul.DefaultConfig,
}

func init() {
	home := os.Getenv("HOME")
	if home == "" {
		if user, err := user.Current(); err == nil {
			home = user.HomeDir
		}
	}
	if runtime.GOOS == "darwin" {
		Defaults.Ethash.DatasetDir = filepath.Join(home, "Library", "Ethash")
	} else if runtime.GOOS == "windows" {
		localappdata := os.Getenv("LOCALAPPDATA")
		if localappdata != "" {
			Defaults.Ethash.DatasetDir = filepath.Join(localappdata, "Ethash")
		} else {
			Defaults.Ethash.DatasetDir = filepath.Join(home, "AppData", "Local", "Ethash")
		}
	} else {
		Defaults.Ethash.DatasetDir = filepath.Join(home, ".ethash")
	}
}

//go:generate go run github.com/fjl/gencodec -type Config -formats toml -out gen_config.go

// Config contains configuration options for ETH and LES protocols.
type Config struct {
	// The genesis block, which is inserted if the database is empty.
	// If nil, the Ethereum main net block is used.
	Genesis *core.Genesis `toml:",omitempty"`

	// Network ID separates blockchains on the peer-to-peer networking level. When left
	// zero, the chain ID is used as network ID.
	NetworkId uint64
	SyncMode  downloader.SyncMode

	// This can be set to list of enrtree:// URLs which will be queried for
	// nodes to connect to.
	EthDiscoveryURLs  []string
	SnapDiscoveryURLs []string

	// DiscoveryURLs is the key of the config files of releases before go-smilo 1.10.0:
	// they are the URLs of the DNS discovery of the eth protocol, and are read as such.
	DiscoveryURLs []string `toml:",omitempty"`

	NoPruning  bool // Whether to disable pruning and flush everything to disk
	NoPrefetch bool // Whether to disable prefetching and only load state on demand

	// Deprecated, use 'TransactionHistory' instead.
	TxLookupLimit      uint64 `toml:",omitempty"` // The maximum number of blocks from head whose tx indices are reserved.
	TransactionHistory uint64 `toml:",omitempty"` // The maximum number of blocks from head whose tx indices are reserved.
	StateHistory       uint64 `toml:",omitempty"` // The maximum number of blocks from head whose state histories are reserved.

	// State scheme represents the scheme used to store ethereum states and trie
	// nodes on top. It can be 'hash', 'path', or none which means use the scheme
	// consistent with persistent state.
	StateScheme string `toml:",omitempty"`

	// RequiredBlocks is a set of block number -> hash mappings which must be in the
	// canonical chain of all remote peers. Setting the option makes geth verify the
	// presence of these blocks for every new peer connection.
	RequiredBlocks map[uint64]common.Hash `toml:"-"`

	// Light client options
	LightServ    int `toml:",omitempty"` // Maximum percentage of time allowed for serving LES requests
	LightIngress int `toml:",omitempty"` // Incoming bandwidth limit for light servers
	LightEgress  int `toml:",omitempty"` // Outgoing bandwidth limit for light servers
	LightPeers   int `toml:",omitempty"` // Maximum number of LES client peers

	// Ultra Light client options
	UltraLightServers      []string `toml:",omitempty"` // List of trusted ultra light servers
	UltraLightFraction     int      `toml:",omitempty"` // Percentage of trusted servers to accept an announcement
	UltraLightOnlyAnnounce bool     `toml:",omitempty"` // Whether to only announce headers, or also serve them

	// Database options
	SkipBcVersionCheck bool `toml:"-"`
	DatabaseHandles    int  `toml:"-"`
	DatabaseCache      int
	DatabaseFreezer    string

	TrieCleanCache          int
	TrieCleanCacheJournal   string        `toml:",omitempty"` // Deprecated, no effect (go-ethereum 1.12): kept so that the configuration files load
	TrieCleanCacheRejournal time.Duration `toml:",omitempty"` // Deprecated, no effect (go-ethereum 1.12): kept so that the configuration files load
	TrieDirtyCache          int
	TrieTimeout             time.Duration
	SnapshotCache           int
	Preimages               bool

	// This is the number of blocks for which logs will be cached in the filter system.
	FilterLogCacheSize int

	// This is the maximum number of addresses or topics allowed in filter criteria
	// for eth_getLogs.
	LogQueryLimit int

	// Mining options
	Miner miner.Config

	// Ethash options
	Ethash ethash.Config

	// Istanbul options
	Istanbul istanbul.Config

	// SportDAO options
	SportDAO sportdao.Config

	// Tendermint options
	Tendermint config.Config

	// Transaction pool options
	TxPool legacypool.Config

	// Blob transaction pool (EIP-4844): it only runs for a chain with the Cancun fork in its configuration
	BlobPool blobpool.Config

	// Gas Price Oracle options
	GPO gasprice.Config

	// Enables tracking of SHA3 preimages in the VM
	EnablePreimageRecording bool

	EnableNodePermissionFlag bool
	// Sport options
	Sport sport.Config

	// Enables prefetching trie nodes for read operations too
	EnableWitnessCollection bool `toml:"-"`

	// Enables VM tracing
	VMTrace           string
	VMTraceJsonConfig string

	// Miscellaneous options
	DocRoot                string `toml:"-"`
	AllowedFutureBlockTime uint64 //Quorum

	// RPCGasCap is the global gas cap for eth-call variants.
	RPCGasCap uint64

	// RPCEVMTimeout is the global timeout for eth-call (the flag --rpc.evmtimeout sets it; it is not
	// a key of the config file: the release before refuses a key it does not know).
	RPCEVMTimeout time.Duration `toml:"-"`

	// RPCTxFeeCap is the global transaction fee (price * gas limit) cap for
	// send-transaction variants. The unit is ether.
	RPCTxFeeCap float64

	// EngineMaxReorgDepth is the maximum depth the chain head can be rewound
	// to an already-canonical ancestor by engine API forkchoiceUpdated calls
	// (0 = no limit).
	EngineMaxReorgDepth uint64

	// Checkpoint is a hardcoded checkpoint which can be nil.
	Checkpoint *params.TrustedCheckpoint `toml:",omitempty"`

	// CheckpointOracle is the configuration for checkpoint oracle.
	CheckpointOracle *params.CheckpointOracleConfig `toml:",omitempty"`

	PowMode               Mode
	SolcPath              string
	SmiloCodeAnalysisPath string

	// Istanbul block override (TODO: remove after the fork)
	OverrideIstanbul *big.Int `toml:",omitempty"`

	// MuirGlacier block override (TODO: remove after the fork)
	OverrideMuirGlacier *big.Int `toml:",omitempty"`

	// Berlin block override (TODO: remove after the fork)
	OverrideLondon *big.Int `toml:",omitempty"`

	// OverrideCancun (TODO: remove after the fork)
	OverrideCancun *uint64 `toml:",omitempty"`

	// OverridePrague (TODO: remove after the fork)
	OverridePrague *uint64 `toml:",omitempty"`

	// EIP-7966: eth_sendRawTransactionSync timeouts
	TxSyncDefaultTimeout time.Duration `toml:",omitempty"`
	TxSyncMaxTimeout     time.Duration `toml:",omitempty"`

	// RangeLimit restricts the maximum range (end - start) for range queries.
	RangeLimit uint64 `toml:",omitempty"`
}

type Mode uint

const (
	ModeNormal Mode = iota
	ModeShared
	ModeTest
	ModeFake
	ModeFullFake
)

type configMarshaling struct {
	MinerExtraData hexutil.Bytes
}

// ErrPathSchemeNotSupported is the error of the path-based state scheme, which go-smilo does not run yet.
var ErrPathSchemeNotSupported = errors.New("the path-based state scheme is not supported by go-smilo yet (the private state has its own state database, " +
	"and the consensus engines and the tracers read historical state which the scheme does not keep): use the hash-based scheme (--state.scheme=hash)")

// CheckStateScheme returns the state scheme when go-smilo can run it. The trie database and the path-based
// scheme are in the tree (go-ethereum 1.13.0), but only the hash-based scheme is selectable.
func CheckStateScheme(scheme string) (string, error) {
	switch scheme {
	case "", rawdb.HashScheme:
		return rawdb.HashScheme, nil
	case rawdb.PathScheme:
		return "", ErrPathSchemeNotSupported
	}
	return "", fmt.Errorf("unknown state scheme %q, use %q", scheme, rawdb.HashScheme)
}
