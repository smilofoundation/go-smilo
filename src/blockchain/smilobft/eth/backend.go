// Copyright 2014 The go-ethereum Authors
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

// Package eth implements the Smilo protocol.
package eth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go-smilo/src/blockchain/smilobft/triedb"
	"go-smilo/src/blockchain/smilobft/triedb/hashdb"
	"math"
	"math/big"
	"runtime"
	"sync"
	"time"

	"github.com/ethereum/go-ethereum/event"

	"go-smilo/src/blockchain/smilobft/accounts/abi/bind"
	"go-smilo/src/blockchain/smilobft/cmn"
	"go-smilo/src/blockchain/smilobft/consensus/istanbul"
	istanbulBackend "go-smilo/src/blockchain/smilobft/consensus/istanbul/backend"
	hotstuffBackend "go-smilo/src/blockchain/smilobft/consensus/hotstuff/backend"
	fastHSBackend "go-smilo/src/blockchain/smilobft/consensus/fasthotstuff"
	jolteonBackend "go-smilo/src/blockchain/smilobft/consensus/jolteon"
	chainedHSBackend "go-smilo/src/blockchain/smilobft/consensus/chainedhotstuff"
	zbftBackend "go-smilo/src/blockchain/smilobft/consensus/zbft/backend"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/rules"
	"go-smilo/src/blockchain/smilobft/consensus/zbft/staking"
	zbftConfig "go-smilo/src/blockchain/smilobft/consensus/zbft/config"
	zbftEvents "go-smilo/src/blockchain/smilobft/consensus/zbft/events"
	"go-smilo/src/blockchain/smilobft/consensus/ethash"
	monadBackend "go-smilo/src/blockchain/smilobft/consensus/monadbft"
	raftBackend "go-smilo/src/blockchain/smilobft/consensus/raft"
	qbftBackend "go-smilo/src/blockchain/smilobft/consensus/qbft/backend"
	"go-smilo/src/blockchain/smilobft/consensus/sportdao"
	tendermintBackend "go-smilo/src/blockchain/smilobft/consensus/tendermint/backend"
	"go-smilo/src/blockchain/smilobft/p2p/enode"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"github.com/ethereum/go-ethereum/rlp"

	"go-smilo/src/blockchain/smilobft/rpc"

	"go-smilo/src/blockchain/smilobft/accounts"
	"go-smilo/src/blockchain/smilobft/accounts/abi/bind/backends"
	"go-smilo/src/blockchain/smilobft/consensus"
	"go-smilo/src/blockchain/smilobft/consensus/beacon"
	"go-smilo/src/blockchain/smilobft/consensus/clique"
	"go-smilo/src/blockchain/smilobft/consensus/sport"
	smiloBackend "go-smilo/src/blockchain/smilobft/consensus/sport/backend"
	smiloDAOBackend "go-smilo/src/blockchain/smilobft/consensus/sportdao/backend"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/accountability"
	tendermintcore "go-smilo/src/blockchain/smilobft/consensus/tendermint/core"
	"go-smilo/src/blockchain/smilobft/consensus/tendermint/events"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/bloombits"
	"go-smilo/src/blockchain/smilobft/core/rawdb"
	"go-smilo/src/blockchain/smilobft/core/state/pruner"
	"go-smilo/src/blockchain/smilobft/core/txpool"
	"go-smilo/src/blockchain/smilobft/core/txpool/blobpool"
	"go-smilo/src/blockchain/smilobft/core/txpool/legacypool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/core/vm"
	"go-smilo/src/blockchain/smilobft/eth/downloader"
	"go-smilo/src/blockchain/smilobft/eth/ethconfig"
	"go-smilo/src/blockchain/smilobft/eth/gasprice"
	"go-smilo/src/blockchain/smilobft/eth/protocols/eth"
	"go-smilo/src/blockchain/smilobft/eth/protocols/snap"
	"go-smilo/src/blockchain/smilobft/eth/tracers"
	"go-smilo/src/blockchain/smilobft/ethdb"
	"go-smilo/src/blockchain/smilobft/internal/ethapi"
	"go-smilo/src/blockchain/smilobft/internal/shutdowncheck"
	"go-smilo/src/blockchain/smilobft/miner"
	"go-smilo/src/blockchain/smilobft/node"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/params"
)

const (
	maxFullMeshPeers = 20
)

// Config contains the configuration options of the ETH protocol.
// Deprecated: use ethconfig.Config instead.
type Config = ethconfig.Config

// DefaultConfig contains default settings for use on the Smilo main net.
// Deprecated: use ethconfig.Defaults instead.
var DefaultConfig = ethconfig.Defaults

type LesServer interface {
	Start(srvr *p2p.Server)
	Stop()
	APIs() []rpc.API
	Protocols() []p2p.Protocol
	SetBloomBitsIndexer(bbIndexer *core.ChainIndexer)
	SetContractBackend(bind.ContractBackend)
}

// Smilo implements the Smilo full node service.
type Smilo struct {
	config      *ethconfig.Config
	chainConfig *params.ChainConfig
	log         log.Logger

	// the fault detector of the Tendermint chains (Autonity 0.12.0)
	accountability *accountability.FaultDetector

	p2pServer        *p2p.Server
	topologySelector networkTopology
	consensusServer  *p2p.Server

	// Handlers
	txPool *txpool.TxPool

	blockchain         *core.BlockChain
	handler            *handler
	dropper            *dropper
	merger             *consensus.Merger // The manager for the eth1/2 transition
	lesServer          LesServer
	ethDialCandidates  enode.Iterator
	snapDialCandidates enode.Iterator

	// DB interfaces
	chainDb ethdb.Database // Block chain database

	eventMux       *cmn.TypeMux
	engine         consensus.Engine
	accountManager *accounts.Manager

	bloomRequests     chan chan *bloombits.Retrieval // Channel receiving bloom data retrieval requests
	bloomIndexer      *core.ChainIndexer             // Bloom indexer operating during block imports
	closeBloomHandler chan struct{}

	APIBackend *EthAPIBackend

	miner     *miner.Miner
	gasPrice  *big.Int
	etherbase common.Address

	// the address of the node key: the validator of a BFT chain (the fault detector signs with it)
	address common.Address

	networkID     uint64
	netRPCService *ethapi.NetAPI

	lock sync.RWMutex // Protects the variadic fields (e.g. gas price and etherbase)
	//protocol Protocol

	glienickeCh  chan core.WhitelistEvent
	glienickeSub event.Subscription

	// Tendermint (Autonity 0.10.1): the node mines while it is in the committee
	chainHeadCh  chan core.ChainHeadEvent
	chainHeadSub event.Subscription

	shutdownTracker *shutdowncheck.ShutdownTracker // Tracks if and when the node has shutdown ungracefully
}

func (s *Smilo) ChainConfig() *params.ChainConfig {
	return s.chainConfig
}

func (s *Smilo) AddLesServer(ls LesServer) {
	s.lesServer = ls
	ls.SetBloomBitsIndexer(s.bloomIndexer)
}

// SetClient sets a rpc client which connecting to our local node.
func (s *Smilo) SetContractBackend(backend bind.ContractBackend) {
	// Pass the rpc client to les server if it is enabled.
	if s.lesServer != nil {
		s.lesServer.SetContractBackend(backend)
	}
}

