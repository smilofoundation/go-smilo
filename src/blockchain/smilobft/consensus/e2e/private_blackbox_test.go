//go:build linux
// +build linux

package e2e

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/ethereum/go-ethereum/common"
	"github.com/ethereum/go-ethereum/common/hexutil"
	"github.com/stretchr/testify/require"

	"go-smilo/src/blockchain/smilobft/ethclient"
)

// The nodes of a network are not alike for a private transaction: here nodes 0 and 1 are parties
// of the ones sent, node 2 is not and node 3 has no vault. All of them have to take the same blocks
// (#291), also on a chain with London, whose base fee is above the gas price of 0 which a private
// transaction has (#290).
func TestPrivateTransactionsOnNodesWhichAreNotAlike(t *testing.T) {
	for _, c := range []struct {
		engine string
		prague bool
	}{
		{"istanbul", false}, {"sportdao", false}, {"sport", false}, {"tendermint", false},
		{"istanbul", true}, {"sportdao", true}, {"sport", true}, {"tendermint", true},
	} {
		engine, prague, name := c.engine, c.prague, c.engine
		if prague {
			name += "-prague"
		}
		t.Run(name, func(t *testing.T) {
			nw := newNetwork(t)
			nw.nodeEnv = func(i int) []string {
				if i == 3 {
					return []string{"PRIVATE_CONFIG=ignore"}
				}
				return nil
			}
			var genesis string
			switch engine {
			case "sport":
				genesis = writeSportGenesis(t, nw.dir, nw.nodes)
			case "tendermint":
				genesis = writeGenesis(t, nw.dir, nw.nodes)
			default:
				genesis = writeAutonityBFTGenesis(t, nw.dir, engine, nw.nodes)
			}
			if prague {
				onPrague(t, genesis)
			}
			nw.startValidators(genesis, "eth,net,web3,personal,admin,"+engine)
			nodes := nw.nodes
			if engine != "tendermint" {
				for i, n := range nodes {
					for _, other := range nodes[i+1:] {
						connectPeer(t, n, other)
					}
				}
			}
			waitForBlock(t, nodes, 3)

			checkPrivateCannotMoveCoin(t, nodes)
			checkPrivatePayload(t, nodes)
			checkPrivateGas(t, nodes)

			waitForBlockAfter(t, nodes, uint64(len(nodes)))
			checkSameBlocks(t, nodes)
		})
	}
}

// bankSink is who the contract of checkPrivateCannotMoveCoin pays.
var bankSink = common.HexToAddress("0x00000000000000000000000000000000000000d1")

// A public contract which sends coin when it is called is called by a private transaction: the
// coin must not move, the nodes which run the payload would have another state than the others.
// The same call by a public transaction moves it.
func checkPrivateCannotMoveCoin(t *testing.T, nodes []*node) {
	t.Helper()
	// CALL bankSink with 1000 wei, after the code which deploys it
	bank := "0x6023600c60003960236000f3" + "60006000600060006103e873" + bankSink.Hex()[2:] + "5af100"
	deployed := sendAndWait(t, nodes, 0, map[string]interface{}{
		"from": nodes[0].address, "data": bank, "value": "0x2710", "gas": "0x30d40", "gasPrice": "0x3b9aca00",
	})
	require.NotNil(t, deployed.ContractAddress)

	balance := func(want int64, what string) {
		t.Helper()
		for i, n := range nodes {
			var have hexutil.Big
			require.NoError(t, n.client.Call(&have, "eth_getBalance", bankSink, "latest"))
			require.Equal(t, want, have.ToInt().Int64(), "%s, node %d", what, i)
		}
	}
	sendAndWait(t, nodes, 0, map[string]interface{}{
		"from": nodes[0].address, "to": deployed.ContractAddress, "data": "0x01", "gas": "0x30d40",
		"gasPrice": "0x0", "privateFor": []string{nodes[1].publicKey},
	})
	balance(0, "after the private call")
	checkSameBlocks(t, nodes)

	// a payload which fails: only the parties know, the block is the same for all
	var reverts common.Hash
	require.NoError(t, nodes[0].client.Call(&reverts, "eth_sendTransaction", map[string]interface{}{
		// no gasPrice: the node gives a private transaction 0, not the fee fields of London
		"from": nodes[0].address, "data": "0x60006000fd", "gas": "0x30d40",
		"privateFor": []string{nodes[1].publicKey},
	}))
	waitReceipts(t, nodes, reverts)
	checkSameBlocks(t, nodes)

	sendAndWait(t, nodes, 0, map[string]interface{}{
		"from": nodes[0].address, "to": deployed.ContractAddress, "data": "0x01", "gas": "0x30d40", "gasPrice": "0x3b9aca00",
	})
	balance(1000, "after the public call")
}

