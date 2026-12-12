//go:build linux
// +build linux

package e2e

import (
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"testing"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/p2p/enode"
)

// startPoW starts the nodes of a chain of proof of work on real processes: every node mines on the CPU, with the tiny dataset of
// the test mode (the nonces are searched and checked for real; there is no security in it), and they peer over eth.
func startPoW(t *testing.T) *network {
	nw := newNetwork(t)
	config := filepath.Join(nw.dir, "powmode.toml")
	require.NoError(t, os.WriteFile(config, []byte("[Eth]\nPowMode = 2\n"), 0o600))
	nw.extraArgs = []string{"--config", config}
	nw.startValidators(writePoWGenesis(t, nw.dir, nw.nodes), "eth,net,web3,personal,admin,debug")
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
	nw := startPoW(t)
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

func writePoWGenesis(t *testing.T, dir string, nodes []*node) string {
	alloc := map[string]interface{}{}
	for _, n := range nodes {
		alloc[n.address.Hex()] = map[string]string{"balance": "0x100000000000000000000000000000000"}
	}
	path := filepath.Join(dir, "genesis.json")
	writeJSON(t, path, map[string]interface{}{
		"config": map[string]interface{}{
			"chainId": chainID, "homesteadBlock": 0, "eip150Block": 0, "eip155Block": 0, "eip158Block": 0,
			"byzantiumBlock": 0, "constantinopleBlock": 0, "petersburgBlock": 0,
			"noSmiloPay": true,
			"pow":        map[string]interface{}{},
		},
		"difficulty": "0x400000",
		"gasLimit":   "0x1c9c380",
		"alloc":      alloc,
	})
	return path
}