// New creates a new Smilo object (including the
// initialisation of the common Smilo object)
func New(stack *node.Node, config *ethconfig.Config, cons func(basic consensus.Engine) consensus.Engine) (*Smilo, error) {
	log.Info("$$$$$$$ Going to create a new Smilo backend config object ")
	// Ensure configuration values are compatible and sane
	if config.SyncMode == downloader.LightSync {
		return nil, errors.New("can't run eth.Smilo in light sync mode, use les.LightEthereum")
	}

	if !config.SyncMode.IsValid() {
		return nil, fmt.Errorf("invalid sync mode %d", config.SyncMode)
	}
	if config.Miner.GasPrice == nil || config.Miner.GasPrice.Cmp(common.Big0) <= 0 {
		stack.Logger().Warn("Sanitizing invalid miner gas price", "provided", config.Miner.GasPrice, "updated", ethconfig.Defaults.Miner.GasPrice)
		config.Miner.GasPrice = new(big.Int).Set(ethconfig.Defaults.Miner.GasPrice)
	}
	if config.NoPruning && config.TrieDirtyCache > 0 {
		if config.SnapshotCache > 0 {
			config.TrieCleanCache += config.TrieDirtyCache * 3 / 5
			config.SnapshotCache += config.TrieDirtyCache * 2 / 5
		} else {
			config.TrieCleanCache += config.TrieDirtyCache
		}
		config.TrieDirtyCache = 0
	}
	stack.Logger().Info("Allocated trie memory caches", "clean", common.StorageSize(config.TrieCleanCache)*1024*1024, "dirty", common.StorageSize(config.TrieDirtyCache)*1024*1024)

	// Assemble the Smilo object
	chainDb, err := stack.OpenDatabaseWithFreezer("chaindata", config.DatabaseCache, config.DatabaseHandles, config.DatabaseFreezer, "eth/db/chaindata/", false)
	if err != nil {
		return nil, err
	}
	// The state scheme: go-smilo runs the hash-based scheme only (the path-based one is in the tree, and
	// refused here, see ethconfig.CheckStateScheme).
	scheme, err := rawdb.ParseStateScheme(config.StateScheme, chainDb)
	if err != nil {
		return nil, err
	}
	if scheme, err = ethconfig.CheckStateScheme(scheme); err != nil {
		return nil, err
	}
	config.StateScheme = scheme
	// The genesis block is written with the preimages of its accounts. The trie database is the one of the
	// scheme, and is closed once the genesis is in the database: the chain opens its own.
	genesisTriedb := triedb.NewDatabase(chainDb, &triedb.Config{Preimages: true, HashDB: hashdb.Defaults})
	chainConfig, genesisHash, genesisErr := core.SetupGenesisBlockWithOverride(chainDb, genesisTriedb, config.Genesis, &core.ChainOverrides{OverrideLondon: config.OverrideLondon, OverrideCancun: config.OverrideCancun, OverridePrague: config.OverridePrague})
	genesisTriedb.Close()
	if _, ok := genesisErr.(*params.ConfigCompatError); genesisErr != nil && !ok {
		return nil, genesisErr
	}
	log.Info("Initialised chain configuration", "chainConfig", chainConfig, "config", config)

	// a ZBFT chain needs the headers of its history (the committee of an old epoch is in its epoch header): a database which lost
	// some does not start
	if err := checkZBFTHistory(chainDb, chainConfig); err != nil {
		return nil, err
	}

	// changes to manipulate the chain id for migration from 2.0.2 and below version to 2.0.3
	// version of Quorum  - this is applicable for v2.0.3 onwards
	if chainConfig.IsSmilo {
		if (chainConfig.ChainID != nil && chainConfig.ChainID.Int64() == 1) || config.NetworkId == 1 {
			return nil, errors.New("cannot have chain id or network id as 1")
		}
	}

	if !core.GetIsSmiloEIP155Activated(chainDb) && chainConfig.ChainID != nil {
		//Upon starting the node, write the flag to disallow changing ChainID/EIP155 block after HF
		core.WriteSmiloEIP155Activation(chainDb)
	}

	var (
		vmConfig = vm.Config{
			EnablePreimageRecording: config.EnablePreimageRecording,
			EnableWitnessCollection: config.EnableWitnessCollection,
		}
		cacheConfig = &core.CacheConfig{
			TrieCleanLimit: config.TrieCleanCache,
			TrieDirtyLimit: config.TrieDirtyCache,
			TrieTimeLimit:  config.TrieTimeout,
			SnapshotLimit:  config.SnapshotCache,
			Preimages:      config.Preimages,
			StateHistory:   config.StateHistory,
			StateScheme:    config.StateScheme,
		}
	)
	// The consensus engines run the contracts of the chain (Autonity) for the blocks, outside of any
	// transaction: they get the config without the live tracer, the same as core/default_evm_provider.go does for the contract calls.
	engineVMConfig := vmConfig
	if config.VMTrace != "" {
		traceConfig := json.RawMessage("{}")
		if config.VMTraceJsonConfig != "" {
			traceConfig = json.RawMessage(config.VMTraceJsonConfig)
		}
		t, err := tracers.LiveDirectory.New(config.VMTrace, traceConfig)
		if err != nil {
			return nil, fmt.Errorf("failed to create tracer %s: %v", config.VMTrace, err)
		}
		vmConfig.Tracer = t
	}

	// The event mux is shared between the consensus engine and the fault detector such that both of them
	// receive the messages from the p2p protocol manager layer, and so is the store of the consensus messages.
	evMux := new(cmn.TypeMux)
	msgStore := tendermintcore.NewMsgStore()
	// the messages which the engine gives to the fault detector (the fault detector needs the old and the new ones,
	// so the channel has a double buffer)
	afdDispatchCh := make(chan events.MessageEventer, 10000)
	consEngine, err := CreateConsensusEngine(stack, chainConfig, config, config.Miner.Notify, config.Miner.Noverify, chainDb, &engineVMConfig, evMux, msgStore, afdDispatchCh)
	if err != nil {
		return nil, err
	}
	// A chain with a terminal total difficulty is driven by a consensus layer after it: wrap the engine (never for
	// the BFT engines, and never for a chain without one).
	consEngine = beacon.Wrap(chainConfig, consEngine)
	if cons != nil {
		consEngine = cons(consEngine)
	}

	// Try to recover offline state pruning only in hash-based.
	if scheme == rawdb.HashScheme {
		if err := pruner.RecoverPruning(stack.ResolvePath(""), chainDb); err != nil {
			log.Error("Failed to recover state", "error", err)
		}
	}
	nodeKey, _ := stack.Config().AutonityKeys()
	// A network id of zero is the chain id (go-ethereum 1.13.5). The default of go-smilo is not zero.
	networkID := config.NetworkId
	if networkID == 0 {
		networkID = chainConfig.ChainID.Uint64()
	}
	eth := &Smilo{
		config:            config,
		chainDb:           chainDb,
		chainConfig:       chainConfig,
		log:               stack.Logger(),
		eventMux:          stack.EventMux(),
		accountManager:    stack.AccountManager(),
		p2pServer:         stack.Server(),
		topologySelector:  NewGraphTopology(maxFullMeshPeers),
		consensusServer:   stack.ConsensusServer(),
		engine:            consEngine,
		merger:            consensus.NewMerger(chainDb),
		closeBloomHandler: make(chan struct{}),
		networkID:         networkID,
		gasPrice:          config.Miner.GasPrice,
		etherbase:         config.Miner.Etherbase,
		address:           crypto.PubkeyToAddress(nodeKey.PublicKey),
		bloomRequests:     make(chan chan *bloombits.Retrieval),
		bloomIndexer:      core.NewBloomIndexer(chainDb, params.BloomBitsBlocks, params.BloomConfirms),
		glienickeCh:       make(chan core.WhitelistEvent),
		chainHeadCh:       make(chan core.ChainHeadEvent, 10),
		shutdownTracker:   shutdowncheck.NewShutdownTracker(chainDb),
	}

	//// Quorum: Set protocol Name/Version
	//if chainConfig.IsSmilo {
	//	quorumProtocol := eth.engine.Protocol()
	//	protocolName = quorumProtocol.Name
	//	ProtocolVersions = quorumProtocol.Versions
	//}

	// force to set the etherbase to node key address
	if chainConfig.Istanbul != nil || chainConfig.SportDAO != nil || chainConfig.Tendermint != nil || chainConfig.Sport != nil || chainConfig.QBFT != nil || chainConfig.HotStuff != nil || chainConfig.Raft != nil || chainConfig.Jolteon != nil || chainConfig.ChainedHotStuff != nil || chainConfig.MonadBFT != nil || chainConfig.FastHotStuff != nil || chainConfig.ZBFT != nil {
		log.Info("force to set the etherbase to node key address")
		eth.etherbase = crypto.PubkeyToAddress(stack.GetNodeKey().PublicKey)
	}

	//if h, ok := eth.engine.(consensus.Handler); ok {
	//	protocolName, extraMsgCodes := h.Protocol()
	//	eth.protocol.Name = protocolName
	//	eth.protocol.Versions = ProtocolVersions
	//	eth.protocol.Lengths = make([]uint64, len(protocolLengths))
	//	for i := range eth.protocol.Lengths {
	//		eth.protocol.Lengths[i] = protocolLengths[uint(i)] + extraMsgCodes
	//	}
	//} else {
	//	eth.protocol = EthDefaultProtocol
	//}

	bcVersion := rawdb.ReadDatabaseVersion(chainDb)
	var dbVer = "<nil>"
	if bcVersion != nil {
		dbVer = fmt.Sprintf("%d", *bcVersion)
	}
	log.Info("Initialising protocol", "network", networkID, "dbversion", dbVer)

	if !config.SkipBcVersionCheck {
		if bcVersion != nil && *bcVersion > core.BlockChainVersion {
			return nil, fmt.Errorf("database version is v%d, Geth %s only supports v%d", *bcVersion, params.VersionWithMeta, core.BlockChainVersion)
		} else if bcVersion == nil || *bcVersion < core.BlockChainVersion {
			if bcVersion != nil { // only print warning on upgrade, not on init
				eth.log.Warn("Upgrade blockchain database version", "from", dbVer, "to", core.BlockChainVersion)
			}
			rawdb.WriteDatabaseVersion(chainDb, core.BlockChainVersion)
		}
	}

	txSender := new(func(signedTx *types.Transaction) error)
	eth.blockchain, err = core.NewBlockChain(chainDb, cacheConfig, eth.chainConfig, eth.engine, vmConfig, eth.shouldPreserve, &config.TransactionHistory, backends.NewInternalBackend(txSender), eth.log)
	if err != nil {
		return nil, err
	}
	if err := eth.blockchain.SetRequiredBlocks(config.RequiredBlocks); err != nil {
		return nil, err
	}
	if leftItsVault(chainDb, eth.blockchain.CurrentBlock()) {
		eth.log.Warn("The chain has a private state and PRIVATE_CONFIG is not set: this node runs as no party of any private transaction from here on")
	}
	// Rewind the chain in case of an incompatible config upgrade.
	if compat, ok := genesisErr.(*params.ConfigCompatError); ok {
		eth.log.Warn("Rewinding chain to upgrade configuration", "err", compat)
		if compat.RewindToTime > 0 {
			eth.blockchain.SetHeadWithTimestamp(compat.RewindToTime)
		} else {
			eth.blockchain.SetHead(compat.RewindToBlock)
		}
		rawdb.WriteChainConfig(chainDb, genesisHash, chainConfig)
	}
	eth.bloomIndexer.Start(eth.blockchain)

	if config.TxPool.Journal != "" {
		config.TxPool.Journal = stack.ResolvePath(config.TxPool.Journal)
	}
	if config.TxPool.Blacklist != "" {
		config.TxPool.Blacklist = stack.ResolvePath(config.TxPool.Blacklist)
	}

	legacyPool := legacypool.New(config.TxPool, eth.blockchain)
	subpools := []txpool.SubPool{legacyPool}
	// The blob pool (EIP-4844) only runs for a chain which has the Cancun fork in its configuration: the others do not
	// get its database in their data directory.
	if chainConfig.CancunTime != nil {
		if config.BlobPool.Datadir != "" {
			config.BlobPool.Datadir = stack.ResolvePath(config.BlobPool.Datadir)
		}
		subpools = append(subpools, blobpool.New(config.BlobPool, &blobPoolChain{eth.blockchain}, legacyPool.HasPendingAuth))
	}
	eth.txPool, err = txpool.New(config.TxPool.PriceLimit, eth.blockchain, subpools)
	if err != nil {
		return nil, err
	}
	*txSender = func(signedTx *types.Transaction) error {
		return eth.txPool.Add([]*types.Transaction{signedTx}, true, false)[0]
	}
	// Permit the downloader to use the trie cache allowance during fast sync
	cacheLimit := cacheConfig.TrieCleanLimit + cacheConfig.TrieDirtyLimit + cacheConfig.SnapshotLimit
	checkpoint := config.Checkpoint
	if checkpoint == nil {
		checkpoint = params.TrustedCheckpoints[genesisHash]
	}
	if eth.handler, err = newHandler(&handlerConfig{
		NodeID:         eth.p2pServer.Self().ID(),
		Database:       chainDb,
		Chain:          eth.blockchain,
		TxPool:         eth.txPool,
		Network:        networkID,
		Sync:           config.SyncMode,
		BloomCache:     uint64(cacheLimit),
		EventMux:       eth.eventMux,
		Checkpoint:     checkpoint,
		RequiredBlocks: config.RequiredBlocks,
		Merger:         eth.merger,

		PublicKey:                &stack.GetNodeKey().PublicKey,
		EnableNodePermissionFlag: config.EnableNodePermissionFlag,
	}); err != nil {
		return nil, err
	}
	var MinBlocksEmptyMining = big.NewInt(20000000)
	if (chainConfig.Sport != nil || chainConfig.Istanbul != nil || chainConfig.QBFT != nil || chainConfig.HotStuff != nil || chainConfig.Raft != nil || chainConfig.Jolteon != nil || chainConfig.ChainedHotStuff != nil || chainConfig.MonadBFT != nil || chainConfig.FastHotStuff != nil || chainConfig.ZBFT != nil ||
		chainConfig.SportDAO != nil || chainConfig.Tendermint != nil) && config.Sport.MinBlocksEmptyMining != nil {
		MinBlocksEmptyMining = config.Sport.MinBlocksEmptyMining
		log.Warn("Will set MinBlocksEmptyMining", "MinBlocksEmptyMining", MinBlocksEmptyMining)
	}

	eth.dropper = newDropper(eth.p2pServer.MaxDialedConns(), eth.p2pServer.MaxInboundConns())

	eth.miner = miner.New(eth, &config.Miner, chainConfig, eth.EventMux(), eth.engine, eth.isLocalBlock, MinBlocksEmptyMining)
	log.Info("$$$$$$ Prepare extradata", "Miner", config.Miner, "chainConfig", eth.chainConfig)
	extradata := makeExtraData(config.Miner.ExtraData, eth.chainConfig.IsSmilo)
	log.Info("$$$$$$ makeExtraData", "extradata", cmn.HexToHash(string(extradata)))
	err = eth.miner.SetExtra(extradata)
	if err != nil {
		log.Error("Could not set Extra on miner, WTF ? ")
		return nil, err
	}

	hexNodeId := fmt.Sprintf("%x", crypto.FromECDSAPub(&stack.GetNodeKey().PublicKey)[1:]) // Quorum
	eth.APIBackend = &EthAPIBackend{extRPCEnabled: stack.Config().ExtRPCEnabled(), allowUnprotectedTxs: stack.Config().AllowUnprotectedTxs, eth: eth, hexNodeId: hexNodeId}
	if eth.APIBackend.allowUnprotectedTxs {
		log.Info("Unprotected transactions allowed")
	}
	eth.APIBackend.gpo = gasprice.NewOracle(eth.APIBackend, config.GPO, config.Miner.GasPrice)
	// a ZBFT node sends the evidence of an equivocation it sees to the staking account, from its own account (on a stage B chain as the
	// operation 0x15, see sendEvidence)
	if sender, ok := eth.engine.(interface{ SetEvidenceSender(func(data []byte) error) }); ok && chainConfig.ZBFT != nil {
		sender.SetEvidenceSender(eth.sendEvidence)
	}

	if chainConfig.Tendermint != nil {
		// Once the chain is initialised, load the precompiled contracts of the accountability in the EVM before
		// the chain sync starts to apply the accountability transactions, otherwise it would cause a sync failure.
		accountability.LoadPrecompiles()
		eth.accountability = accountability.NewFaultDetector(
			eth.blockchain,
			eth.address,
			evMux.Subscribe(events.AccountabilityEvent{}),
			msgStore, eth.txPool, eth.APIBackend, nodeKey,
			eth.blockchain.ProtocolContracts(),
			afdDispatchCh,
			eth.log)
		msgStore.SetCommitteeProvider(eth.blockchain)
		// the fault detector gets its broadcaster (the consensus network, ACN) when the ACN is started, see consensus/acn.
	}

	if len(eth.config.DiscoveryURLs) > 0 && eth.config.EthDiscoveryURLs == nil {
		// the key of the config files of releases before 1.10.0
		eth.config.EthDiscoveryURLs = eth.config.DiscoveryURLs
	}
	eth.ethDialCandidates, err = setupDiscovery(eth.config.EthDiscoveryURLs)
	if err != nil {
		return nil, err
	}
	eth.snapDialCandidates, err = setupDiscovery(eth.config.SnapDiscoveryURLs)
	if err != nil {
		return nil, err
	}

	// Start the RPC service
	eth.netRPCService = ethapi.NewNetAPI(eth.p2pServer, networkID)

	// Register the backend on the node
	stack.RegisterAPIs(eth.APIs())
	stack.RegisterProtocols(eth.Protocols())
	stack.RegisterLifecycle(eth)

	// Successful startup; push a marker and check previous unclean shutdowns.
	eth.shutdownTracker.MarkStartup()

	return eth, nil
}

