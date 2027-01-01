//go:build linux
// +build linux

package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/ethereum/go-ethereum/rlp"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft"
	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/ethclient"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
	"go-smilo/src/blockchain/smilobft/params"
)

// startAutonityBFT starts an Istanbul or SportDAO network with the Autonity contract and connects the nodes: they have
// no discovery.
func startAutonityBFT(t *testing.T, engine string, set ...func(config map[string]interface{})) []*node {
	t.Helper()
	nw := newNetwork(t)
	nw.startValidators(writeAutonityBFTGenesis(t, nw.dir, engine, nw.nodes, set...), "eth,net,web3,personal,admin,"+engine)
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			url := enode.NewV4(&other.key.PublicKey, []byte{127, 0, 0, 1}, other.p2pPort, other.p2pPort).URLv4()
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", url))
		}
	}
	waitForBlock(t, nw.nodes, 3)
	return nw.nodes
}

var autonityBFTEngines = []string{"istanbul", "sportdao"}

// autonityBFTDeployer deploys the Autonity contract of the test chains, at block 1.
var autonityBFTDeployer = common.HexToAddress("0x1336000000000000000000000000000000000000")

// An Istanbul and a SportDAO network with the Autonity contract produce blocks and process transactions which pay a
// fee: the fees go to the contract, which every node redistributes when it executes the block. Every validator proposes.
func TestAutonityBFTNetworks(t *testing.T) {
	for _, engine := range autonityBFTEngines {
		engine := engine
		t.Run(engine, func(t *testing.T) {
			nodes := startAutonityBFT(t, engine)
			checkTransactions(t, nodes)
			waitForBlockAfter(t, nodes, 3*uint64(len(nodes)))
			checkSameBlocks(t, nodes)
			checkEveryNodeProposes(t, nodes, 2*uint64(len(nodes)))
		})
	}
}

// The operator raises the minimum gas price of the Autonity contract while a transaction which offers less is waiting.
// It stays out of the blocks: a block with it would be refused by every node which imports it. The chain goes on and
// takes the transactions which pay.
func TestAutonityBFTMinimumGasPrice(t *testing.T) {
	for _, engine := range autonityBFTEngines {
		engine := engine
		t.Run(engine, func(t *testing.T) {
			const before, after = 1_000_000_000, 2_000_000_000
			nodes := startAutonityBFT(t, engine, func(config map[string]interface{}) {
				config["autonityContract"].(map[string]interface{})["minGasPrice"] = before
			})
			recipient := common.HexToAddress("0x00000000000000000000000000000000000000cc")
			client := ethclient.NewClient(nodes[1].client)
			nonce, err := client.NonceAt(context.Background(), nodes[1].address, nil)
			require.NoError(t, err)

			// behind a gap in the nonces, so that it waits
			var cheap common.Hash
			require.NoError(t, nodes[1].client.Call(&cheap, "eth_sendTransaction", map[string]interface{}{
				"from": nodes[1].address, "to": recipient, "value": "0x1", "gas": "0x5208",
				"gasPrice": hexutil.Uint64(before), "nonce": hexutil.Uint64(nonce + 1),
			}))
			// the operator (node 0) raises the minimum
			raise := append(crypto.Keccak256([]byte("setMinimumGasPrice(uint256)"))[:4], common.BigToHash(big.NewInt(after)).Bytes()...)
			sendAndWait(t, nodes, 0, map[string]interface{}{
				"from": nodes[0].address, "to": crypto.CreateAddress(autonityBFTDeployer, 0), "data": hexutil.Bytes(raise),
				"gas": "0x30d40", "gasPrice": hexutil.Uint64(after),
			})
			waitForBlockAfter(t, nodes, 2)
			// the gap is filled: now both transactions can be executed, the second one pays too little
			sendAndWait(t, nodes, 1, map[string]interface{}{
				"from": nodes[1].address, "to": recipient, "value": "0x2a", "gas": "0x5208",
				"gasPrice": hexutil.Uint64(after), "nonce": hexutil.Uint64(nonce),
			})
			// each validator has proposed with the cheap transaction waiting
			waitForBlockAfter(t, nodes, 2*uint64(len(nodes)))
			checkSameBlocks(t, nodes)
			for i, n := range nodes {
				var balance hexutil.Big
				require.NoError(t, n.client.Call(&balance, "eth_getBalance", recipient, "latest"))
				require.Equal(t, int64(42), balance.ToInt().Int64(), "balance on node %d", i)
			}
		})
	}
}

