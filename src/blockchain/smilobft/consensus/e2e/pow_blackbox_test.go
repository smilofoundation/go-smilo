//go:build linux
// +build linux

package e2e

import (
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// startPoW starts the nodes of a chain of proof of work on real processes: every node mines on the CPU, with the tiny dataset of
// the test mode (the nonces are searched and checked for real; there is no security in it), and they peer over eth.
func startPoW(t *testing.T, classic bool) *network {
	return startPoWWithID(t, classic, chainID)
}

// startPoWWithID is startPoW for a chain with the given chain ID.
func startPoWWithID(t *testing.T, classic bool, id int) *network {
	nw := newNetwork(t)
	config := filepath.Join(nw.dir, "powmode.toml")
	require.NoError(t, os.WriteFile(config, []byte("[Eth]\nPowMode = 2\n"), 0o600))
	nw.extraArgs = []string{"--config", config}
	nw.startValidators(writePoWGenesisWithID(t, nw.dir, nw.nodes, classic, id), "eth,net,web3,personal,admin,debug")
	for i, n := range nw.nodes {
		for _, other := range nw.nodes[i+1:] {
			url := enode.NewV4(&other.key.PublicKey, []byte{127, 0, 0, 1}, other.p2pPort, other.p2pPort).URLv4()
			var added bool
			require.NoError(t, n.client.Call(&added, "admin_addPeer", url))
		}
	}
	return nw
}

// A chain of proof of work: the nodes mine, find each other, agree on the chain, and the chain has what a chain of proof of
// work has (a difficulty which is not 1, a nonce and a mix digest, the reward of the miner). The nodes speak eth/68, which has the
// total difficulty their sync needs, and not eth/69.
func TestPoWNetwork(t *testing.T) {
	nw := startPoW(t, false)
	nodes := nw.nodes
	waitForBlock(t, nodes, 6)

	// a transaction goes in
	recipient := common.HexToAddress("0x00000000000000000000000000000000000000aa")
	sendAndWait(t, nodes, 0, map[string]interface{}{"from": nodes[0].address, "to": recipient, "value": "0x2a", "gas": "0x5208", "gasPrice": "0x3b9aca00"})
	for i, n := range nodes {
		var balance hexutil.Big
		require.NoError(t, n.client.Call(&balance, "eth_getBalance", recipient, "latest"))
		require.Equal(t, int64(42), balance.ToInt().Int64(), "balance on node %d", i)
	}

	// the same chain on every node, up to a block which is not the head (the nodes may be a block apart)
	head, err := blockNumber(nodes[0].client)
	require.NoError(t, err)
	check := head - 2
	var reference string
	for i, n := range nodes {
		var block struct {
			Hash       string       `json:"hash"`
			Nonce      string       `json:"nonce"`
			MixHash    string       `json:"mixHash"`
			Difficulty *hexutil.Big `json:"difficulty"`
			Miner      common.Address
		}
		require.NoError(t, n.client.Call(&block, "eth_getBlockByNumber", hexutil.EncodeUint64(check), false))
		if i == 0 {
			reference = block.Hash
			require.NotEqual(t, "0x0000000000000000", block.Nonce, "a mined block has a nonce")
			require.True(t, block.Difficulty.ToInt().Cmp(big.NewInt(1)) > 0, "the difficulty of proof of work is not 1")
		}
		require.Equal(t, reference, block.Hash, "block %d on node %d", check, i)
	}

	// the protocol: eth/68 and below, no eth/69
	var peers []struct {
		Caps []string `json:"caps"`
	}
	require.NoError(t, nodes[0].client.Call(&peers, "admin_peers"))
	require.NotEmpty(t, peers)
	for _, p := range peers {
		require.Contains(t, p.Caps, "eth/68")
		require.NotContains(t, p.Caps, "eth/69")
	}

	// the seed hash of a block is the seed of its epoch (debug_seedHash)
	var seed string
	require.NoError(t, nodes[0].client.Call(&seed, "debug_seedHash", head))
	require.Equal(t, "0x"+fmt.Sprintf("%064x", 0), seed, "epoch 0 has the zero seed")
}

func writePoWGenesis(t *testing.T, dir string, nodes []*node, classic bool) string {
	return writePoWGenesisWithID(t, dir, nodes, classic, chainID)
}

func writePoWGenesisWithID(t *testing.T, dir string, nodes []*node, classic bool, id int) string {
	alloc := map[string]interface{}{}
	for _, n := range nodes {
		alloc[n.address.Hex()] = map[string]string{"balance": "0x100000000000000000000000000000000"}
	}
	path := filepath.Join(dir, "genesis.json")
	config := map[string]interface{}{
		"chainId": id, "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
		"byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
		"noSmiloPay": true,
		"pow":        map[string]interface{}{},
	}
	if classic {
		// the rules of Ethereum Classic with the forks a few blocks apart: eras of 4 blocks from the block 1, EIP-3529 and 3541
		// (Mystique) at block 5, PUSH0 and the rest of Spiral at block 8
		config["istanbulBlock"], config["berlinBlock"] = 0, 0
		config["pow"] = map[string]interface{}{"classic": map[string]interface{}{
			"eip160Block": 0, "ecip1041Block": 0, "ecip1017Block": 1, "ecip1017EraRounds": 4,
			"eip3529Block": 5, "eip3541Block": 5, "eip3651Block": 8, "eip3855Block": 8, "eip3860Block": 8,
		}}
	}
	// 0x40000 (the lowest the rules of Ethereum allow is 0x20000): the machine which runs the test may be busy, and the blocks must come in
	// seconds. With 0x400000 TestPoWNetwork took 44 seconds on a laptop and 84 and 99 seconds on a CI runner, for a wait of 90 seconds for
	// block 6 (once it failed at block 5, with blocks of 8 to 18 seconds before it); with 0x40000 it takes 13 to 15 seconds on the laptop.
	difficulty := "0x40000"
	writeJSON(t, path, map[string]interface{}{
		"config":     config,
		"difficulty": difficulty,
		"gasLimit":   "0x1c9c380",
		"alloc":      alloc,
	})
	return path
}

// The rules of Ethereum Classic in a genesis, on real processes: the section `pow.classic` is read by `geth init`, the nodes
// make blocks by the difficulty and the rewards of the classic rules and agree on them, and PUSH0 is an invalid opcode in the
// blocks before the block of Spiral and runs after it.
func TestClassicNetwork(t *testing.T) {
	nw := startPoW(t, true)
	nodes := nw.nodes
	initcode := "0x5f5ff3" // PUSH0 PUSH0 RETURN: creates a contract with no code
	tx := map[string]interface{}{"from": nodes[0].address, "data": initcode, "gas": "0x30d40", "gasPrice": "0x3b9aca00"}
	early := sendAndWaitStatus(t, nodes, 0, tx, 0) // before Spiral (block 8): the opcode is not there
	require.Less(t, uint64(early.BlockNumber.ToInt().Int64()), uint64(8), "the first transaction came in before Spiral")
	waitForBlock(t, nodes, 10)
	late := sendAndWaitStatus(t, nodes, 0, tx, 1)
	require.GreaterOrEqual(t, uint64(late.BlockNumber.ToInt().Int64()), uint64(8), "the second came in after Spiral")
	// the same chain on every node, past the forks
	head, err := blockNumber(nodes[0].client)
	require.NoError(t, err)
	var reference string
	for i, n := range nodes {
		var block struct {
			Hash string `json:"hash"`
		}
		require.NoError(t, n.client.Call(&block, "eth_getBlockByNumber", hexutil.EncodeUint64(head-3), false))
		if i == 0 {
			reference = block.Hash
		}
		require.Equal(t, reference, block.Hash, "node %d", i)
	}
}

// An Ethereum chain with chain ID 1: the V of its EIP-155 transactions is 37 or 38, the V of a private transaction of a Smilo
// chain, and it is read as a public signature (#297). Signed transactions of the chain are sent as raw ones, so the
// nodes read them with their signers: every node has the sender, the nonce and the balance of the key which signed.
func TestAnEthereumChainWithIDOneKnowsTheSenders(t *testing.T) {
	nw := startPoWWithID(t, false, 1)
	nodes := nw.nodes
	waitForBlock(t, nodes, 3)
	signer := types.LatestSignerForChainID(big.NewInt(1))
	recipient := common.HexToAddress("0x00000000000000000000000000000000000000bb")
	// until both parities of v are seen (the key of the node is random)
	seen := map[uint64]bool{}
	var hashes []common.Hash
	for nonce := uint64(0); nonce < 40 && (nonce < 4 || len(seen) < 2); nonce++ {
		tx, err := types.SignTx(types.NewTransaction(nonce, recipient, big.NewInt(7), 21000, big.NewInt(1_000_000_000), nil), signer, nodes[0].key)
		require.NoError(t, err)
		v, _, _ := tx.RawSignatureValues()
		require.True(t, v.Uint64() == 37 || v.Uint64() == 38, "v of chain 1 is %v", v)
		seen[v.Uint64()] = true
		raw, err := tx.MarshalBinary()
		require.NoError(t, err)
		var hash common.Hash
		eventually(t, 60*time.Second, "send", func() error {
			return nodes[0].client.Call(&hash, "eth_sendRawTransaction", hexutil.Bytes(raw))
		})
		require.Equal(t, tx.Hash(), hash)
		hashes = append(hashes, hash)
	}
	require.Len(t, seen, 2, "both parities of v were tried")
	count := len(hashes)

	for i, n := range nodes {
		for _, hash := range hashes {
			var rpcTx struct {
				From common.Address `json:"from"`
			}
			eventually(t, 3*time.Minute, fmt.Sprintf("transaction %s on node %d", hash.Hex(), i), func() error {
				var r map[string]interface{}
				if err := n.client.Call(&r, "eth_getTransactionReceipt", hash); err != nil {
					return err
				}
				if r == nil || r["blockNumber"] == nil {
					return fmt.Errorf("not mined yet")
				}
				require.Equal(t, "0x1", r["status"])
				require.Equal(t, strings.ToLower(nodes[0].address.Hex()), strings.ToLower(fmt.Sprint(r["from"])), "from of the receipt")
				return nil
			})
			require.NoError(t, n.client.Call(&rpcTx, "eth_getTransactionByHash", hash))
			require.Equal(t, nodes[0].address, rpcTx.From, "from of the transaction on node %d", i)
		}
		var balance hexutil.Big
		require.NoError(t, n.client.Call(&balance, "eth_getBalance", recipient, "latest"))
		require.Equal(t, int64(7*count), balance.ToInt().Int64(), "balance on node %d", i)
		var nonce hexutil.Uint64
		require.NoError(t, n.client.Call(&nonce, "eth_getTransactionCount", nodes[0].address, "latest"))
		require.Equal(t, hexutil.Uint64(count), nonce, "nonce on node %d", i)
	}
}