// A contract of which only the parties have the code, sent with the payload as "input". The transaction
// which every node has carries the hash of the vault, never the payload.
func checkPrivatePayload(t *testing.T, nodes []*node) {
	t.Helper()
	// the code deploys the two bytes 0x602a
	payload := hexutil.MustDecode("0x6002600c60003960026000f3602a")

	var hash common.Hash
	require.NoError(t, nodes[0].client.Call(&hash, "eth_sendTransaction", map[string]interface{}{
		"from": nodes[0].address, "input": hexutil.Bytes(payload), "gas": "0x30d40",
		"privateFor": []string{nodes[1].publicKey},
	}))
	waitReceipts(t, nodes, hash)
	for i, n := range nodes {
		var tx struct {
			Input hexutil.Bytes `json:"input"`
		}
		require.NoError(t, n.client.Call(&tx, "eth_getTransactionByHash", hash))
		require.Len(t, tx.Input, 64, "node %d has another input than a hash of the vault: %x", i, []byte(tx.Input))
	}
	// only the parties ran it: nodes 0 and 1 have the code, node 2 does not
	var receipt txReceipt
	require.NoError(t, nodes[0].client.Call(&receipt, "eth_getTransactionReceipt", hash))
	require.NotNil(t, receipt.ContractAddress)
	for i, want := range []string{"0x602a", "0x602a", "0x"} {
		var code hexutil.Bytes
		require.NoError(t, nodes[i].client.Call(&code, "eth_getCode", receipt.ContractAddress, "latest"))
		require.Equal(t, want, code.String(), "code on node %d", i)
	}
	checkSameBlocks(t, nodes)
}

// A private transaction takes its whole gas limit from the block, as a public one does (#294): a party runs it up
// to that limit, so the gas limits of the private transactions of a block are not more than the block has. Three
// private transactions of 60% of a block each go into three blocks, and a public one sent with them is not kept
// out. Every node, the parties, the one which is not and the one without a vault, takes the same blocks.
func checkPrivateGas(t *testing.T, nodes []*node) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	client := ethclient.NewClient(nodes[1].client)

	for round := 0; round < 3; round++ {
		head, err := client.HeaderByNumber(ctx, nil)
		require.NoError(t, err)
		gas := hexutil.Uint64(head.GasLimit * 6 / 10)
		nonce, err := client.NonceAt(ctx, nodes[1].address, nil)
		require.NoError(t, err)

		// the last first, so that all three are pending at once
		var hashes []common.Hash
		for _, next := range []uint64{2, 1, 0} {
			var hash common.Hash
			require.NoError(t, nodes[1].client.CallContext(ctx, &hash, "eth_sendTransaction", map[string]interface{}{
				"from": nodes[1].address, "to": common.HexToAddress("0x00000000000000000000000000000000000000d2"),
				"data": "0x01", "gas": gas, "gasPrice": "0x0", "nonce": hexutil.Uint64(nonce + next),
				"privateFor": []string{nodes[0].publicKey},
			}))
			hashes = append(hashes, hash)
		}
		var public common.Hash
		require.NoError(t, nodes[2].client.CallContext(ctx, &public, "eth_sendTransaction", map[string]interface{}{
			"from": nodes[2].address, "to": common.HexToAddress("0x00000000000000000000000000000000000000d3"), "value": "0x1",
		}))

		inBlock := map[uint64]int{}
		for _, hash := range hashes {
			inBlock[waitReceipts(t, nodes, hash)]++
		}
		for number, count := range inBlock {
			require.Equal(t, 1, count, "round %d: block %d has %d private transactions of 60%% of its gas limit", round, number, count)
		}
		require.Len(t, inBlock, 3)
		waitReceipts(t, nodes, public)
		checkSameBlocks(t, nodes)
	}

	// no block of any node has private transactions with gas limits above its own
	for i, n := range nodes {
		head, err := ethclient.NewClient(n.client).HeaderByNumber(ctx, nil)
		require.NoError(t, err)
		for number := uint64(1); number <= head.Number.Uint64(); number++ {
			var block struct {
				GasLimit     hexutil.Uint64 `json:"gasLimit"`
				Transactions []struct {
					Gas hexutil.Uint64 `json:"gas"`
					V   hexutil.Big    `json:"v"`
				} `json:"transactions"`
			}
			require.NoError(t, n.client.CallContext(ctx, &block, "eth_getBlockByNumber", hexutil.Uint64(number), true))
			var sum uint64
			for _, tx := range block.Transactions {
				// a private transaction has V 37 or 38
				if v := tx.V.ToInt().Uint64(); v == 37 || v == 38 {
					sum += uint64(tx.Gas)
				}
			}
			require.LessOrEqual(t, sum, uint64(block.GasLimit), "node %d, block %d: the gas limits of its private transactions", i, number)
		}
	}
}

// waitReceipts waits until every node has the transaction and gives the number of its block. The status is
// not compared: of a private transaction only the parties know it.
func waitReceipts(t *testing.T, nodes []*node, hash common.Hash) uint64 {
	t.Helper()
	var number uint64
	for i, n := range nodes {
		n := n
		eventually(t, 60*time.Second, fmt.Sprintf("receipt of %s on node %d", hash.Hex(), i), func() error {
			var receipt *txReceipt
			if err := n.client.Call(&receipt, "eth_getTransactionReceipt", hash); err != nil {
				return err
			}
			if receipt == nil || receipt.BlockNumber == nil {
				return errors.New("not mined yet")
			}
			number = receipt.BlockNumber.ToInt().Uint64()
			return nil
		})
	}
	return number
}