func makeExtraData(extra []byte, isSmilo bool) []byte {
	if len(extra) == 0 {
		// create default extradata
		extra, _ = rlp.EncodeToBytes([]interface{}{
			uint(params.VersionMajor<<16 | params.VersionMinor<<8 | params.VersionPatch),
			"geth",
			runtime.Version(),
			runtime.GOOS,
		})
	}
	if uint64(len(extra)) > params.GetMaximumExtraDataSize(isSmilo) {
		log.Warn("Miner extra data exceed limit", "extra", hexutil.Bytes(extra), "limit", params.GetMaximumExtraDataSize(isSmilo))
		extra = nil
	}
	return extra
}

// CreateConsensusEngine creates the required type of consensus engine instance for an Smilo service
func CreateConsensusEngine(stack *node.Node, chainConfig *params.ChainConfig, config *ethconfig.Config, notify []string, noverify bool, db ethdb.Database, vmConfig *vm.Config, evMux *cmn.TypeMux, ms *tendermintcore.MsgStore, afdDispatchCh chan<- events.MessageEventer) (consensus.Engine, error) {
	log.Info("****************** Going to create the required type of consensus engine instance for an Smilo service !!!!!!!!!!!!!!!!!!!")

	if err := checkEngineSections(chainConfig); err != nil {
		return nil, err
	}
	if err := chainConfig.CheckChainID(); err != nil {
		return nil, err
	}

	// If proof-of-authority is requested, set it up
	if chainConfig.Clique != nil {
		chainConfig.Clique.AllowedFutureBlockTime = config.AllowedFutureBlockTime //Quorum
		log.Warn("$$$ Clique is requested, set it up", "chainConfig", chainConfig)
		return clique.New(chainConfig.Clique, db), nil
	}
	// If Sport is requested, set it up
	if chainConfig.Sport != nil {
		log.Warn("$$$ Sport Consensus activated, will set it up", "chainConfig.Sport", chainConfig.Sport, "chainConfig", chainConfig)
		if chainConfig.Sport.Epoch != 0 {
			config.Sport.Epoch = chainConfig.Sport.Epoch
		}
		config.Sport.SpeakerPolicy = sport.SpeakerPolicy(chainConfig.Sport.SpeakerPolicy)

		if chainConfig.Sport.MinFunds != 0 {
			config.Sport.MinFunds = chainConfig.Sport.MinFunds
		}

		return smiloBackend.New(&config.Sport, stack.GetNodeKey(), db), nil
	}
	if chainConfig.SportDAO != nil {
		if chainConfig.SportDAO.Epoch != 0 {
			config.SportDAO.Epoch = chainConfig.SportDAO.Epoch
		}
		config.SportDAO.SpeakerPolicy = sportdao.SpeakerPolicy(chainConfig.SportDAO.SpeakerPolicy)
		if chainConfig.SportDAO.MinFunds != 0 {
			config.SportDAO.MinFunds = chainConfig.SportDAO.MinFunds
		}
		if config.SportDAO.RequestTimeout == 0 {
			// the node has no default for it: with none every round times out as soon as it starts
			config.SportDAO.RequestTimeout = sportdao.DefaultConfig.RequestTimeout
		}
		if config.SportDAO.MaxTimeout == 0 {
			config.SportDAO.MaxTimeout = sportdao.DefaultConfig.MaxTimeout
		}
		if chainConfig.SportDAO.MinFunds == 0 {
			config.SportDAO.MinFunds = sportdao.DefaultConfig.MinFunds
		}
		if chainConfig.SportDAO.MinFunds == 0 {
			config.SportDAO.MinFunds = sportdao.DefaultConfig.MinFunds
		}

		log.Warn("$$$ SportDAO Consensus activated, will set it up", "&config.SportDAO", &config.SportDAO, "chainConfig", chainConfig)
		return smiloDAOBackend.New(&config.SportDAO, stack.GetNodeKey(), db, chainConfig, vmConfig), nil
	}

	if chainConfig.Istanbul != nil {
		if config.Istanbul.MaxTimeout == 0 {
			config.Istanbul.MaxTimeout = istanbul.DefaultConfig.MaxTimeout
		}

		if chainConfig.Istanbul.Epoch != 0 {
			config.Istanbul.Epoch = chainConfig.Istanbul.Epoch
		}
		config.Istanbul.ProposerPolicy = istanbul.ProposerPolicy(chainConfig.Istanbul.ProposerPolicy)
		//TODO: should this should be added to istanbul at some point ?
		//config.Istanbul.Ceil2Nby3Block = chainConfig.Istanbul.Ceil2Nby3Block
		//config.Istanbul.AllowedFutureBlockTime = config.AllowedFutureBlockTime

		log.Warn("$$$ Istanbul Consensus activated, will set it up", "chainConfig.Istanbul", chainConfig.Istanbul, "chainConfig", chainConfig)
		return istanbulBackend.New(&config.Istanbul, stack.GetNodeKey(), db, chainConfig, vmConfig), nil
	}
	if chainConfig.QBFT != nil {
		log.Warn("QBFT Consensus activated, will set it up", "chainConfig.QBFT", chainConfig.QBFT)
		safety := stack.ResolvePath("qbft-safety")
		if safety == "" {
			log.Warn("QBFT: the node has no data directory, so the safety data of the validator (what it signed) is kept in memory only: a restart in the middle of a height can make it sign twice")
		}
		return qbftBackend.New(chainConfig.QBFT, stack.GetNodeKey(), db, vmConfig, safety)
	}
	if chainConfig.HotStuff != nil {
		log.Warn("HotStuff Consensus activated, will set it up", "chainConfig.HotStuff", chainConfig.HotStuff)
		safety := stack.ResolvePath("hotstuff-safety")
		if safety == "" {
			log.Warn("HotStuff: the node has no data directory, so the safety data of the validator (what it voted, the lock) is kept in memory only: a restart in the middle of a height can make it vote twice")
		}
		var options []hotstuffBackend.Option
		if chainConfig.HotStuff.BLSBlock != nil {
			_, blsKey := stack.Config().AutonityKeys()
			options = append(options, hotstuffBackend.WithBLS(chainConfig.ChainID, blsKey))
		}
		return hotstuffBackend.New(chainConfig.HotStuff, stack.GetNodeKey(), db, vmConfig, safety, options...)
	}
	if chainConfig.MonadBFT != nil {
		log.Warn("MonadBFT Consensus activated, will set it up", "chainConfig.MonadBFT", chainConfig.MonadBFT)
		dir := stack.ResolvePath("")
		if dir == "" {
			log.Warn("MonadBFT: the node has no data directory, so the safety data of the validator (what it voted) is kept in memory only: a restart can make it vote twice")
		}
		var options []monadBackend.Option
		if len(chainConfig.MonadBFT.BLSKeys) > 0 {
			_, blsKey := stack.Config().AutonityKeys()
			options = append(options, monadBackend.WithBLS(chainConfig.ChainID, blsKey))
		}
		return monadBackend.New(chainConfig.MonadBFT, stack.GetNodeKey(), db, dir, options...)
	}
	if chainConfig.FastHotStuff != nil {
		log.Warn("FastHotStuff Consensus activated, will set it up", "chainConfig.FastHotStuff", chainConfig.FastHotStuff)
		dir := stack.ResolvePath("")
		if dir == "" {
			log.Warn("FastHotStuff: the node has no data directory, so the safety data of the validator (what it voted) is kept in memory only: a restart can make it vote twice")
		}
		var options []fastHSBackend.Option
		if len(chainConfig.FastHotStuff.BLSKeys) > 0 {
			_, blsKey := stack.Config().AutonityKeys()
			options = append(options, fastHSBackend.WithBLS(chainConfig.ChainID, blsKey))
		}
		return fastHSBackend.New(chainConfig.FastHotStuff, stack.GetNodeKey(), db, dir, options...)
	}
	if chainConfig.Jolteon != nil {
		log.Warn("Jolteon Consensus activated, will set it up", "chainConfig.Jolteon", chainConfig.Jolteon)
		dir := stack.ResolvePath("")
		if dir == "" {
			log.Warn("Jolteon: the node has no data directory, so the safety data of the validator (what it voted) is kept in memory only: a restart can make it vote twice")
		}
		var options []jolteonBackend.Option
		if len(chainConfig.Jolteon.BLSKeys) > 0 {
			_, blsKey := stack.Config().AutonityKeys()
			options = append(options, jolteonBackend.WithBLS(chainConfig.ChainID, blsKey))
		}
		return jolteonBackend.New(chainConfig.Jolteon, stack.GetNodeKey(), db, dir, options...)
	}
	if chainConfig.ChainedHotStuff != nil {
		log.Warn("Chained HotStuff Consensus activated, will set it up", "chainConfig.ChainedHotStuff", chainConfig.ChainedHotStuff)
		dir := stack.ResolvePath("")
		if dir == "" {
			log.Warn("Chained HotStuff: the node has no data directory, so the safety data of the validator (what it voted) is kept in memory only: a restart can make it vote twice")
		}
		var options []chainedHSBackend.Option
		if len(chainConfig.ChainedHotStuff.BLSKeys) > 0 {
			_, blsKey := stack.Config().AutonityKeys()
			options = append(options, chainedHSBackend.WithBLS(chainConfig.ChainID, blsKey))
		}
		return chainedHSBackend.New(chainConfig.ChainedHotStuff, stack.GetNodeKey(), db, dir, options...)
	}
	if chainConfig.Raft != nil {
		log.Warn("Raft Consensus activated, will set it up. "+raftBackend.Warning, "chainConfig.Raft", chainConfig.Raft)
		walDir := stack.ResolvePath("raft")
		if walDir == "" {
			log.Warn("Raft: the node has no data directory, so its log is kept in memory only: a restart loses what the node promised")
		}
		return raftBackend.New(chainConfig.Raft, stack.GetNodeKey(), db, walDir)
	}
	if chainConfig.ZBFT != nil {
		log.Warn("ZBFT Consensus activated, will set it up", "chainConfig.ZBFT", chainConfig.ZBFT)
		nodeKey, consensusKey := stack.Config().AutonityKeys()
		zbftCfg := zbftConfig.Config{BlockPeriod: config.Tendermint.BlockPeriod, ProposerPolicy: zbftConfig.ProposerPolicy(config.Tendermint.ProposerPolicy), MinBlocksEmptyMining: config.Tendermint.MinBlocksEmptyMining}
		if chainConfig.ZBFT.BlockPeriod != 0 {
			zbftCfg.BlockPeriod = chainConfig.ZBFT.BlockPeriod
		}
		// the fault detector is not started for ZBFT yet: its messages are taken from the channel and dropped
		drain := make(chan zbftEvents.MessageEventer, 1000)
		go func() {
			for range drain {
			}
		}()
		// the member of the committee is the seal key (the term key), the node key is only the identity of the node on the network
		if sealKey := stack.Config().ZBFTSealKey; sealKey != nil {
			nodeKey = sealKey
		}
		engine := zbftBackend.New(db, &zbftCfg, nodeKey, consensusKey, vmConfig, nil, evMux, nil, drain, stack.Logger())
		if err := engine.SetConfig(chainConfig.ZBFT); err != nil {
			return nil, err
		}
		payout := stack.Config().ZBFTPayout
		if payout == (common.Address{}) {
			payout = config.Miner.Etherbase
		}
		engine.SetPayout(payout)
		for _, k := range stack.Config().ZBFTTermKeys {
			engine.SetTermKey(k.Term, k.SealKey, k.BLSKey)
		}
		return engine, nil
	}
	if chainConfig.Tendermint != nil {
		log.Warn("$$$ Tendermint Consensus activated, will set it up", "chainConfig.Tendermint", chainConfig.Tendermint, "chainConfig", chainConfig)
		// The backend is the engine: it owns and drives the one tendermint core.
		nodeKey, consensusKey := stack.Config().AutonityKeys()
		tendermintConfig := config.Tendermint
		if chainConfig.Tendermint.BlockPeriod != 0 {
			tendermintConfig.BlockPeriod = chainConfig.Tendermint.BlockPeriod
		}
		return tendermintBackend.New(db, &tendermintConfig, nodeKey, consensusKey, vmConfig, stack.Config().TendermintServices(), evMux, ms, afdDispatchCh, stack.Logger()), nil
	}

	if chainConfig.PoW != nil {
		return powEngine(stack, chainConfig, config)
	}

	return noEngineSectionEngine(chainConfig, config.PowMode)
}

