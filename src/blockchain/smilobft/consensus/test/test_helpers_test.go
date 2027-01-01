package test

import (
	"context"
	"crypto/ecdsa"
	"fmt"
	ethmath "github.com/ethereum/go-ethereum/common/math"
	"math"
	"math/big"
	"os"
	"sort"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"go-smilo/src/blockchain/smilobft/crypto/blst"

	"github.com/stretchr/testify/require"
	"golang.org/x/sync/errgroup"

	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/log"
	"go-smilo/src/blockchain/smilobft/core"
	"go-smilo/src/blockchain/smilobft/core/txpool/legacypool"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/eth/downloader"
	"go-smilo/src/blockchain/smilobft/eth/ethconfig"
	"go-smilo/src/blockchain/smilobft/miner"
	"go-smilo/src/blockchain/smilobft/node"
	"go-smilo/src/blockchain/smilobft/p2p"
	"go-smilo/src/blockchain/smilobft/params"
)

const defaultStake = 100

func makeGenesis(t *testing.T, nodes map[string]*testNode, names []string) *core.Genesis {
	// generate genesis block
	genesis := core.DefaultGenesisBlock()
	genesis.ExtraData = nil
	genesis.GasLimit = 10000000000
	genesis.GasUsed = 0
	genesis.Timestamp = 0
	genesis.Nonce = 0
	genesis.Mixhash = types.BFTDigest

	genesis.Difficulty = big.NewInt(1)

	genesis.Config = params.TestChainConfig
	genesis.Config.Tendermint = &params.TendermintConfig{}
	genesis.Config.Ethash = nil
	// the contract upgrade ships the new bytecode and abi in one transaction, which is larger
	// than the default limit of the pool (32KB): use the largest limit the config accepts
	genesis.Config.CustomTransactionSizeLimit = 128
	genesis.Config.AutonityContractConfig = &params.AutonityContractGenesis{
		MinBaseFee:       0,
		EpochPeriod:      5,
		UnbondingPeriod:  5,
		BlockPeriod:      1,
		MaxCommitteeSize: 21,
	}

	// the epochs of the tests are short: the omission accountability needs an epoch longer than
	// delta + lookbackWindow - 1 (Autonity 1.1.1), its defaults (5 and 40) are made for epochs of hundreds of blocks
	omission := *params.DefaultOmissionAccountabilityConfig
	omission.Delta = 2
	omission.LookbackWindow = 2
	// The tests start few validators, one of them with a stake which is no part of the quorum: its precommits are
	// not always in the activity proof of a block, and a validator which was inactive in all of a (short) epoch is
	// jailed: the committee loses it. The tests of the omission accountability are not these ones.
	omission.InactivityThreshold = 10000
	genesis.Config.OmissionAccountabilityConfig = &omission
	// the oracle checks that two vote periods fit in an epoch
	genesis.Config.OracleContractConfig = &params.OracleContractGenesis{VotePeriod: 2}

	genesis.Alloc = core.GenesisAlloc{}
	for _, validator := range nodes {
		genesis.Alloc[crypto.PubkeyToAddress(validator.nodeKey.PublicKey)] = core.GenesisAccount{
			Balance: new(big.Int).Exp(big.NewInt(2), big.NewInt(128), nil),
		}
	}

	validators := make([]*params.Validator, 0, len(nodes))
	for _, name := range names {
		stake := big.NewInt(defaultStake)
		//stake := new(big.Int).Exp(big.NewInt(10), big.NewInt(50), nil)
		if strings.HasPrefix(name, ValidatorPrefix) {
			nodeAddr := crypto.PubkeyToAddress(nodes[name].nodeKey.PublicKey)
			validators = append(validators, &params.Validator{
				NodeAddress:    &nodeAddr,
				OracleAddress:  crypto.PubkeyToAddress(nodes[name].oracleKey.PublicKey),
				Enode:          nodes[name].url,
				Treasury:       nodeAddr,
				BondedStake:    stake,
				ConsensusKey:   nodes[name].consensusKey.PublicKey().Marshal(),
				CommissionRate: new(big.Int).SetUint64(0),
			})
		}
	}

	genesis.Config.AutonityContractConfig.Validators = validators
	setTokenTotals(genesis)
	err := genesis.Config.AutonityContractConfig.Prepare(params.AutonityVersionTendermint)
	require.NoError(t, err)
	return genesis
}