// On a chain with the London fork a transaction can offer more (maxFeePerGas) than it pays. What the block redistributes
// is what was paid to the contract.
func TestAutonityBFTDynamicFee(t *testing.T) {
	for _, engine := range autonityBFTEngines {
		engine := engine
		t.Run(engine, func(t *testing.T) {
			nodes := startAutonityBFT(t, engine, func(config map[string]interface{}) {
				config["berlinBlock"] = 0
				config["londonBlock"] = 0
			})
			recipient := common.HexToAddress("0x00000000000000000000000000000000000000cc")
			sendAndWait(t, nodes, 0, map[string]interface{}{
				"from": nodes[0].address, "to": recipient, "value": "0x2a", "gas": "0x5208",
				"maxFeePerGas": "0x174876e800", "maxPriorityFeePerGas": "0x3b9aca00", // 100 and 1 gwei
			})
			waitForBlockAfter(t, nodes, uint64(len(nodes)))
			checkSameBlocks(t, nodes)
		})
	}
}

// A validator which proposes blocks with a wrong state root gets none of them committed: the others execute a proposal
// before they vote for it, ask for another round and take the block of the next proposer. Node 0 is the faulty one.
func TestFaultyProposerStateRoot(t *testing.T) {
	for _, engine := range []string{"istanbul", "sportdao", "sport"} {
		engine := engine
		t.Run(engine, func(t *testing.T) {
			nw := newNetwork(t)
			faulty := filepath.Join(nw.dir, "geth-faulty")
			cmd := exec.Command("go", "build", "-tags", "faulty", "-o", faulty, "./src/blockchain/smilobft/cmd/geth")
			cmd.Dir = nw.root
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, string(out))
			nw.nodeGeth = func(i int) string {
				if i == 0 {
					return faulty
				}
				return ""
			}
			nw.nodeEnv = func(i int) []string {
				if i == 0 {
					return []string{"FAULTY_PROPOSAL=root"}
				}
				return nil
			}
			var genesis string
			if engine == "sport" {
				genesis = writeSportGenesis(t, nw.dir, nw.nodes)
			} else {
				genesis = writeAutonityBFTGenesis(t, nw.dir, engine, nw.nodes)
			}
			nw.startValidators(genesis, "eth,net,web3,personal,admin,"+engine)
			nodes := nw.nodes
			for i, n := range nodes {
				for _, other := range nodes[i+1:] {
					connectPeer(t, n, other)
				}
			}

			// every honest node was sent a proposal of node 0 and refused it
			for i := 1; i < len(nodes); i++ {
				i := i
				eventually(t, 5*time.Minute, fmt.Sprintf("node %d refuses the proposal", i), func() error {
					log, err := os.ReadFile(filepath.Join(nodes[i].dir, "geth.log"))
					if err != nil {
						return err
					}
					if !regexp.MustCompile(`Failed to verify proposal.*invalid merkle root`).Match(log) {
						return errors.New("not yet")
					}
					return nil
				})
			}
			checkTransactions(t, nodes)
			waitForBlockAfter(t, nodes, 2*uint64(len(nodes)))
			checkSameBlocks(t, nodes)

			head, err := blockNumber(nodes[1].client)
			require.NoError(t, err)
			client := ethclient.NewClient(nodes[1].client)
			for number := uint64(1); number <= head; number++ {
				header, err := client.HeaderByNumber(context.Background(), new(big.Int).SetUint64(number))
				require.NoError(t, err)
				require.NotEqual(t, nodes[0].address, header.Coinbase, "block %d is one of the faulty proposer", number)
			}
		})
	}
}