// powEngine is the engine of a chain with the key `pow`: the real ethash (or Etchash, from the fork block of the config)
// which checks the seal of every header. The caches and the datasets are in the directories of the node config. The mode
// of the node config (PowMode) does not apply: a chain which names proof of work gets it, never a faker.
func powEngine(stack *node.Node, chainConfig *params.ChainConfig, config *ethconfig.Config) (consensus.Engine, error) {
	if err := chainConfig.CheckPoW(); err != nil {
		return nil, err
	}
	cfg := config.Ethash
	cfg.PowMode = ethash.ModeNormal
	if config.PowMode == ethconfig.ModeTest {
		// a developer network: a tiny cache and dataset, so a block is found in a moment. The seals are searched and
		// checked, but there is no security in them: the node says so
		log.Warn("Proof of work in test mode: a tiny dataset, no security")
		cfg.PowMode = ethash.ModeTest
	}
	cfg.ECIP1099Block = chainConfig.PoW.ForkBlock()
	cfg.PoWChain = true
	if stack != nil {
		cfg.CacheDir = stack.ResolvePath(cfg.CacheDir)
	}
	log.Warn("Proof of work activated", "chainConfig.PoW", chainConfig.PoW, "caches", cfg.CacheDir, "datasets", cfg.DatasetDir)
	return ethash.New(cfg), nil
}