func makeNodeConfig(t *testing.T, genesis *core.Genesis, nodekey *ecdsa.PrivateKey, consensusKey blst.SecretKey, listenAddr, acnListenerAddr string, rpcPort int, inRate, outRate int64) (*node.Config, *ethconfig.Config) {
	// Define the basic configurations for the Ethereum node
	datadir, err := os.MkdirTemp("", "")
	require.NoError(t, err)

	if listenAddr == "" {
		listenAddr = "0.0.0.0:0"
	}

	nodeConfig := &node.Config{
		ConsensusKey: consensusKey,
		Name:         "autonity",
		Version:      params.Version,
		DataDir:      datadir,
		P2P: p2p.Config{
			ListenAddr:  listenAddr,
			NoDiscovery: true,
			PrivateKey:  nodekey,
			MaxPeers:    25,
		},
		ConsensusP2P: p2p.Config{
			ListenAddr:  acnListenerAddr,
			NoDiscovery: true,
			MaxPeers:    10000,
			PrivateKey:  nodekey,
		},
	}
	nodeConfig.HTTPHost = "127.0.0.1"
	nodeConfig.HTTPPort = rpcPort

	if inRate != 0 || outRate != 0 {
		nodeConfig.P2P.IsRated = true
		nodeConfig.P2P.InRate = inRate
		nodeConfig.P2P.OutRate = outRate
	}

	ethConfig := &ethconfig.Config{
		Genesis:         genesis,
		NetworkId:       genesis.Config.ChainID.Uint64(),
		SyncMode:        downloader.FullSync,
		DatabaseCache:   256,
		DatabaseHandles: 256,
		TxPool:          legacypool.DefaultConfig,
		Miner:           miner.Config{Etherbase: crypto.PubkeyToAddress(nodekey.PublicKey)},
	}
	return nodeConfig, ethConfig
}

func startTestControllers(t *testing.T, test *testCase, peers map[string]*testNode, errorOnTx bool) {
	const blocksToWait = 100

	txs := make(map[uint64]int) // blockNumber to count

	test.validatorsCanBeStopped = new(int64)
	wg, ctx := errgroup.WithContext(context.Background())

	for index, peer := range peers {
		index := index
		peer := peer

		logger := log.New("addr", crypto.PubkeyToAddress(peer.nodeKey.PublicKey).String(), "idx", index)

		// a byzantine validator does not follow the test
		if _, ok := test.maliciousPeers[index]; ok {
			atomic.AddInt64(test.validatorsCanBeStopped, 1)
			continue
		}

		wg.Go(func() error {
			return runNode(ctx, peer, test, peers, logger, index, blocksToWait, errorOnTx)
		})
	}
	err := wg.Wait()
	if err != nil {
		if test.topology != nil {
			fmt.Println(test.topology.DumpTopology(peers))
		}
		t.Fatal(err)
	}

	keys := make([]int, 0, len(txs))
	for key := range txs {
		keys = append(keys, int(key))
	}
	sort.Ints(keys)

	for _, key := range keys {
		count := txs[uint64(key)]
		fmt.Printf("block %d has %d transactions\n", key, count)
	}

	for index, peer := range peers {
		peer.transactionsMu.Lock()
		fmt.Printf("Validator %s has %d transactions\n", index, len(peer.transactions))
		peer.transactionsMu.Unlock()
	}

	minHeight := checkAndReturnMinHeight(t, test, peers)
	checkBlockConsistence(t, minHeight, peers, test)
	fmt.Println("\nTransactions OK")
}

func runHook(validatorHook hook, test *testCase, block *types.Block, validator *testNode, index string) error {
	if validatorHook == nil {
		return nil
	}

	err := validatorHook(block, validator, test, time.Now())
	if err != nil {
		return fmt.Errorf("error while executing hook for validator index %s and block %v, err %v",
			index, block.NumberU64(), err)
	}

	return nil
}

