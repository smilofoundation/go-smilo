//go:build linux
// +build linux

package e2e

import (
	"context"
	"crypto/ecdsa"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"math/big"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/ethereum/go-ethereum/crypto"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/core/types"
	"go-smilo/src/blockchain/smilobft/rpc"
)

// More transactions wait than fit one message between validators (10 MiB): the leaders leave some for the next blocks and the
// chain goes on. A leader which took all it could by its gas would make a proposal which no validator takes, and so would every
// leader after it.
func TestBigTransactionsDoNotStopTheChain(t *testing.T) {
	engines := []struct {
		name    string
		genesis func(t *testing.T, dir string, nodes []*node) string
	}{
		{"chainedhotstuff", writeChainedHotStuffGenesis}, // votes to the leader, over the eth server
		{"qbft", writeQBFTGenesis},                       // votes to all, over the eth server
		{"tendermint", writeGenesis},                     // the consensus network (ACN)
	}
	for _, engine := range engines {
		t.Run(engine.name, func(t *testing.T) {
			testBigTransactions(t, engine.genesis)
		})
	}
}

func testBigTransactions(t *testing.T, writeEngineGenesis func(t *testing.T, dir string, nodes []*node) string) {
	const (
		accounts = 8
		each     = 64       // the queued transactions one account may have at a slot each
		data     = 30 << 10 // near the largest transaction these chains take by default (32 KiB)
	)
	nw := newNetwork(t)
	nodes := nw.nodes

	keys := make([]*ecdsa.PrivateKey, accounts)
	for i := range keys {
		key, err := crypto.GenerateKey()
		require.NoError(t, err)
		keys[i] = key
	}
	path := writeEngineGenesis(t, nw.dir, nodes)
	raw, err := ioutil.ReadFile(path)
	require.NoError(t, err)
	var genesis map[string]interface{}
	require.NoError(t, json.Unmarshal(raw, &genesis))
	for _, key := range keys {
		genesis["alloc"].(map[string]interface{})[crypto.PubkeyToAddress(key.PublicKey).Hex()] = map[string]string{"balance": "0x100000000000000000000000000000000"}
	}
	genesis["gasLimit"] = "0x20000000"
	writeJSON(t, path, genesis)

	nw.startValidators(path, "eth,net,web3,personal,admin")
	for i, n := range nodes {
		for _, other := range nodes[i+1:] {
			connectPeer(t, n, other)
		}
	}
	waitForBlock(t, nodes, 3)

	var id hexutil.Big
	require.NoError(t, nodes[0].client.Call(&id, "eth_chainId"))
	signer := types.LatestSignerForChainID((*big.Int)(&id))
	sign := func(key *ecdsa.PrivateKey, nonce uint64) hexutil.Bytes {
		to := common.HexToAddress("0x00000000000000000000000000000000000000bb")
		tx, err := types.SignNewTx(key, signer, &types.LegacyTx{Nonce: nonce, GasPrice: big.NewInt(1e11), Gas: 200000, To: &to, Data: make([]byte, data)})
		require.NoError(t, err)
		out, err := tx.MarshalBinary()
		require.NoError(t, err)
		return out
	}
	// every node has the transactions which wait for the first one of their account
	for _, key := range keys {
		for nonce := uint64(1); nonce < each; nonce++ {
			tx := sign(key, nonce)
			for i, n := range nodes {
				var hash common.Hash
				if err := n.client.Call(&hash, "eth_sendRawTransaction", tx); err != nil {
					require.Contains(t, err.Error(), "already known", "node %d, nonce %d", i, nonce)
				}
			}
		}
	}
	// ... and then all of them can be in a block at once, on every node
	first := make([]hexutil.Bytes, len(keys))
	for i, key := range keys {
		first[i] = sign(key, 0)
	}
	start, err := blockNumber(nodes[0].client)
	require.NoError(t, err)
	for _, n := range nodes {
		batch := make([]rpc.BatchElem, len(first))
		for i := range first {
			batch[i] = rpc.BatchElem{Method: "eth_sendRawTransaction", Args: []interface{}{first[i]}, Result: new(common.Hash)}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		require.NoError(t, n.client.BatchCallContext(ctx, batch))
		cancel()
	}

	eventually(t, 90*time.Second, "all transactions are in blocks", func() error {
		for _, key := range keys {
			var nonce hexutil.Uint64
			if err := nodes[0].client.Call(&nonce, "eth_getTransactionCount", crypto.PubkeyToAddress(key.PublicKey), "latest"); err != nil {
				return err
			}
			if uint64(nonce) != each {
				head, _ := blockNumber(nodes[0].client)
				return fmt.Errorf("an account has %d of %d, head %d (was %d)", uint64(nonce), each, head, start)
			}
		}
		return nil
	})
	head, err := blockNumber(nodes[0].client)
	require.NoError(t, err)
	waitForBlock(t, nodes, head+3)
	for number := start; number <= head; number++ {
		var size struct {
			Size         hexutil.Uint64
			Transactions []common.Hash
		}
		require.NoError(t, nodes[0].client.Call(&size, "eth_getBlockByNumber", hexutil.EncodeUint64(number), false))
		if len(size.Transactions) > 0 {
			t.Logf("block %d: %d transactions, %d bytes", number, len(size.Transactions), uint64(size.Size))
		}
		require.Less(t, uint64(size.Size), uint64(10<<20), "block %d", number)
	}
}