// APIs return the collection of RPC services the ethereum package offers.
// NOTE, some of these services probably need to be moved to somewhere else.
func (s *Smilo) APIs() []rpc.API {
	apis := ethapi.GetAPIs(s.APIBackend)

	// Append any APIs exposed explicitly by the les server
	if s.lesServer != nil {
		apis = append(apis, s.lesServer.APIs()...)
	}
	// Append any APIs exposed explicitly by the consensus engine
	apis = append(apis, s.engine.APIs(s.BlockChain())...)

	// expose the view functions of the Autonity contract
	if s.blockchain.Config().Tendermint != nil && s.blockchain.ProtocolContracts() != nil {
		apis = append(apis, rpc.API{
			Namespace: "aut",
			Version:   params.Version,
			Service:   NewAutonityContractAPI(s.BlockChain(), s.blockchain.ProtocolContracts()),
			Public:    true,
		})
	}

	// Append any APIs exposed explicitly by the les server
	if s.lesServer != nil {
		apis = append(apis, s.lesServer.APIs()...)
	}

	// Append all the local APIs and return
	return append(apis, []rpc.API{
		{
			Namespace: "eth",
			Service:   NewEthereumAPI(s),
		}, {
			Namespace: "miner",
			Service:   NewMinerAPI(s),
		}, {
			Namespace: "eth",
			Service:   downloader.NewDownloaderAPI(s.handler.downloader, s.blockchain, s.eventMux),
		}, {
			Namespace: "admin",
			Service:   NewAdminAPI(s),
		}, {
			Namespace: "debug",
			Version:   "1.0",
			Service:   NewDebugAPI(s.chainConfig, s),
		}, {
			Namespace: "net",
			Service:   s.netRPCService,
		},
	}...)
}