func runNode(ctx context.Context, peer *testNode, test *testCase, peers map[string]*testNode, logger log.Logger, index string, blocksToWait int, errorOnTx bool) error {
	var err error
	testCanBeStopped := new(uint32)

	periodicChecks := time.NewTicker(100 * time.Millisecond)
	defer periodicChecks.Stop()

	isExternalUser := isExternalUser(index)
	if isExternalUser {
		atomic.AddInt64(test.validatorsCanBeStopped, 1)
	}

wgLoop:
	for {
		select {
		case ev := <-peer.eventChan:
			// the chain events carry the header: the test looks at the block
			evBlock := peer.service.BlockChain().GetBlock(ev.Header.Hash(), ev.Header.Number.Uint64())
			if evBlock == nil {
				continue
			}

			if test.topology != nil && test.topology.WithChanges() {
				err = test.topology.ConnectNodesForIndex(index, peers)
				if err != nil {
					return err
				}
			}

			if _, ok := peer.blocks[evBlock.NumberU64()]; ok {
				continue
			}

			// before hook
			err = runHook(test.getBeforeHook(index), test, evBlock, peer, index)
			if err != nil {
				return err
			}

			if peer.stoppedForEver {
				// it will never reach the last block: count it as done, so the others can finish
				atomic.AddInt64(test.validatorsCanBeStopped, 1)
				return nil
			}

			peer.blocks[evBlock.NumberU64()] = block{evBlock.Hash(), len(evBlock.Transactions())}
			peer.lastBlock = evBlock.NumberU64()

			logger.Info("last mined block", "peer", index,
				"num", peer.lastBlock, "hash", peer.blocks[evBlock.NumberU64()].hash,
				"txCount", peer.blocks[evBlock.NumberU64()].txs)

			if atomic.LoadUint32(testCanBeStopped) == 1 {
				if atomic.LoadInt64(test.validatorsCanBeStopped) == int64(len(peers)) {
					break wgLoop
				}
				if atomic.LoadInt64(test.validatorsCanBeStopped) > int64(len(peers)) {
					return fmt.Errorf("something is wrong. %d of %d peers are ready to be stopped", atomic.LoadInt64(test.validatorsCanBeStopped), uint32(len(peers)))
				}
				continue
			}

			// after hook
			err = runHook(test.getAfterHook(index), test, evBlock, peer, index)
			if err != nil {
				return err
			}

			if test.topology != nil && test.topology.WithChanges() {
				err = test.topology.CheckTopologyForIndex(index, peers)
				if err != nil {
					logger.Error("check topology err", "index", index, "block", peer.lastBlock, "err", err)
					return err
				}
			}

			if int(peer.lastBlock) > test.numBlocks {
				// all transactions were included into the chain
				if errorOnTx && !isExternalUser {
					peer.transactionsMu.Lock()
					if len(peer.transactions) == 0 {
						if atomic.CompareAndSwapUint32(testCanBeStopped, 0, 1) {
							atomic.AddInt64(test.validatorsCanBeStopped, 1)
						}
					}
					peer.transactionsMu.Unlock()
				} else {
					if atomic.CompareAndSwapUint32(testCanBeStopped, 0, 1) {
						atomic.AddInt64(test.validatorsCanBeStopped, 1)
					}
				}
			}

			if !isExternalUser && peer.isRunning && int(peer.lastBlock) >= test.numBlocks+blocksToWait {
				if errorOnTx {
					pending, queued := peer.service.TxPool().Stats()
					// log warnings of leftover transactions rather than to fail the test since we have test case to verify TX get mined.
					if pending > 0 {
						log.Warn("after a new block it should be 0 pending transactions got %d. block %d", pending, evBlock.Number().Uint64())
					}
					if queued > 0 {
						log.Warn("after a new block it should be 0 queued transactions got %d. block %d", queued, evBlock.Number().Uint64())
					}

					peer.transactionsMu.Lock()
					pendingTransactions := len(peer.transactions)
					havePendingTransactions := pendingTransactions != 0
					peer.transactionsMu.Unlock()

					if havePendingTransactions {
						var txsChainCount int64
						for _, txsBlockCount := range peer.txsChainCount {
							txsChainCount += txsBlockCount
						}
						log.Warn("a peer %s still have transactions to be mined %d. block %d. Total sent %d, total mined %d",
							index,
							pendingTransactions, evBlock.Number().Uint64(),
							atomic.LoadInt64(peer.txsSendCount), txsChainCount)
					}
				}
			}

			if isExternalUser {
				return fmt.Errorf("external user %v got a block %d, topology %v",
					index, evBlock.NumberU64(), test.topology.DumpTopology(peers))
			}
		case innerErr := <-peer.subscription.Err():
			if innerErr != nil {
				return fmt.Errorf("error in blockchain %q", innerErr)
			}

			time.Sleep(500 * time.Millisecond)

			// after hook
			err = runHook(test.getAfterHook(index), test, nil, peer, index)
			if err != nil {
				return err
			}
		case <-ctx.Done():
			return ctx.Err()
		case <-periodicChecks.C:
			if isExternalUser {
				if atomic.LoadInt64(test.validatorsCanBeStopped) == int64(len(peers)) {
					break wgLoop
				}
			}
		}
	}
	return nil
}