// checkNoBadBlocks checks that no node was sent a block which it refused to import: the chain can go on after one by a
// round change, so the blocks which the nodes agree on do not show it.
func checkNoBadBlocks(t *testing.T, nodes []*node) {
	t.Helper()
	for i, n := range nodes {
		log, err := os.ReadFile(filepath.Join(n.dir, "geth.log"))
		require.NoError(t, err)
		if at := bytes.Index(log, []byte("BAD BLOCK")); at >= 0 {
			t.Fatalf("node %d refused a block:\n%s", i, log[at:min(at+1500, len(log))])
		}
	}
}

// checkEveryNodeProposes checks that each node is the proposer of one of the last `blocks` blocks or more.
func checkEveryNodeProposes(t *testing.T, nodes []*node, blocks uint64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	head, err := blockNumber(nodes[0].client)
	require.NoError(t, err)
	proposers := map[common.Address]int{}
	for number := head - blocks + 1; number <= head; number++ {
		header, err := ethclient.NewClient(nodes[0].client).HeaderByNumber(ctx, new(big.Int).SetUint64(number))
		require.NoError(t, err)
		proposers[header.Coinbase]++
	}
	for i, n := range nodes {
		require.NotZero(t, proposers[n.address], "node %d proposed none of the last %d blocks: %v", i, blocks, proposers)
	}
}

// checkSameBlocks checks that every node has the same block at each height up to the lowest head.
//
// The sync of a node which catches up imports blocks up to the tip, and an engine whose head is the block of the highest QC
// (Jolteon and the engines made from it) sets the head back a few milliseconds later, so a height which was read as the
// head can have no block for a moment. Such a block is waited for; another block at a height fails at once.
func checkSameBlocks(t *testing.T, nodes []*node) {
	t.Helper()
	checkNoBadBlocks(t, nodes)

	lowest := ^uint64(0)
	for _, n := range nodes {
		head, err := blockNumber(n.client)
		require.NoError(t, err)
		lowest = min(lowest, head)
	}
	for number := uint64(1); number <= lowest; number++ {
		var reference common.Hash
		for i, n := range nodes {
			var header *types.Header
			eventually(t, 2*time.Minute, fmt.Sprintf("block %d on node %d", number, i), func() error {
				ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer cancel()
				var err error
				header, err = ethclient.NewClient(n.client).HeaderByNumber(ctx, new(big.Int).SetUint64(number))
				if !errors.Is(err, smilobft.NotFound) {
					require.NoError(t, err)
				}
				return err
			})
			if i == 0 {
				reference = header.Hash()
			}
			require.Equal(t, reference, header.Hash(), "block %d of node %d", number, i)
		}
	}
}

// writeAutonityBFTGenesis is the genesis of an Istanbul or SportDAO chain whose validators are in the Autonity contract.
func writeAutonityBFTGenesis(t *testing.T, dir, engine string, nodes []*node, set ...func(config map[string]interface{})) string {
	alloc := map[string]interface{}{}
	var (
		validators []common.Address
		users      []map[string]interface{}
	)
	for _, n := range nodes {
		validators = append(validators, n.address)
		alloc[n.address.Hex()] = map[string]string{"balance": "0x100000000000000000000000000000000"}
		url := enode.NewV4(&n.key.PublicKey, []byte{127, 0, 0, 1}, n.p2pPort, n.p2pPort).URLv4()
		users = append(users, map[string]interface{}{"enode": url, "type": "validator", "stake": 100})
	}

	var (
		extra  []byte
		digest common.Hash
		err    error
	)
	if engine == "istanbul" {
		extra, err = types.PrepareExtra(nil, validators)
		require.NoError(t, err)
		digest = types.BFTDigest
	} else {
		payload, err := rlp.EncodeToBytes(&types.SportExtra{Fullnodes: validators, Seal: []byte{}, CommittedSeal: [][]byte{}})
		require.NoError(t, err)
		extra = common.FromHex(fmt.Sprintf("0x%064x%x", 0, payload))
		digest = types.SportDigest
	}

	config := map[string]interface{}{
		"chainId": chainID, "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
		"byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0, "istanbulBlock": 0,
		"isSmilo": true, "isGas": true, "isGasRefunded": true,
		engine: map[string]interface{}{"epoch": 30000, "policy": 0, "block-period": 1, "request-timeout": 10000},
		"autonityContract": map[string]interface{}{
			"deployer": autonityBFTDeployer,
			"operator": nodes[0].address, "minGasPrice": 0, "users": users,
		},
	}
	for _, s := range set {
		s(config)
	}
	path := filepath.Join(dir, "genesis.json")
	writeJSON(t, path, map[string]interface{}{
		"config":     config,
		"extraData":  fmt.Sprintf("0x%x", extra),
		"mixHash":    digest.Hex(),
		"difficulty": "0x1",
		"gasLimit":   "0x20000000",
		"alloc":      alloc,
	})
	return path
}