func (s *Smilo) ResetWithGenesisBlock(gb *types.Block) {
	s.blockchain.ResetWithGenesisBlock(gb)
}

// evidenceTx is the transaction which carries the data the engine found for the staking account: the data (operation 0x05, evidence of an
// equivocation, or 0x06, a proof of the rules, and the RLP), the value and the gas. On a stage B chain the operations of stage A do not exist:
// the evidence is the operation 0x15 with the same RLP, a proof of the rules is the operation 0x16 with the same RLP, and an accusation
// carries the bond of the chain (report-bond: it comes back with the reward when the accused does not answer).
func evidenceTx(z *params.ZBFTConfig, data []byte) (out []byte, value *big.Int, gas uint64, err error) {
	out, value, gas = data, new(big.Int), 1_000_000
	stageB := z != nil && z.StageBOn()
	if len(data) <= 1 {
		return out, value, gas, nil
	}
	switch data[0] {
	case vm.StakingOpEvidence:
		if stageB {
			out = append([]byte{vm.StageBOpReport}, data[1:]...)
		}
	case vm.StakingOpFault:
		// a proof of the rules: the gas of its size, the intrinsic gas of its bytes (each at the price of a non zero one) and a margin
		rep, err := staking.DecodeFaultReport(data[1:])
		if err != nil {
			return nil, nil, 0, err
		}
		gas = params.TxGas + params.TxDataNonZeroGasEIP2028*uint64(len(data)) + staking.FaultGas(rep) + 100_000
		if stageB {
			out = append([]byte{vm.StageBOpFault}, data[1:]...)
			proof, err := rules.DecodeProof(rep.Proof)
			if err != nil {
				return nil, nil, 0, err
			}
			if proof.Type == rules.Accusation && z.StageB.ReportBond != nil {
				value = new(big.Int).Set(z.StageB.ReportBond)
			}
		}
	}
	return out, value, gas, nil
}

// sendEvidence sends the data of a transaction to the staking account (the evidence of an equivocation or a proof of the rules, which the
// engine found) from the account of the node: the etherbase, which has to be unlocked (and, for an accusation on a stage B chain, hold the
// bond). The reward of the reporter goes to it.
func (s *Smilo) sendEvidence(data []byte) error {
	data, value, gas, err := evidenceTx(s.chainConfig.ZBFT, data)
	if err != nil {
		return err
	}
	base, err := s.Etherbase()
	if err != nil {
		return err
	}
	account := accounts.Account{Address: base}
	wallet, err := s.accountManager.Find(account)
	if err != nil {
		return err
	}
	price, err := s.APIBackend.SuggestGasTipCap(context.Background())
	if gwei := big.NewInt(params.GWei); err != nil || price == nil || price.Cmp(gwei) < 0 {
		price = gwei
	}
	tx := types.NewTx(&types.LegacyTx{Nonce: s.txPool.Nonce(base), To: &params.ZBFTStakingAddress, Value: value, Gas: gas, GasPrice: price, Data: data})
	signed, err := wallet.SignTx(account, tx, s.chainConfig.ChainID)
	if err != nil {
		return err
	}
	if errs := s.txPool.Add([]*types.Transaction{signed}, true, false); len(errs) > 0 && errs[0] != nil {
		return errs[0]
	}
	return nil
}

func (s *Smilo) Etherbase() (eb common.Address, err error) {
	s.lock.RLock()
	etherbase := s.etherbase
	s.lock.RUnlock()

	if etherbase != (common.Address{}) {
		return etherbase, nil
	}
	if wallets := s.AccountManager().Wallets(); len(wallets) > 0 {
		if accounts := wallets[0].Accounts(); len(accounts) > 0 {
			etherbase := accounts[0].Address

			s.lock.Lock()
			s.etherbase = etherbase
			s.lock.Unlock()

			log.Info("Etherbase automatically configured", "address", etherbase)
			return etherbase, nil
		}
	}
	return common.Address{}, fmt.Errorf("etherbase must be explicitly specified")
}

// isLocalBlock checks whether the specified block is mined
// by local miner accounts.
//
// We regard two types of accounts as local miner account: address
// and accounts specified via `txpool.locals` flag.
func (s *Smilo) isLocalBlock(block *types.Block) bool {
	author, err := s.engine.Author(block.Header())
	if err != nil {
		log.Warn("Failed to retrieve block author", "number", block.NumberU64(), "hash", block.Hash(), "err", err)
		return false
	}
	// Check whether the given address is etherbase.
	s.lock.RLock()
	etherbase := s.etherbase
	s.lock.RUnlock()
	if author == etherbase {
		return true
	}
	// Check whether the given address is specified by `txpool.local`
	// CLI flag.
	for _, account := range s.config.TxPool.Locals {
		if account == author {
			return true
		}
	}
	return false
}

// shouldPreserve checks whether we should preserve the given block
// during the chain reorg depending on whether the author of block
// is a local account.
func (s *Smilo) shouldPreserve(block *types.Block) bool {
	// The reason we need to disable the self-reorg preserving for clique
	// is it can be probable to introduce a deadlock.
	//
	// e.g. If there are 7 available signers
	//
	// r1   A
	// r2     B
	// r3       C
	// r4         D
	// r5   A      [X] F G
	// r6    [X]
	//
	// In the round5, the in-turn signer E is offline, so the worst case
	// is A, F and G sign the block of round5 and reject the block of opponents
	// and in the round6, the last available signer B is offline, the whole
	// network is stuck.
	if _, ok := s.engine.(*clique.Clique); ok {
		return false
	}

	//if _, ok := s.engine.(*consensus.BFT); ok {
	//	return false
	//}

	return s.isLocalBlock(block)
}