func checkAndReturnMinHeight(t *testing.T, test *testCase, validators map[string]*testNode) uint64 {
	// check that all nodes reached the same minimum blockchain height
	minHeight := uint64(math.MaxUint64)
	for index, validator := range validators {
		if isExternalUser(index) {
			continue
		}
		if _, ok := test.maliciousPeers[index]; ok || validator.stoppedForEver {
			// don't check chain for malicious peers and for those which were stopped for good
			continue
		}

		validatorBlock := validator.lastBlock
		if minHeight > validatorBlock {
			minHeight = validatorBlock
		}

		if validatorBlock < uint64(test.numBlocks) {
			t.Fatalf("a validator is behind the network index %s and block %v - expected %d",
				index, validatorBlock, test.numBlocks)
		}
	}
	return minHeight
}

func checkBlockConsistence(t *testing.T, minHeight uint64, validators map[string]*testNode, test *testCase) {
	// check that all nodes got the same blocks
	for i := uint64(1); i <= minHeight; i++ {
		blockHash := validators["V0"].service.BlockChain().GetBlockByNumber(i).Hash()
		for index, validator := range validators {
			if isExternalUser(index) {
				continue
			}
			if _, ok := test.maliciousPeers[index]; ok || validator.stoppedForEver {
				continue
			}

			hash := validator.service.BlockChain().GetBlockByNumber(i).Hash()
			if hash != blockHash {
				t.Fatalf("validators %d and %s have different blocks %d - %q vs %s at test: %s",
					0, index, i, hash.String(), blockHash.String(), test.name)
			}
		}
	}
}

func isExternalUser(index string) bool {
	return strings.HasPrefix(index, "E")
}

// maliciousTest fails when the byzantine validator made no block with a changed committee (the
// test would prove nothing), or when an honest validator kept one of them.
func maliciousTest(t *testing.T, test *testCase, validators map[string]*testNode) {
	// the nodes still run: the byzantine one goes on making blocks and writing them down
	test.changedValidators.Read(func() {
		made := len(test.addedValidatorsBlocks) + len(test.removedValidatorsBlocks)
		t.Logf("blocks the byzantine validator made with a changed committee: added %d, removed %d", len(test.addedValidatorsBlocks), len(test.removedValidatorsBlocks))
		if made == 0 {
			t.Error("the byzantine validator made no block with a changed committee: nothing was tested")
		}
		for index, validator := range validators {
			if _, ok := test.maliciousPeers[index]; ok {
				continue
			}
			for number, block := range validator.blocks {
				if n, ok := test.addedValidatorsBlocks[block.hash]; ok {
					t.Errorf("a block with an added validator (%d) was kept by %s as block %d", n, index, number)
				}
				if n, ok := test.removedValidatorsBlocks[block.hash]; ok {
					t.Errorf("a block with a removed validator (%d) was kept by %s as block %d", n, index, number)
				}
			}
		}
	})
}

// setTokenTotals sets what the genesis sequence checks the contract against (Autonity 1.1.1): the validators are
// minted and bonded their stake, nothing else is. It is called again after the genesis hook of a test, which may
// change the stakes.
func setTokenTotals(genesis *core.Genesis) {
	total := new(big.Int)
	for _, v := range genesis.Config.AutonityContractConfig.Validators {
		total.Add(total, v.BondedStake)
	}
	genesis.Config.AutonityContractConfig.TokenMint = (*ethmath.HexOrDecimal256)(new(big.Int).Set(total))
	genesis.Config.AutonityContractConfig.TokenBond = (*ethmath.HexOrDecimal256)(new(big.Int).Set(total))
}