// onPrague gives the chain of the genesis file every fork up to Prague from the first block, with the system contracts.
func onPrague(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var genesis map[string]interface{}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	require.NoError(t, decoder.Decode(&genesis))
	config := genesis["config"].(map[string]interface{})
	for _, fork := range []string{"istanbulBlock", "berlinBlock", "londonBlock", "shanghaiTime", "cancunTime", "pragueTime"} {
		config[fork] = 0
	}
	alloc := genesis["alloc"].(map[string]interface{})
	for address, code := range map[common.Address][]byte{
		params.BeaconRootsAddress:        params.BeaconRootsCode,
		params.HistoryStorageAddress:     params.HistoryStorageCode,
		params.WithdrawalQueueAddress:    params.WithdrawalQueueCode,
		params.ConsolidationQueueAddress: params.ConsolidationQueueCode,
	} {
		alloc[address.Hex()] = map[string]string{"balance": "0x0", "nonce": "0x1", "code": hexutil.Encode(code)}
	}
	writeJSON(t, path, genesis)
}

// Networks with the forks of Cancun and Prague: a validator makes the system calls of a proposal before it votes, as
// an import does, so the proposals pass and every node imports the blocks.
func TestBFTNetworksOnPrague(t *testing.T) {
	for _, engine := range []string{"istanbul", "sportdao", "sport"} {
		engine := engine
		t.Run(engine, func(t *testing.T) {
			nw := newNetwork(t)
			var genesis string
			if engine == "sport" {
				genesis = writeSportGenesis(t, nw.dir, nw.nodes)
			} else {
				genesis = writeAutonityBFTGenesis(t, nw.dir, engine, nw.nodes)
			}
			onPrague(t, genesis)
			nw.startValidators(genesis, "eth,net,web3,personal,admin,"+engine)
			nodes := nw.nodes
			for i, n := range nodes {
				for _, other := range nodes[i+1:] {
					connectPeer(t, n, other)
				}
			}
			waitForBlock(t, nodes, 3)

			// private transactions on these forks: TestPrivateTransactionsOnNodesWhichAreNotAlike
			recipient := common.HexToAddress("0x00000000000000000000000000000000000000aa")
			sendAndWait(t, nodes, 0, map[string]interface{}{
				"from": nodes[0].address, "to": recipient, "value": "0x2a", "gas": "0x5208", "gasPrice": "0x3b9aca00",
			})
			// a contract which writes its storage, from another node
			sendAndWait(t, nodes, 1, map[string]interface{}{
				"from": nodes[1].address, "data": storeContract, "gas": "0x30d40", "gasPrice": "0x3b9aca00",
			})
			waitForBlockAfter(t, nodes, 2*uint64(len(nodes)))
			checkSameBlocks(t, nodes)

			// the blocks are of Prague, and the history storage contract of every node has the parent of the head
			head, err := blockNumber(nodes[0].client)
			require.NoError(t, err)
			waitForBlock(t, nodes, head)
			header, err := ethclient.NewClient(nodes[0].client).HeaderByNumber(context.Background(), new(big.Int).SetUint64(head))
			require.NoError(t, err)
			require.NotNil(t, header.ParentBeaconRoot)
			require.NotNil(t, header.RequestsHash)
			slot := common.BigToHash(new(big.Int).SetUint64((head - 1) % params.HistoryServeWindow))
			for i, n := range nodes {
				var stored hexutil.Bytes
				require.NoError(t, n.client.Call(&stored, "eth_getStorageAt", params.HistoryStorageAddress, slot, hexutil.Uint64(head)))
				require.Equal(t, header.ParentHash, common.BytesToHash(stored), "node %d", i)
			}
		})
	}
}