// SetEtherbase sets the mining reward address.
func (s *Smilo) SetEtherbase(etherbase common.Address) {
	s.lock.Lock()
	defer s.lock.Unlock()
	if _, ok := s.engine.(consensus.BFT); ok {
		log.Error("Cannot set etherbase in BFT consensus")
		return
	}
	s.etherbase = etherbase

	s.miner.SetEtherbase(etherbase)
}

// StartMining starts the miner with the given number of CPU threads. If mining
// is already running, this method adjust the number of threads allowed to use
// and updates the minimum price required by the transaction pool.
// NOTE: this method bypasses the out-of-sync mining prevention check: the node starts mining even if it is not sure
// that it is synced with the chain head (a validator in the committee starts mining by itself, once synced).
func (s *Smilo) StartMining(threads int) error {
	log.Warn("mining", "n", threads)
	// Update the thread count within the consensus engine
	type threaded interface {
		SetThreads(threads int)
	}
	if th, ok := s.engine.(threaded); ok {
		s.log.Info("Updated mining threads", "threads", threads)
		if threads == 0 {
			threads = -1 // Disable the miner from within
		}
		th.SetThreads(threads)
	}
	// If the miner was not running, initialize it
	if !s.IsMining() {

		log.Info("Miner is not running, initializing it ...", "threads", threads)
		// Propagate the initial price point to the transaction pool
		s.lock.RLock()
		price := s.gasPrice
		s.lock.RUnlock()
		s.txPool.SetGasTip(price)

		// Configure the local mining address
		eb, err := s.Etherbase()
		if err != nil {
			log.Error("Cannot start mining without etherbase", "err", err)
			return fmt.Errorf("etherbase missing: %v", err)
		}
		if cli, ok := s.engine.(*clique.Clique); ok {
			wallet, err := s.accountManager.Find(accounts.Account{Address: eb})
			if wallet == nil || err != nil {
				log.Error("Etherbase account unavailable locally", "err", err)
				return fmt.Errorf("signer missing: %v", err)
			}
			cli.Authorize(eb, wallet.SignData)
		}
		// If mining is started, we can disable the transaction rejection mechanism
		// introduced to speed sync times.
		s.handler.enableSyncedFeatures()

		go s.miner.ForceStart(eb)
	}
	return nil
}

// StopMining terminates the miner, both at the consensus engine level as well as
// at the block creation level.
func (s *Smilo) StopMining() {
	// Update the thread count within the consensus engine
	type threaded interface {
		SetThreads(threads int)
	}
	if th, ok := s.engine.(threaded); ok {
		th.SetThreads(-1)
	}
	// Stop the block creating itself
	s.miner.Stop()
}

func (s *Smilo) FD() *accountability.FaultDetector { return s.accountability }
func (s *Smilo) IsMining() bool                    { return s.miner.Mining() }
func (s *Smilo) Miner() *miner.Miner               { return s.miner }

func (s *Smilo) AccountManager() *accounts.Manager  { return s.accountManager }
func (s *Smilo) BlockChain() *core.BlockChain       { return s.blockchain }
func (s *Smilo) TxPool() *txpool.TxPool             { return s.txPool }
func (s *Smilo) EventMux() *cmn.TypeMux             { return s.eventMux }
func (s *Smilo) Engine() consensus.Engine           { return s.engine }
func (s *Smilo) ChainDb() ethdb.Database            { return s.chainDb }
func (s *Smilo) IsListening() bool                  { return true } // Always listening
func (s *Smilo) EthVersion() int                    { return int(eth.ProtocolVersions[0]) }
func (s *Smilo) NetVersion() uint64                 { return s.networkID }
func (s *Smilo) BloomIndexer() *core.ChainIndexer   { return s.bloomIndexer }
func (s *Smilo) Downloader() *downloader.Downloader { return s.handler.downloader }
func (s *Smilo) Synced() bool                       { return s.handler.synced.Load() }
func (s *Smilo) SetSynced()                         { s.handler.enableSyncedFeatures() }
func (s *Smilo) Merger() *consensus.Merger          { return s.merger }
func (s *Smilo) SyncMode() downloader.SyncMode {
	mode, _, _ := s.handler.chainSync.modeAndLocalHead()
	return mode
}
func (s *Smilo) ArchiveMode() bool { return s.config.NoPruning }
func (s *Smilo) EngineMaxReorgDepth() uint64 { return s.config.EngineMaxReorgDepth }

// Protocols implements node.Service, returning all the currently configured
// network protocols to start.
func (s *Smilo) Protocols() []p2p.Protocol {
	protos := eth.MakeProtocols((*ethHandler)(s.handler), s.networkID, s.ethDialCandidates)
	if s.config.SnapshotCache > 0 {
		protos = append(protos, snap.MakeProtocols((*snapHandler)(s.handler), s.snapDialCandidates)...)
	}
	if s.lesServer != nil {
		protos = append(protos, s.lesServer.Protocols()...)
	}
	return protos
}

// Start implements node.Lifecycle, starting all internal goroutines needed by the
// Smilo protocol implementation.
func (s *Smilo) Start() error {
	srvr := s.p2pServer

	if (s.blockchain.Config().Tendermint != nil || s.blockchain.Config().Istanbul != nil || s.blockchain.Config().SportDAO != nil) && s.blockchain.Config().AutonityContractConfig != nil {
		//if srvr.EnableNodePermissionFlag {
		// Subscribe to Autonity updates events
		log.Warn("eth/backend.go, Start(), Will Subscribe to Autonity updates events")
		s.glienickeSub = s.blockchain.SubscribeAutonityEvents(s.glienickeCh)
		savedList := rawdb.ReadEnodeWhitelist(s.chainDb, srvr.EnableNodePermissionFlag)
		log.Info("eth/backend.go, Start(), Reading Whitelist", "list", savedList.StrList)
		go s.glienickeEventLoop(srvr, srvr.EnableNodePermissionFlag)
		srvr.UpdateWhitelist(savedList.List)
	} else {
		log.Warn("eth/backend.go, Start(), EnableNodePermissionFlag false, will not Subscribe to Autonity updates events")
	}
	if s.blockchain.Config().Tendermint != nil && s.blockchain.Config().AutonityContractConfig != nil {
		s.chainHeadSub = s.blockchain.SubscribeChainHeadEvent(s.chainHeadCh)
		go s.chainHeadEventLoop(srvr)
		go s.accountability.Start()
	}
	eth.StartENRUpdater(s.blockchain, srvr.LocalNode())

	// Start the connection manager
	// Start the connection manager with inclusion-based peer protection.
	s.dropper.Start(s.p2pServer, func() bool { return !s.Synced() }, s.handler.txTracker.GetAllPeerStats)

	// Start the bloom bits servicing goroutines
	s.startBloomHandlers(params.BloomBitsBlocks)

	// Regularly update shutdown marker
	s.shutdownTracker.Start()

	// Figure out a max peers count based on the server limits
	maxPeers := srvr.MaxPeers
	if s.config.LightServ > 0 {
		if s.config.LightPeers >= srvr.MaxPeers {
			return fmt.Errorf("invalid peer config: light peer count (%d) >= total peer count (%d)", s.config.LightPeers, srvr.MaxPeers)
		}
		maxPeers -= s.config.LightPeers
	}
	// Start the networking layer and the light server if requested
	s.handler.Start(maxPeers)
	if s.lesServer != nil {
		s.lesServer.Start(srvr)
	}
	return nil
}

// Whitelist updating loop. Act as a relay between state processing logic and DevP2P
// for updating the list of authorized enodes
func (s *Smilo) glienickeEventLoop(server *p2p.Server, EnableNodePermissionFlag bool) {

	savedList := rawdb.ReadEnodeWhitelist(s.chainDb, false)
	log.Info("Reading Whitelist", "list", savedList.StrList)
	server.UpdateWhitelist(savedList.List)

	for {
		select {
		case event := <-s.glienickeCh:
			whitelist := append([]*enode.Node{}, event.Whitelist...)
			// Filter the list of need to be dropped peers depending on TD.
			for _, connectedPeer := range s.handler.peers.allPeers() {
				found := false
				connectedEnode := connectedPeer.Node()
				for _, whitelistedEnode := range whitelist {
					if connectedEnode.ID() == whitelistedEnode.ID() {
						found = true
						break
					}
				}

				if !found { // this node is no longer in the whitelist
					_, peerTd := connectedPeer.Head()
					localTd := s.blockchain.CurrentHeader().Number.Uint64() + 1
					if peerTd.Uint64() > localTd {
						whitelist = append(whitelist, connectedEnode)
					}
				}
			}
			server.UpdateWhitelist(whitelist)
		// Err() channel will be closed when unsubscribing.
		case <-s.glienickeSub.Err():
			return
		}
	}
}

// chainHeadEventLoop keeps a Tendermint node in step with the committee (Autonity 0.10.1): while
// the local node is in the committee of the head block it mines and stays connected to the other
// members, when it leaves the committee it stops. A node which was told to mine (--mine) keeps
// mining.
func (s *Smilo) chainHeadEventLoop(server *p2p.Server) {
	localAddress := crypto.PubkeyToAddress(*server.LocalNode().Node().Pubkey())

	epochHeadCh := make(chan core.EpochHeadEvent)
	epochHeadSub := s.blockchain.SubscribeEpochHeadEvent(epochHeadCh)
	defer epochHeadSub.Unsubscribe()

	// the committee peers of the execution network: the node connects to a subset of the committee (the topology
	// of Autonity 0.13.0), the other committee members connect to it
	updateConsensusEnodes := func(header *types.Header) {
		state, _, err := s.blockchain.StateAt(header.Root)
		if err != nil {
			s.log.Error("Could not retrieve state at head block", "err", err)
			return
		}
		committee, err := s.blockchain.ProtocolContracts().CallGetCommitteeEnodes(state, header, false)
		if err != nil {
			log.Error("could not retrieve the committee enodes at head block", "err", err)
			return
		}
		index := s.topologySelector.MyIndex(committee.List, s.p2pServer.LocalNode())
		s.p2pServer.UpdateConsensusEnodes(s.topologySelector.RequestSubset(committee.List, index), committee.List)
	}
	startMining := func() {
		// the same as StartMining, for a node which has no etherbase: the engine sets the coinbase. The miner
		// starts the consensus engine when the node is in sync with its peers.
		s.handler.enableSyncedFeatures()
		go s.miner.Start(localAddress)
	}

	// read the committee based on the latest state.
	currentHead := s.blockchain.CurrentBlock()
	currentState, _, err := s.blockchain.StateAt(currentHead.Root)
	if err != nil {
		panic(err)
	}
	epoch, err := s.blockchain.ProtocolContracts().CallEpochByHeight(currentState, currentHead, currentHead.Number)
	if err != nil {
		panic(err)
	}

	var mu sync.Mutex
	wasValidating := false
	pendingStop := false // signals to startMiningWhenReady that the node went out of the committee
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// startMiningWhenReady starts the miner when the node has the peers of the consensus network which it needs (the
	// committee peers, a part of them), or after a timeout.
	startMiningWhenReady := func(ctx context.Context, committee *types.Committee) {
		start := func() {
			mu.Lock()
			defer mu.Unlock()
			if pendingStop { // we already exited the committee due to a new epoch head. Must not start mining.
				return
			}
			if !wasValidating {
				if !s.IsMining() {
					startMining()
				}
				wasValidating = true
				log.Info("Starting node as validator")
			}
		}
		go func() {
			ticker := time.NewTicker(1 * time.Second)
			timeOutSec := int(math.Min(float64(committee.Len())/2, 60))
			timeout := time.After(time.Duration(timeOutSec) * time.Second) // max wait one minute
			defer ticker.Stop()

			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					// total number of nodes should include node itself.
					if float64(s.consensusServer.PeerCount()+1) >= (float64(committee.Len()) * (2.7 / 3.0)) {
						start()
						log.Info("Required peer count reached, mining started")
						return
					}
				case <-timeout:
					log.Warn("miner waited to reach required peer count, start mining anyway", "timeout sec", timeOutSec, "current peer count", s.consensusServer.PeerCount(), "required", committee.Len())
					start()
					return
				}
			}
		}()
	}

	committee := epoch.Committee
	if committee.MemberByAddress(localAddress) != nil {
		updateConsensusEnodes(currentHead)
		startMiningWhenReady(ctx, committee)
	}

	for {
		select {
		case event := <-s.chainHeadCh:
			// the number of the head is cached in the server: the peers which sent invalid messages are
			// suspended for a number of blocks
			s.p2pServer.SetCurrentBlockNumber(event.Header.Number.Uint64())
		case ev := <-epochHeadCh:
			// an epoch head comes with the rotation of the committee
			committee = ev.Header.Epoch.Committee
			if committee.MemberByAddress(localAddress) == nil {
				// no longer in the committee: no need for the full connections and the mining
				mu.Lock()
				pendingStop = true
				if wasValidating {
					log.Info("Local node no longer part of the consensus committee, mining stopped")
					s.miner.Stop()
					s.p2pServer.UpdateConsensusEnodes(nil, nil)
					wasValidating = false
				}
				mu.Unlock()
				continue
			}
			updateConsensusEnodes(ev.Header)
			mu.Lock()
			pendingStop = false
			started := wasValidating
			mu.Unlock()
			if !started {
				log.Info("Local node part of the consensus committee, mining started")
				startMiningWhenReady(ctx, committee)
			}
		// Err() channel will be closed when unsubscribing.
		case <-s.chainHeadSub.Err():
			return
		case <-epochHeadSub.Err():
			return
		}
	}
}

// Stop implements node.Lifecycle, terminating all internal goroutines used by the
// Smilo protocol.
func (s *Smilo) Stop() error {
	// Stop the fault detector first: it sends transactions and reads the chain.
	if s.accountability != nil {
		s.accountability.Stop()
	}
	// Abort any long running block insertion, then stop everything which can write
	// to the chain (peers, miner) before stopping the chain itself.
	s.blockchain.StopInsert()
	// no DNS discovery is set up without a list of trees (setupDiscovery)
	if s.ethDialCandidates != nil {
		s.ethDialCandidates.Close()
	}
	if s.snapDialCandidates != nil {
		s.snapDialCandidates.Close()
	}
	s.dropper.Stop()
	s.handler.txTracker.Stop()
	s.handler.Stop()
	if s.lesServer != nil {
		s.lesServer.Stop()
	}
	s.miner.Close()
	s.engine.Close()

	s.bloomIndexer.Close()
	close(s.closeBloomHandler)
	if s.glienickeSub != nil {
		s.glienickeSub.Unsubscribe()
	}
	if s.chainHeadSub != nil {
		s.chainHeadSub.Unsubscribe()
	}
	s.txPool.Close()
	s.blockchain.Stop()
	// Clean shutdown marker as the last thing before closing db
	s.shutdownTracker.Stop()
	s.eventMux.Stop()

	s.chainDb.Close()
	return nil
}

func (s *Smilo) CalcGasLimit(block *types.Block) uint64 {
	return core.CalcGasLimit(block.GasUsed(), block.GasLimit(), s.config.Miner.GasFloor, s.config.Miner.GasCeil)
}
